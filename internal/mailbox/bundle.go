package mailbox

import (
	"context"
	"fmt"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// newEncoder returns the compressor of a row object.
func newEncoder() (*zstd.Encoder, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, fmt.Errorf("make the compressor: %w", err)
	}
	return enc, nil
}

// sealRows compresses plain with enc, and seals it with the data key k. It returns the row object and its name.
func sealRows(k sealed.DataKey, enc *zstd.Encoder, plain []byte) ([]byte, string, error) {
	object, err := sealed.SealRows(k, enc.EncodeAll(plain, nil))
	if err != nil {
		return nil, "", err
	}
	return object, sealed.Name(object), nil
}

// writeBundles puts rows into b as bundles under archive/. It chooses the rows with st.Exportable, cuts them into
// objects as a delivery does, and seals each object with the data key k. Every purge row of rows goes into a
// bundle. It returns the key, the count of plain bytes and the hashes of the bodies of each bundle, and keeps no
// row. It writes nothing for no row. After a failed put, it returns the bundles that it put before, with the error.
func writeBundles(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, k sealed.DataKey, rows sqlstore.RowSet) ([]sqlstore.Bundle, error) {
	rows, err := st.Exportable(rows)
	if err != nil {
		return nil, err
	}
	parts := sqlstore.CutRows(rows)
	if len(parts) == 0 {
		return nil, nil
	}
	enc, err := newEncoder()
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	var out []sqlstore.Bundle
	for _, part := range parts {
		plain := sqlstore.EncodeRows(part)
		object, name, err := sealRows(k, enc, plain)
		if err != nil {
			return out, err
		}
		key := archiveFolder + name
		if err := b.Put(ctx, key, object); err != nil {
			return out, err
		}
		hashes := make([]string, len(part.Bodies))
		for i, body := range part.Bodies {
			hashes[i] = sqlstore.BodyHash(body)
		}
		out = append(out, sqlstore.Bundle{Key: key, Plain: int64(len(plain)), Bodies: hashes})
	}
	return out, nil
}

// confirm lists archive/ in b, and returns an error when the list misses one of bundles.
func confirm(ctx context.Context, b bucket.Bucket, bundles []sqlstore.Bundle) error {
	if len(bundles) == 0 {
		return nil
	}
	objects, err := b.List(ctx, archiveFolder)
	if err != nil {
		return err
	}
	listed := make(map[string]bool, len(objects))
	for _, o := range objects {
		listed[o.Key] = true
	}
	for _, bundle := range bundles {
		if !listed[bundle.Key] {
			return fmt.Errorf("the list of %s misses the new bundle %s", archiveFolder, bundle.Key)
		}
	}
	return nil
}

// rewrite replaces the object o, which holds a purged body, by bundles of its other rows. It puts the bundles,
// confirms them, records them as ingested, and then deletes o. It adds the bundles and the delete to r.
func rewrite(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, k sealed.DataKey, o sqlstore.IngestObject, r *Report) error {
	bundles, err := writeBundles(ctx, st, b, k, o.Rows)
	r.Bundles += len(bundles)
	if err != nil {
		return fmt.Errorf("rewrite the object %s: %w", o.Name, err)
	}
	if err := confirm(ctx, b, bundles); err != nil {
		return fmt.Errorf("rewrite the object %s: %w", o.Name, err)
	}
	if err := st.RecordIngested(bundles); err != nil {
		return fmt.Errorf("rewrite the object %s: %w", o.Name, err)
	}
	if err := b.Delete(ctx, o.Name); err != nil {
		return fmt.Errorf("rewrite the object %s: %w", o.Name, err)
	}
	r.Deleted++
	return nil
}
