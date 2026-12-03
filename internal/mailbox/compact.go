package mailbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// The thresholds of a compaction.
const (
	maxLive     = 64       // the most live objects that a bucket holds without a compaction
	maxSmall    = 8        // the most small bundles that a bucket holds without a compaction
	smallBundle = 16 << 20 // a bundle is small when the store recorded fewer plain bytes for it
)

// Compact writes the rows of many objects of b into few bundles under archive/, and then deletes those objects. It
// does nothing when b holds at most maxLive live objects and at most maxSmall small bundles. Otherwise it reads
// every live object that st ingested, when b holds more than maxLive live objects, and every small bundle that st
// ingested, when b holds more than maxSmall small bundles. It gets each object again and checks it as a fetch does,
// and skips an object that is gone or that fails a check.
//
// It writes the rows of the objects that it read into bundles, with the rule of every exporter, and a body once in
// a call. It holds the rows of at most two full objects in memory. It confirms the new bundles with one list of
// archive/, records them as ingested, and only then deletes each object that it read. A failed request stops it
// before any delete. It takes no lock: two machines may compact the same objects, and their bundles hold the same
// rows.
func Compact(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (Report, error) {
	r, err := runCompact(ctx, st, b, root)
	if err != nil {
		return r, fmt.Errorf("compact: %w", err)
	}
	return r, nil
}

func runCompact(ctx context.Context, st *sqlstore.Store, b bucket.Bucket, root sealed.RootKey) (r Report, err error) {
	c := compaction{ctx: ctx, st: st, b: b, written: map[string]bool{}}
	defer func() { r.Bundles = len(c.bundles) }() // also the bundles that a call put before a failure
	keys, err := openKeys(ctx, st, b, root)
	if err != nil {
		return r, err
	}
	seen, err := st.SeenKeyNumber()
	if err != nil {
		return r, err
	}
	c.k, err = sealed.Choose(keys, root.Floor, seen)
	if err != nil {
		return r, err
	}
	selected, err := selectObjects(ctx, st, b)
	if err != nil || len(selected) == 0 {
		return r, err
	}
	var read []string
	for _, key := range selected {
		data, err := b.Get(ctx, key)
		if errors.Is(err, bucket.ErrNotFound) {
			continue // another machine compacted it
		}
		if err != nil {
			return r, err
		}
		r.Got++
		o, err := openObject(keys, key, data)
		if err != nil {
			r.Refused = append(r.Refused, refusedOf(key, err))
			continue
		}
		read = append(read, key)
		if err := c.add(o.Rows); err != nil {
			return r, err
		}
	}
	if err := c.flush(); err != nil {
		return r, err
	}
	if err := confirm(ctx, b, c.bundles); err != nil {
		return r, err
	}
	if err := st.RecordIngested(c.bundles); err != nil {
		return r, err
	}
	own := make(map[string]bool, len(c.bundles))
	for _, bundle := range c.bundles {
		own[bundle.Key] = true
	}
	for _, key := range read {
		if own[key] {
			continue
		}
		if err := b.Delete(ctx, key); err != nil {
			return r, err
		}
		r.Deleted++
	}
	return r, nil
}

// selectObjects lists live/ and archive/ in b, and returns the objects that a compaction reads, in the order of the
// lists: every live object that st ingested when b holds more than maxLive live objects, and every small bundle
// that st ingested when b holds more than maxSmall small bundles. A compaction of live objects may leave one small
// bundle of its own, so it also reads the small bundles when they number maxSmall: a second call then finds no more
// than maxSmall of them.
func selectObjects(ctx context.Context, st *sqlstore.Store, b bucket.Bucket) ([]string, error) {
	live, err := b.List(ctx, liveFolder)
	if err != nil {
		return nil, err
	}
	archive, err := b.List(ctx, archiveFolder)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, o := range append(live, archive...) {
		names = append(names, o.Key)
	}
	ingested, err := st.Ingested(names)
	if err != nil {
		return nil, err
	}
	var liveIngested, small []string
	for _, o := range live {
		if _, ok := ingested[o.Key]; ok {
			liveIngested = append(liveIngested, o.Key)
		}
	}
	for _, o := range archive {
		if plain, ok := ingested[o.Key]; ok && plain < smallBundle {
			small = append(small, o.Key)
		}
	}
	var out []string
	if len(live) > maxLive {
		out = append(out, liveIngested...)
	}
	if len(small) > maxSmall || len(out) > 0 && len(small) == maxSmall {
		out = append(out, small...)
	}
	return out, nil
}

// compaction holds the state of one call of Compact: the pending rows, the hashes of the bodies that it wrote, and
// the bundles that it wrote, which hold no row.
type compaction struct {
	ctx     context.Context
	st      *sqlstore.Store
	b       bucket.Bucket
	k       sealed.DataKey
	pending sqlstore.RowSet
	written map[string]bool
	bundles []sqlstore.Bundle
}

// add adds the rows of one object to the pending rows, without a body that the call wrote already. A body that
// fills a bundle that is not small by itself goes into a bundle of its own at once. So each record that stays
// pending holds fewer than smallBundle bytes, and an object that a cut ends before such a record is never small.
// When the pending rows fill more than one object, it writes the full objects, and keeps the last one pending.
func (c *compaction) add(rows sqlstore.RowSet) error {
	rows, err := c.st.Exportable(rows)
	if err != nil {
		return err
	}
	for _, body := range rows.Bodies {
		if c.written[sqlstore.BodyHash(body)] {
			continue
		}
		if fillsBundle(body) {
			if err := c.write(sqlstore.RowSet{Bodies: [][]byte{body}}); err != nil {
				return err
			}
			continue
		}
		c.pending.Bodies = append(c.pending.Bodies, body)
	}
	c.pending.Purges = append(c.pending.Purges, rows.Purges...)
	c.pending.Sessions = append(c.pending.Sessions, rows.Sessions...)
	c.pending.Versions = append(c.pending.Versions, rows.Versions...)
	c.pending.Accepts = append(c.pending.Accepts, rows.Accepts...)
	parts := sqlstore.CutRows(c.pending)
	if len(parts) < 2 {
		c.pending = sqlstore.RowSet{}
		if len(parts) == 1 {
			c.pending = parts[0] // without a repeated row
		}
		return nil
	}
	c.pending = parts[len(parts)-1]
	return c.write(joinRows(parts[:len(parts)-1]))
}

// fillsBundle reports whether a bundle of body alone holds smallBundle plain bytes or more.
func fillsBundle(body []byte) bool {
	return len(body) >= smallBundle-64 && len(sqlstore.EncodeRows(sqlstore.RowSet{Bodies: [][]byte{body}})) >= smallBundle
}

// flush writes the pending rows.
func (c *compaction) flush() error {
	rows := c.pending
	c.pending = sqlstore.RowSet{}
	return c.write(rows)
}

// write writes rows into bundles, and remembers the bundles and their bodies.
func (c *compaction) write(rows sqlstore.RowSet) error {
	bundles, err := writeBundles(c.ctx, c.st, c.b, c.k, rows)
	for _, bundle := range bundles {
		for _, hash := range bundle.Bodies {
			c.written[hash] = true
		}
	}
	c.bundles = append(c.bundles, bundles...)
	return err
}

// joinRows returns the rows of sets in one set.
func joinRows(sets []sqlstore.RowSet) sqlstore.RowSet {
	var out sqlstore.RowSet
	for _, rs := range sets {
		out.Bodies = append(out.Bodies, rs.Bodies...)
		out.Purges = append(out.Purges, rs.Purges...)
		out.Sessions = append(out.Sessions, rs.Sessions...)
		out.Versions = append(out.Versions, rs.Versions...)
		out.Accepts = append(out.Accepts, rs.Accepts...)
	}
	return out
}
