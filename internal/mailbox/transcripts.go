package mailbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// The folders of the transcript work: the transcript objects, and the removal objects.
const (
	sessionFolder = archive.SessionFolder
	removedFolder = archive.RemovedFolder
)

// maxTranscriptPlain is the most plain bytes of a transcript object. A transcript with more does not travel, and
// the report counts it as large. Tests lower it.
var maxTranscriptPlain = sqlstore.MaxObjectPlain

// TranscriptReport is the result of a delivery or a fetch of transcripts.
type TranscriptReport struct {
	Got      int       // the transcript objects that a fetch got
	Put      int       // the transcript objects that a delivery put
	Deleted  int       // the objects that a fetch deleted: own objects whose lines a newer own object holds, and the objects of a removed family
	Removals int       // the removal objects that a fetch got or a delivery put
	Large    int       // the transcripts that a delivery left, because their plain bytes pass the limit
	Refused  []Refused // the objects that a fetch refused, which it did not record
}

// DeliverTranscripts puts the unsent work of a into b. First it puts a removal object under removed/ for each
// unsent removal, and records its name after the put. So a transcript that fails cannot hold a removal back. Then
// it puts each unsent transcript of a that rests at before, as one transcript object under session/. a.Unsent
// merges the family of each unsent transcript first, so a delivery never puts a covered transcript. It opens the key
// objects of b with root only when something is unsent, and seals each object with the data key that sealed.Choose
// gives for the floor of root and the highest number that st saw. For each transcript object it records the row of
// object as own, and then puts the object. A failed put keeps the row and stops the delivery: the bucket may hold
// the object although the answer failed. The next fetch drops the row when a list lacks the object.
func DeliverTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey, before int64) (TranscriptReport, error) {
	r, err := runDeliverTranscripts(ctx, a, st, b, root, before)
	if err != nil {
		return r, fmt.Errorf("deliver the transcripts: %w", err)
	}
	return r, nil
}

func runDeliverTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey, before int64) (TranscriptReport, error) {
	var r TranscriptReport
	var k sealed.DataKey
	var enc *zstd.Encoder
	// choose opens the key objects, chooses the data key and makes the encoder once, at the first object to seal.
	chosen := false
	choose := func() error {
		if chosen {
			return nil
		}
		keys, err := openKeys(ctx, st, b, root)
		if err != nil {
			return err
		}
		seen, err := st.SeenKeyNumber()
		if err != nil {
			return err
		}
		if k, err = sealed.Choose(keys, root.Floor, seen); err != nil {
			return err
		}
		if enc, err = newEncoder(); err != nil {
			return err
		}
		chosen = true
		return nil
	}
	defer func() {
		if enc != nil {
			enc.Close()
		}
	}()
	// The removals go first, before the merge of any family, so no transcript can hold one back.
	removals, err := a.UnsentRemovals()
	if err != nil {
		return r, err
	}
	for _, rm := range removals {
		if err := choose(); err != nil {
			return r, err
		}
		object, name, err := sealRows(k, enc, archive.EncodeRemoval(rm.Root, rm.Time))
		if err != nil {
			return r, err
		}
		key := removedFolder + name
		if err := b.Put(ctx, key, object); err != nil {
			return r, err
		}
		if err := a.RecordRemoval(rm.Root, key); err != nil {
			return r, err
		}
		r.Removals++
	}
	unsent, err := a.Unsent(before)
	if err != nil {
		return r, err
	}
	if len(unsent) > 0 {
		if err := choose(); err != nil {
			return r, err
		}
	}
	for _, t := range unsent {
		lines, err := a.Lines(t.ID)
		if err != nil {
			return r, err
		}
		plain := archive.EncodeTranscript(t.Key, t.Header, lines)
		if len(plain) > maxTranscriptPlain {
			r.Large++
			continue
		}
		object, name, err := sealRows(k, enc, plain)
		if err != nil {
			return r, err
		}
		key := sessionFolder + name
		if err := a.RecordOwn(key, t.Key, len(lines)); err != nil {
			return r, err
		}
		if err := b.Put(ctx, key, object); err != nil {
			return r, err
		}
		r.Put++
	}
	return r, nil
}

