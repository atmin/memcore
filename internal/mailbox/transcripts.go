package mailbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// sessionFolder is the folder of the transcript objects.
const sessionFolder = archive.SessionFolder

// maxTranscriptPlain is the most plain bytes of a transcript object. A transcript with more does not travel, and
// the report counts it as large. Tests lower it.
var maxTranscriptPlain = sqlstore.MaxObjectPlain

// TranscriptReport is the result of a delivery or a fetch of transcripts.
type TranscriptReport struct {
	Got     int       // the transcript objects that a fetch got
	Put     int       // the transcript objects that a delivery put
	Deleted int       // the own objects that a fetch deleted, because a newer own object holds their lines
	Large   int       // the transcripts that a delivery left, because their plain bytes pass the limit
	Refused []Refused // the objects that a fetch refused, which it did not record
}

// DeliverTranscripts puts each unsent transcript of a that rests at before into b, as one transcript object under
// session/. a.Unsent merges the family of each unsent transcript first, so a delivery never puts a covered
// transcript. It opens the key objects of b with root, and seals each object with the data key that sealed.Choose
// gives for the floor of root and the highest number that st saw. For each object it records the row of object as
// own, and then puts the object. A failed put keeps the row and stops the delivery: the bucket may hold the object
// although the answer failed. The next fetch drops the row when a list lacks the object.
func DeliverTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey, before int64) (TranscriptReport, error) {
	r, err := runDeliverTranscripts(ctx, a, st, b, root, before)
	if err != nil {
		return r, fmt.Errorf("deliver the transcripts: %w", err)
	}
	return r, nil
}

func runDeliverTranscripts(ctx context.Context, a *archive.Archive, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey, before int64) (TranscriptReport, error) {
	var r TranscriptReport
	unsent, err := a.Unsent(before)
	if err != nil {
		return r, err
	}
	if len(unsent) == 0 {
		return r, nil
	}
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
	enc, err := newEncoder()
	if err != nil {
		return r, err
	}
	defer enc.Close()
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

// FetchTranscripts stores the transcripts of the objects under session/ in b that a does not know. It opens the key
// objects of b with root. It lists session/, and drops each row of object under session/ that the list lacks. It
// gets each listed object that a does not know, and skips one that a get does not find. It checks each object as a
// fetch of rows does: the name, the seal, the size, and then the form of a transcript object. An object that fails
// a check changes no row, is not recorded, and is named in the report, so each fetch gets it again. a.Receive
// applies every other object with its row of object. Last, it deletes each own object for which a holds an own row
// of the same key with more lines, and then drops its row. Both are in the list of this fetch.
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
	objects, err := b.List(ctx, sessionFolder)
	if err != nil {
		return r, err
	}
	listed := make([]string, len(objects))
	for i, o := range objects {
		listed[i] = o.Key
	}
	if err := a.Prune(sessionFolder, listed); err != nil {
		return r, err
	}
	known, err := a.Known(listed)
	if err != nil {
		return r, err
	}
	for _, key := range listed {
		if known[key] {
			continue
		}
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
		if _, err := a.Receive(key, tkey, h, lines); err != nil {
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
