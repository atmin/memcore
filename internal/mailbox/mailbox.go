// Package mailbox delivers the rows that a machine wrote to a bucket, and fetches the rows of the other machines
// from it, as sealed row objects. A fetch rewrites each object that holds a purged body into bundles under
// archive/. The compaction, Compact, writes the rows of many objects into few bundles under archive/, and then
// deletes those objects. The hidden command sync runs it, and init and join use it.
package mailbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// The folders of the bucket.
const (
	keysFolder    = "keys/"
	liveFolder    = "live/"
	archiveFolder = "archive/"
)

// maxPasses is the most passes of one fetch.
const maxPasses = 8

// ErrNoRootKey means that the bucket holds key objects, and the root key opens none of them.
var ErrNoRootKey = errors.New("the root key opens no key object of the bucket: run memcore join with the root key of the bucket")

// Refused is an object that a fetch refused, the reason, and its class. The reason can quote the value of a field of
// the object, and the class never does.
type Refused struct {
	Key    string
	Reason string
	Class  string // name, seal, size or rows
}

// The classes of a refused object.
const (
	className = "name" // the name of the object is not the hash of its bytes
	classSeal = "seal" // no data key opens the object, or none seals its rewrite
	classSize = "size" // the object or its plain bytes pass a limit
	classRows = "rows" // the plain bytes are not the rows of a row object
)

// refusal is an error of openObject with the class of the refused object.
type refusal struct {
	class string
	err   error
}

func (r *refusal) Error() string { return r.err.Error() }
func (r *refusal) Unwrap() error { return r.err }

// refusedOf returns the refused object key for the error err of openObject.
func refusedOf(key string, err error) Refused {
	class := classRows
	var r *refusal
	if errors.As(err, &r) {
		class = r.class
	}
	return Refused{Key: key, Reason: err.Error(), Class: class}
}

// Report is the result of a delivery or a fetch.
type Report struct {
	Put     int       // the objects that a delivery put
	Got     int       // the objects that a fetch got
	Passes  int       // the passes of a fetch that found something new
	Ended   bool      // a pass of the fetch found nothing new
	Refused []Refused // the objects that a fetch refused, which it did not record as ingested
	Bundles int       // the bundles that a call put under archive/
	Deleted int       // the objects that a call deleted
}