// FetchTranscripts applies the objects under removed/ and session/ in b that a does not know. It opens the key
// objects of b with root. First it lists removed/, drops each row of object under removed/ that the list lacks, and
// gets each listed removal object that a does not know. a.ReceiveRemoval applies it, and records its name. So a
// removal whose objects the bucket lost is unsent again. Then it lists session/, drops each row of object under
// session/ that the list lacks, and gets each listed object that a does not know. A get that does not find an object
// skips it. It checks each object as a fetch of rows does: the name, the seal, the size, and then the form of a
// removal object or a transcript object. An object that fails a check changes no row, is not recorded, and is named
// in the report, so each fetch gets it again. It deletes from b at once each transcript object whose key lies in a
// removed family, and stores it nowhere. a.Receive applies every other transcript object with its row of object.
// Last, it deletes each own object for which a holds an own row of the same key with more lines, and then drops its
// row. Both are in the list of this fetch.
func FetchTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (TranscriptReport, error) {
	r, err := runFetchTranscripts(ctx, a, st, b, root)
	if err != nil {
		return r, fmt.Errorf("fetch the transcripts: %w", err)
	}
	return r, nil
}

func runFetchTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (TranscriptReport, error) {
	var r TranscriptReport
	keys, err := openKeys(ctx, st, b, root)
	if err != nil {
		return r, err
	}
	removals, err := newNames(ctx, a, b, removedFolder)
	if err != nil {
		return r, err
	}
	for _, key := range removals {
		data, err := b.Get(ctx, key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue // deleted after the list
		}
		if err != nil {
			return r, err
		}
		r.Removals++
		removed, when, err := openRemoval(keys, key, data)
		if err != nil {
			r.Refused = append(r.Refused, refusedOf(key, err))
			continue
		}
		if _, err := a.ReceiveRemoval(key, removed, when); err != nil {
			return r, err
		}
	}
	transcripts, err := newNames(ctx, a, b, sessionFolder)
	if err != nil {
		return r, err
	}
	for _, key := range transcripts {
		data, err := b.Get(ctx, key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue // deleted after the list
		}
		if err != nil {
			return r, err
		}
		r.Got++
		tkey, h, lines, err := openTranscript(keys, key, data)
		if err != nil {
			r.Refused = append(r.Refused, refusedOf(key, err))
			continue
		}
		_, err = a.Receive(key, tkey, h, lines)
		if errors.Is(err, archive.ErrRemoved) {
			if err := b.Delete(ctx, key); err != nil {
				return r, err
			}
			r.Deleted++
			continue
		}
		if err != nil {
			return r, err
		}
	}
	gone, err := a.Superseded()
	if err != nil {
		return r, err
	}
	for _, key := range gone {
		if err := b.Delete(ctx, key); err != nil {
			return r, err
		}
		if err := a.Drop([]string{key}); err != nil {
			return r, err
		}
		r.Deleted++
	}
	return r, nil
}

// newNames lists folder in b, drops each row of object under folder that the list lacks, and returns each listed
// key that a does not know, in the order of the list.
func newNames(ctx context.Context, a *archive.Archive, b bucket.Bucket, folder string) ([]string, error) {
	objects, err := b.List(ctx, folder)
	if err != nil {
		return nil, err
	}
	listed := make([]string, len(objects))
	for i, o := range objects {
		listed[i] = o.Key
	}
	if err := a.Prune(folder, listed); err != nil {
		return nil, err
	}
	known, err := a.Known(listed)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, key := range listed {
		if !known[key] {
			out = append(out, key)
		}
	}
	return out, nil
}

// openTranscript checks the transcript object data under key as openObject checks a row object, and returns its
// key, its header and its lines.
func openTranscript(keys []sealed.DataKey, key string, data []byte) (string, archive.Header, []archive.Line, error) {
	plain, err := openPlain(keys, key, data)
	if err != nil {
		return "", archive.Header{}, nil, err
	}
	tkey, h, lines, err := archive.DecodeTranscript(plain)
	if err != nil {
		return "", archive.Header{}, nil, &refusal{classRows, err}
	}
	return tkey, h, lines, nil
}

// openRemoval checks the removal object data under key as openObject checks a row object, and returns its root and
// its time.
func openRemoval(keys []sealed.DataKey, key string, data []byte) (string, int64, error) {
	plain, err := openPlain(keys, key, data)
	if err != nil {
		return "", 0, err
	}
	removed, when, err := archive.DecodeRemoval(plain)
	if err != nil {
		return "", 0, &refusal{classRows, err}
	}
	return removed, when, nil
}
