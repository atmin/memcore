package mailbox

import (
	"context"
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