// Deliver puts the rows that st marks as undelivered into b. It opens the key objects of b with root, chooses the
// data key for the floor of root and the highest number that st saw, and builds the outgoing objects. When the
// bucket holds no data key of a queued object, as after a refill, it marks the rows of the queue again, and seals
// them with the chosen key. Then it puts one outgoing object at a time under live/, oldest first, and drops it after
// the put. An object of a failed put stays outgoing, and the next delivery puts the same bytes under the same name.
func Deliver(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (Report, error) {
	r, err := runDeliver(ctx, st, b, root)
	if err != nil {
		return r, fmt.Errorf("deliver: %w", err)
	}
	return r, nil
}

func runDeliver(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (Report, error) {
	var r Report
	keys, err := openKeys(ctx, st, b, root)
	if err != nil {
		return r, err
	}
	seen, err := st.SeenKeyNumber()
	if err != nil {
		return r, err
	}
	k, err := sealed.Choose(keys, root.Floor, seen)
	if err != nil {
		return r, err
	}
	// No machine could open a queued object of a data key that the bucket lost: seal its rows again with k.
	if _, err := st.RequeueOutgoing(func(object []byte) bool { return sealedWithOneOf(keys, object) }); err != nil {
		return r, err
	}
	enc, err := newEncoder()
	if err != nil {
		return r, err
	}
	defer enc.Close()
	if _, err := st.TakeOutgoing(func(plain []byte) ([]byte, string, error) {
		return sealRows(k, enc, plain)
	}); err != nil {
		return r, err
	}
	for {
		o, ok, err := st.NextOutgoing()
		if err != nil {
			return r, err
		}
		if !ok {
			break
		}
		if err := b.Put(ctx, liveFolder+o.Name, o.Bytes); err != nil {
			return r, err
		}
		if err := st.DropOutgoing(o.Name); err != nil {
			return r, err
		}
		r.Put++
	}
	return r, nil
}

// sealedWithOneOf reports whether the header of the row object names the id of one of keys. The id is the cheap
// check: a data key has a random id of 16 bytes, so an object that names it was sealed with it.
func sealedWithOneOf(keys []sealed.DataKey, object []byte) bool {
	id, err := sealed.KeyIDOf(object)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if k.ID == id {
			return true
		}
	}
	return false
}

// Fetch inserts the rows of the objects of b that st did not ingest, in passes. A pass lists live/ and archive/,
// gets each object that is new, and inserts the rows of the objects that pass the checks in one transaction. An
// object that fails a check changes no row, is not recorded, and is named in the report. It ends after a pass that
// finds nothing new, or after maxPasses passes, and keeps no cursor.
//
// A fetch rewrites each object that holds a purged body, in the pass that met it: it puts the other rows of the
// object into bundles under archive/, confirms them with a list, records them as ingested, and deletes the object.
// It chooses the data key of the rewrites once. When no data key may seal, it leaves the object and names it in
// the report. A fetch gets each object once, apart from an object that a new purge of a later pass names, and an
// object that it rewrote, or that a get did not find, and that a late put brought back: it gets those again in its
// next pass.
func Fetch(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (Report, error) {
	r, err := runFetch(ctx, st, b, root)
	if err != nil {
		return r, fmt.Errorf("fetch: %w", err)
	}
	return r, nil
}

func runFetch(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (Report, error) {
	var r Report
	keys, err := openKeys(ctx, st, b, root)
	if err != nil {
		return r, err
	}
	seen, err := st.SeenKeyNumber()
	if err != nil {
		return r, err
	}
	k, keyErr := sealed.Choose(keys, root.Floor, seen) // a failed choice only stops the rewrites
	got := map[string]bool{}
	for r.Passes < maxPasses {
		todo, err := newObjects(ctx, st, b, got)
		if err != nil {
			return r, err
		}
		if len(todo) == 0 {
			r.Ended = true
			break
		}
		r.Passes++
		var objects []sqlstore.IngestObject
		byName := map[string]sqlstore.IngestObject{}
		for _, key := range todo {
			data, err := b.Get(ctx, key)
			if errors.Is(err, bucket.ErrNotFound) {
				// A compaction removed it after the list, and its rows are in a bundle. A late put may bring it
				// back, so a later pass gets it when a list shows it again.
				continue
			}
			if err != nil {
				return r, err
			}
			got[key] = true
			r.Got++
			o, err := openObject(keys, key, data)
			if err != nil {
				r.Refused = append(r.Refused, refusedOf(key, err))
				continue
			}
			objects = append(objects, o)
			byName[key] = o
		}
		dirty, again, err := st.IngestPass(objects)
		if err != nil {
			return r, err
		}
		for _, key := range again {
			delete(got, key) // its object held the body of a new purge: the next pass gets it and rewrites it
		}
		for _, key := range dirty {
			if keyErr != nil {
				r.Refused = append(r.Refused, Refused{Key: key, Reason: "holds a purged body, and no data key seals its rewrite", Class: classSeal})
				continue
			}
			if err := rewrite(ctx, st, b, k, byName[key], &r); err != nil {
				return r, err
			}
			delete(got, key) // a late put may bring the same object back: the next pass gets it again
		}
	}
	return r, nil
}

// newObjects lists live/ and archive/, and returns each key that st did not ingest and this fetch did not get.
func newObjects(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, got map[string]bool) ([]string, error) {
	var listed []string
	for _, folder := range []string{liveFolder, archiveFolder} {
		objects, err := b.List(ctx, folder)
		if err != nil {
			return nil, err
		}
		for _, o := range objects {
			listed = append(listed, o.Key)
		}
	}
	ingested, err := st.Ingested(listed)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, key := range listed {
		if _, done := ingested[key]; !done && !got[key] {
			out = append(out, key)
		}
	}
	return out, nil
}

// openObject checks the object data under key, in this order: its name is the hash of its bytes, it opens with one
// of keys, its plain bytes stay within the limit, and each row is right in itself. It returns the object with its
// rows and the count of its plain bytes.
func openObject(keys []sealed.DataKey, key string, data []byte) (sqlstore.IngestObject, error) {
	plain, err := openPlain(keys, key, data)
	if err != nil {
		return sqlstore.IngestObject{}, err
	}
	rows, err := sqlstore.DecodeRows(plain)
	if err != nil {
		return sqlstore.IngestObject{}, &refusal{classRows, err}
	}
	return sqlstore.IngestObject{Name: key, Rows: rows, Plain: int64(len(plain))}, nil
}

// openPlain checks the object data under key, in this order: its name is the hash of its bytes, it opens with one
// of keys, and its plain bytes stay within the limit. It returns the plain bytes, which the caller checks for their
// form. An error is a *refusal with the class of the failed check.
func openPlain(keys []sealed.DataKey, key string, data []byte) ([]byte, error) {
	_, name, _ := strings.Cut(key, "/")
	if hash := sealed.Name(data); name != hash {
		return nil, &refusal{className, fmt.Errorf("the name %s is not the hash %s of the bytes", name, hash)}
	}
	compressed, err := sealed.OpenRows(keys, data)
	if errors.Is(err, sealed.ErrTooLarge) {
		return nil, &refusal{classSize, err}
	}
	if err != nil {
		return nil, &refusal{classSeal, err}
	}
	plain, err := decompress(compressed)
	if errors.Is(err, errTooLarge) {
		return nil, &refusal{classSize, err}
	}
	if err != nil {
		return nil, &refusal{classRows, err}
	}
	return plain, nil
}

// errTooLarge is plain bytes of more than sqlstore.MaxObjectPlain bytes.
var errTooLarge = errors.New("the plain bytes are too large")

// decompress returns the plain bytes of compressed. It stops at sqlstore.MaxObjectPlain bytes, and refuses more.
func decompress(compressed []byte) ([]byte, error) {
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(sqlstore.MaxObjectPlain))
	if err != nil {
		return nil, fmt.Errorf("make the decompressor: %w", err)
	}
	defer dec.Close()
	plain, err := dec.DecodeAll(compressed, nil)
	if errors.Is(err, zstd.ErrDecoderSizeExceeded) || errors.Is(err, zstd.ErrWindowSizeExceeded) || len(plain) > sqlstore.MaxObjectPlain {
		return nil, fmt.Errorf("decompress: the plain bytes hold more than %d bytes: %w", sqlstore.MaxObjectPlain, errTooLarge)
	}
	if err != nil {
		return nil, fmt.Errorf("decompress: %w", err)
	}
	return plain, nil
}

// openKeys lists keys/ in b, and returns the data keys of the key objects that root opens. It records the highest
// number of them in st, also when the get of another key object fails. It refuses a bucket whose key objects root
// cannot open.
func openKeys(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) ([]sealed.DataKey, error) {
	objects, err := b.List(ctx, keysFolder)
	if err != nil {
		return nil, err
	}
	var keys []sealed.DataKey
	var highest uint32
	var failed error // the first failed get: the other key objects are still read
	for _, o := range objects {
		data, err := b.Get(ctx, o.Key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue
		}
		if err != nil {
			failed = cmp.Or(failed, err)
			continue
		}
		k, err := sealed.OpenKey(root, data)
		if err != nil {
			continue // a key object of another root key, or a changed one
		}
		keys = append(keys, k)
		highest = max(highest, k.Number)
	}
	if highest > 0 {
		if err := st.SawKeyNumber(highest); err != nil {
			return nil, err
		}
	}
	if failed != nil {
		return nil, failed
	}
	if len(objects) > 0 && len(keys) == 0 {
		return nil, fmt.Errorf("%d key objects: %w", len(objects), ErrNoRootKey)
	}
	return keys, nil
}
