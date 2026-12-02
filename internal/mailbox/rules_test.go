package mailbox

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/sqlstore"
)

// machine is one store of a test of the rules, and its folder.
type machine struct {
	name string
	dir  string
	s    *sqlstore.Store
}

// newMachine opens a store in a new temporary folder.
func newMachine(t *testing.T, name string) *machine {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "memcore")
	s, err := sqlstore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &machine{name: name, dir: dir, s: s}
}

// tables returns every row of every table of the store of m, each as text.
func tables(t *testing.T, m *machine) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(m.dir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names, err := texts(db, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, table := range names {
		rows, err := rowTexts(db, table)
		if err != nil {
			t.Fatal(err)
		}
		out[table] = rows
	}
	return out
}

// texts returns the one text column that query selects.
func texts(db *sql.DB, query string) ([]string, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// rowTexts returns every row of table with its rowid, each as the text of its columns.
func rowTexts(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(`SELECT rowid, * FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("%v", values))
	}
	return out, rows.Err()
}

// state is what two machines must agree on: the heads, every version with its merged fields, the bodies, and
// the set of sessions of each document.
type state struct {
	Heads    []sqlstore.Version
	Versions map[string]sqlstore.Version
	Bodies   map[string]string
	Sessions map[string][]string
}

// stateOf reads the state of s.
func stateOf(t *testing.T, s *sqlstore.Store) state {
	t.Helper()
	st := state{Heads: headsOf(t, s), Versions: map[string]sqlstore.Version{}, Bodies: map[string]string{}, Sessions: map[string][]string{}}
	for _, h := range st.Heads {
		history, err := s.History(h.Doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range history {
			st.Versions[v.ID] = v
			if v.Forgotten {
				continue
			}
			b, err := s.Body(v.Body)
			switch {
			case errors.Is(err, sqlstore.ErrPurged):
				st.Bodies[v.Body] = "(purged)"
			case errors.Is(err, sqlstore.ErrNotFound):
				st.Bodies[v.Body] = "(missing)"
			case err != nil:
				t.Fatal(err)
			default:
				st.Bodies[v.Body] = string(b)
			}
		}
		sessions, err := s.Sessions(h.Doc)
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) > 0 {
			st.Sessions[h.Doc] = slices.Sorted(slices.Values(sessions))
		}
	}
	return st
}

// world holds two machines and their bucket.
type world struct {
	t    *testing.T
	a, b *machine
	bk   bucket.Bucket
}

func (w *world) deliver(m *machine) { w.t.Helper(); deliver(w.t, m.s, w.bk) }
func (w *world) fetch(m *machine)   { w.t.Helper(); fetch(w.t, m.s, w.bk) }

// sync delivers and fetches for m.
func (w *world) sync(m *machine) {
	w.t.Helper()
	w.deliver(m)
	w.fetch(m)
}

// write writes c on m.
func (w *world) write(m *machine, c sqlstore.Change) sqlstore.Version {
	w.t.Helper()
	return write(w.t, m.s, c)
}

// newWorld returns two machines with an empty bucket that holds one key object.
func newWorld(t *testing.T) *world {
	return &world{t: t, a: newMachine(t, "a"), b: newMachine(t, "b"), bk: newBucket(t, testRoot, key1)}
}

// change returns the change of a version that follows parent, with the given place and body.
func change(parent sqlstore.Version, level, name, body string) sqlstore.Change {
	return sqlstore.Change{Parents: []string{parent.ID}, Level: level, Kind: parent.Kind, Name: name, Body: []byte(body)}
}

// forget returns the change that forgets the document of v.
func forget(v sqlstore.Version) sqlstore.Change {
	return sqlstore.Change{Parents: []string{v.ID}, Level: v.Level, Kind: v.Kind, Name: v.Name, Forgotten: true}
}

func TestASecondSyncChangesNothing(t *testing.T) {
	w := newWorld(t)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v := w.write(w.a, c)
	w.write(w.b, first("note", "plan", "---\ndescription: Read when you plan.\n---\n"))
	w.sync(w.a)
	w.sync(w.b)
	w.sync(w.a)
	w.write(w.b, change(v, "dev", "fact", "2\n"))
	w.sync(w.b)
	w.sync(w.a)

	beforeA, beforeB := tables(t, w.a), tables(t, w.b)
	objects := list(t, w.bk, "live/")
	puts := 0
	w.bk = &hooked{Bucket: w.bk, put: func(string, []byte) error { puts++; return nil }}
	for _, m := range []*machine{w.a, w.b, w.a} {
		w.sync(m)
	}
	if puts != 0 {
		t.Errorf("the second sync put %d objects, want none", puts)
	}
	if got := list(t, w.bk, "live/"); !reflect.DeepEqual(got, objects) {
		t.Errorf("the bucket holds %v after the second sync, want %v", got, objects)
	}
	if after := tables(t, w.a); !reflect.DeepEqual(after, beforeA) {
		t.Errorf("the second sync changed the rows of a")
	}
	if after := tables(t, w.b); !reflect.DeepEqual(after, beforeB) {
		t.Errorf("the second sync changed the rows of b")
	}
}

func TestTwoStoresConverge(t *testing.T) {
	tests := []struct {
		name  string
		heads int // the count of heads at the end
		run   func(w *world)
	}{
		{"each machine writes, delivers, and then fetches", 2, func(w *world) {
			w.write(w.a, first("memory", "a", "a\n"))
			w.write(w.b, first("memory", "b", "b\n"))
			w.deliver(w.a)
			w.deliver(w.b)
			w.fetch(w.a)
			w.fetch(w.b)
		}},
		{"a fetch before any delivery", 2, func(w *world) {
			w.fetch(w.b)
			w.write(w.a, first("memory", "a", "a\n"))
			w.fetch(w.b)
			w.deliver(w.b)
			w.deliver(w.a)
			w.write(w.b, first("note", "b", "b\n"))
			w.fetch(w.b)
		}},
		{"a move on the other machine", 1, func(w *world) {
			v := w.write(w.a, first("memory", "fact", "---\ndescription: Read when you need the fact.\n---\n\nText.\n"))
			w.sync(w.a)
			w.fetch(w.b)
			w.write(w.b, change(v, "dev/app", "topic/fact", "---\ndescription: Read when you need the fact.\n---\n\nText.\n"))
			w.deliver(w.b)
		}},
		{"a forget on the other machine", 1, func(w *world) {
			v := w.write(w.a, first("script", "greet", "#!/bin/sh\n# Run when you greet.\necho hello\n"))
			w.deliver(w.a)
			w.fetch(w.b)
			w.write(w.b, forget(v))
			w.sync(w.b)
		}},
		{"a conflict of heads", 2, func(w *world) {
			v := w.write(w.a, first("memory", "fact", "1\n"))
			w.sync(w.a)
			w.sync(w.b)
			w.write(w.a, change(v, "", "fact", "from a\n"))
			w.write(w.b, change(v, "", "fact", "from b\n"))
			w.deliver(w.b)
			w.fetch(w.a)
			w.deliver(w.a)
		}},
		{"the sessions of one document in two orders", 1, func(w *world) {
			c := first("memory", "fact", "1\n")
			c.Sessions = []string{"claude:1", "codex:2"}
			v := w.write(w.a, c)
			w.sync(w.a)
			w.fetch(w.b)
			if err := w.b.s.AddSessions(v.Doc, []string{"codex:3", "claude:1"}); err != nil {
				w.t.Fatal(err)
			}
			if err := w.a.s.AddSessions(v.Doc, []string{"claude:4"}); err != nil {
				w.t.Fatal(err)
			}
			w.deliver(w.a)
			w.deliver(w.b)
			w.fetch(w.a)
			w.fetch(w.b)
			for _, m := range []*machine{w.a, w.b} {
				if got, err := m.s.Sessions(v.Doc); err != nil || len(got) != 4 {
					w.t.Errorf("the machine %s holds the sessions %v, %v; want 4", m.name, got, err)
				}
			}
		}},
		{"a delivery that waits behind many writes", 6, func(w *world) {
			var v sqlstore.Version
			for i := range 5 {
				if i == 0 {
					v = w.write(w.a, first("plan", "release", "0\n"))
				} else {
					v = w.write(w.a, change(v, "", "release", fmt.Sprintf("%d\n", i)))
				}
				w.write(w.b, first("memory", fmt.Sprintf("b%d", i), fmt.Sprintf("b%d\n", i)))
				w.deliver(w.b)
			}
			w.fetch(w.a)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			tt.run(w)
			for range 2 {
				w.sync(w.a)
				w.sync(w.b)
			}
			sa, sb := stateOf(t, w.a.s), stateOf(t, w.b.s)
			if !reflect.DeepEqual(sa, sb) {
				t.Errorf("the machines differ:\na: %+v\nb: %+v", sa, sb)
			}
			if len(sa.Heads) != tt.heads {
				t.Errorf("the machines hold %d heads, want %d", len(sa.Heads), tt.heads)
			}
		})
	}
}

func TestTheSameVersionFromTwoMachines(t *testing.T) {
	w := newWorld(t)
	c := sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: "fact", Body: []byte("1\n"), Reason: "from a", Session: "claude:1"}
	va := w.write(w.a, c)
	c.Reason, c.Session = "from b", "codex:2"
	vb := w.write(w.b, c)
	if va.ID != vb.ID {
		t.Fatalf("the writes gave the versions %s and %s, want one version", va.ID, vb.ID)
	}
	// The row with the smaller tuple of time, machine, session and reason wins. The clock may run backwards, so
	// the test derives the winner from both rows.
	want := va
	if cmp.Or(cmp.Compare(vb.Time, va.Time), cmp.Compare(vb.Machine, va.Machine)) < 0 {
		want = vb
	}
	w.sync(w.b)
	w.sync(w.a)
	w.sync(w.b)
	for _, m := range []*machine{w.a, w.b} {
		h, err := m.s.History(c.Doc)
		if err != nil {
			t.Fatal(err)
		}
		if len(h) != 1 || !reflect.DeepEqual(h[0], want) {
			t.Errorf("the machine %s holds %+v, want the row of the smaller tuple %+v", m.name, h, want)
		}
	}
}

// exported is the file of a head in an export: its path, its bytes, its executable flag and its sessions.
type exported struct {
	Data     string
	Exec     bool
	Sessions []string
}

// exportOf returns the files that an export of s writes, by path, with the sessions of each document.
func exportOf(t *testing.T, s *sqlstore.Store) map[string]exported {
	t.Helper()
	out := map[string]exported{}
	for _, h := range headsOf(t, s) {
		if h.Forgotten {
			continue
		}
		p, err := sqlstore.PathOf(h.Level, h.Kind, h.Name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.Render(h)
		if err != nil {
			t.Fatal(err)
		}
		sessions, err := s.Sessions(h.Doc)
		if err != nil {
			t.Fatal(err)
		}
		out[p] = exported{Data: string(b), Exec: h.Exec, Sessions: slices.Sorted(slices.Values(sessions))}
	}
	return out
}

func TestAStoreFilledFromTheBucketEqualsItsSource(t *testing.T) {
	w := newWorld(t)
	c := first("memory", "fact", "---\nname: fact\ndescription: Read when you need the fact.\nsessions: [claude:1]\n---\n\nText.\n")
	c.Sessions = []string{"claude:1"}
	fact := w.write(w.a, c)
	w.write(w.a, change(fact, "dev/app", "payments/fact", "---\ndescription: Read when you pay.\n---\n\nPay by card.\n"))
	greet := w.write(w.a, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "script", Name: "greet", Exec: true, Body: []byte("#!/bin/sh\n# Run when you greet.\necho hello\n")})
	w.write(w.a, forget(greet))
	w.write(w.a, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "skill", Name: "voice/SKILL.md", Body: []byte("---\nname: voice\ndescription: Use when you write.\n---\n")})
	w.write(w.a, sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "conventions", Body: []byte("# Conventions\n")})
	w.write(w.a, sqlstore.Change{Doc: sqlstore.NewDocID(), Level: "dev", Kind: "plan", Name: "release", Body: []byte("---\ndescription: Read when you release.\n---\n")})
	w.deliver(w.a)

	empty := newMachine(t, "c")
	if r := fetch(t, empty.s, w.bk); r.Got != 1 || len(r.Refused) != 0 {
		t.Fatalf("the fetch of the empty machine reports %+v", r)
	}
	src, got := exportOf(t, w.a.s), exportOf(t, empty.s)
	if !reflect.DeepEqual(got, src) || len(src) != 4 {
		t.Errorf("the export of the filled machine is %+v, want the export of its source %+v", got, src)
	}
	if sa, sc := stateOf(t, w.a.s), stateOf(t, empty.s); !reflect.DeepEqual(sa, sc) {
		t.Errorf("the filled machine holds %+v, want %+v", sc, sa)
	}
	if _, err := Deliver(context.Background(), empty.s, w.bk, testRoot); err != nil {
		t.Fatal(err)
	}
	if got := list(t, w.bk, "live/"); len(got) != 1 {
		t.Errorf("the filled machine delivered rows: live/ holds %v", got)
	}
}

// rowKeys returns the keys of the rows of rs that rule 3 keeps in the bucket: the hash of each body that is not in
// purged, each purge, each session, and the id of each version.
func rowKeys(rs sqlstore.RowSet, purged map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, b := range rs.Bodies {
		if h := sqlstore.BodyHash(b); !purged[h] {
			out["body "+h] = true
		}
	}
	for _, p := range rs.Purges {
		out["purge "+p.Hash] = true
	}
	for _, p := range rs.Sessions {
		out["session "+p.Doc+" "+p.Session] = true
	}
	for _, v := range rs.Versions {
		out["version "+sqlstore.VersionID(v.Fields)] = true
	}
	return out
}

// keeping is a bucket that checks, before each delete, that the other objects of live/ and archive/ hold every key
// of want. It reads each object once, since an object never changes under its key.
type keeping struct {
	bucket.Bucket
	t       *testing.T
	want    map[string]bool
	purged  map[string]bool
	read    map[string]map[string]bool
	deletes int
}

func (k *keeping) Delete(ctx context.Context, key string) error {
	k.t.Helper()
	have := map[string]bool{}
	for _, other := range objects(k.t, k.Bucket) {
		if other == key {
			continue
		}
		if k.read[other] == nil {
			k.read[other] = rowKeys(rowsOf(k.t, get(k.t, k.Bucket, other), key1), k.purged)
		}
		for row := range k.read[other] {
			have[row] = true
		}
	}
	for row := range k.want {
		if !have[row] {
			k.t.Errorf("before the delete of %s, no other object holds the row %s", key, row)
		}
	}
	k.deletes++
	return k.Bucket.Delete(ctx, key)
}

func TestEachRowStaysInTheBucketDuringACompaction(t *testing.T) {
	s, folder := compactBucket(t, maxLive+1, maxSmall+1)
	// An object with a purged body, which the fetch rewrites, and a purge row.
	putRows(t, folder, purgeRows(secretHash))
	putRows(t, folder, leakRows())
	purged := map[string]bool{secretHash: true}
	all, _ := bucketRows(t, folder, "")
	k := &keeping{Bucket: folder, t: t, want: rowKeys(all, purged), purged: purged, read: map[string]map[string]bool{}}

	if r := fetch(t, s, k); r.Deleted != 1 {
		t.Errorf("the fetch reports %+v, want the rewrite of one object", r)
	}
	n := len(objects(t, folder))
	if r := compact(t, s, k); r.Deleted != n || k.deletes != n+1 {
		t.Errorf("Compact reports %+v, and the bucket saw %d deletes; want %d deletes of the compaction", r, k.deletes, n)
	}
	after, _ := bucketRows(t, folder, "")
	if got := rowKeys(after, purged); !reflect.DeepEqual(got, k.want) {
		t.Errorf("the bucket holds %d keys of rows after the compaction, want %d", len(got), len(k.want))
	}
}

// compactWorld returns two machines that wrote, delivered and fetched, with a bucket of more than maxLive live
// objects that both ingested.
func compactWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	putLive(t, w.bk, 0, maxLive)
	c := first("memory", "fact", "1\n")
	c.Sessions = []string{"claude:1"}
	v := w.write(w.a, c)
	w.write(w.b, first("note", "plan", "---\ndescription: Read when you plan.\n---\n"))
	w.sync(w.a)
	w.sync(w.b)
	w.write(w.b, change(v, "dev", "fact", "2\n"))
	w.sync(w.b)
	w.sync(w.a)
	if n := len(list(t, w.bk, "live/")); n <= maxLive {
		t.Fatalf("live/ holds %d objects, want more than %d", n, maxLive)
	}
	return w
}

// deleting is a bucket that runs a hook before its first delete.
type deleting struct {
	bucket.Bucket
	before func()
}

func (d *deleting) Delete(ctx context.Context, key string) error {
	if d.before != nil {
		before := d.before
		d.before = nil
		before()
	}
	return d.Bucket.Delete(ctx, key)
}

func TestTwoStoresThatCompactConverge(t *testing.T) {
	w := compactWorld(t)
	live := list(t, w.bk, "live/")
	var rb Report
	// a lists, reads and puts its bundle. Then b compacts the same objects before a deletes any of them.
	bk := &deleting{Bucket: w.bk, before: func() { rb = compact(t, w.b.s, w.bk) }}
	ra := compact(t, w.a.s, bk)
	if ra.Bundles != 1 || rb.Bundles != 1 || rb.Deleted != len(live) || ra.Deleted != len(live) {
		t.Errorf("the compactions report %+v and %+v, want one bundle and %d deletes each", ra, rb, len(live))
	}
	if got := list(t, w.bk, "live/"); len(got) != 0 {
		t.Errorf("live/ holds %d objects, want none", len(got))
	}
	if got := list(t, w.bk, "archive/"); len(got) != 2 {
		t.Errorf("archive/ holds %v, want the bundles of both machines", got)
	}
	w.sync(w.a)
	w.sync(w.b)
	c := newMachine(t, "c")
	fetch(t, c.s, w.bk)
	sa, sb, sc := stateOf(t, w.a.s), stateOf(t, w.b.s), stateOf(t, c.s)
	if !reflect.DeepEqual(sa, sb) || !reflect.DeepEqual(sa, sc) || len(sa.Heads) != maxLive+2 {
		t.Errorf("the machines differ after two compactions:\na: %d heads\nb: %d heads\nc: %d heads", len(sa.Heads), len(sb.Heads), len(sc.Heads))
	}
}

func TestAFetchDuringACompactionLosesNothing(t *testing.T) {
	w := compactWorld(t)
	c := newMachine(t, "c")
	compacted := false
	// c lists, then a compacts and deletes every live object, and then c gets them.
	bk := &hooked{Bucket: w.bk, get: func(key string) {
		if strings.HasPrefix(key, "live/") && !compacted {
			compacted = true
			if r := compact(t, w.a.s, w.bk); r.Deleted == 0 {
				t.Errorf("the compaction deleted nothing")
			}
		}
	}}
	r := fetch(t, c.s, bk)
	if !compacted || !r.Ended || r.Passes != 2 {
		t.Errorf("the fetch reports %+v, want a second pass that gets the bundle, and an end", r)
	}
	if sa, sc := stateOf(t, w.a.s), stateOf(t, c.s); !reflect.DeepEqual(sa, sc) {
		t.Errorf("the fetch during a compaction holds %d heads, want the %d heads of a", len(sc.Heads), len(sa.Heads))
	}
}

func TestNoObjectKeepsAPurgedBody(t *testing.T) {
	w := newWorld(t)
	// The body is in a live object and in a bundle, and the machine a ingested both.
	putRows(t, w.bk, leakRows())
	bundled := leakRows()
	bundled.Bodies = append(bundled.Bodies, []byte("bundled\n"))
	putArchive(t, w.bk, bundled, 0)
	w.fetch(w.a)

	// The purge arrives, with one more object that holds the body.
	putRows(t, w.bk, purgeRows(secretHash))
	late := leakRows()
	late.Sessions = append(late.Sessions, sqlstore.Provenance{Doc: testDoc, Session: "codex:2"})
	putRows(t, w.bk, late)
	r := fetch(t, w.a.s, w.bk)
	if !r.Ended || r.Deleted != 3 {
		t.Errorf("the fetch reports %+v, want an end and three rewrites", r)
	}
	all, _ := bucketRows(t, w.bk, "")
	if hasBody(all, secretHash) {
		t.Errorf("an object of the bucket holds the purged body after the fetch")
	}
	for _, body := range []string{"hello\n", "bundled\n"} {
		if !hasBody(all, sqlstore.BodyHash([]byte(body))) {
			t.Errorf("the rewrites lost the body %q", body)
		}
	}
	w.fetch(w.b)
	if _, err := w.b.s.Body(secretHash); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("the other machine holds the purged body: %v", err)
	}
	if sa, sb := stateOf(t, w.a.s), stateOf(t, w.b.s); !reflect.DeepEqual(sa, sb) {
		t.Errorf("the machines differ after the purge")
	}
}

func TestASecondCompactChangesNothing(t *testing.T) {
	for name, fill := range map[string]func(t *testing.T, b bucket.Bucket){
		"small objects": func(t *testing.T, b bucket.Bucket) {
			putLive(t, b, 0, maxLive+1)
			putSmall(t, b, maxLive+1, maxSmall+1)
		},
		"bodies that fill a bundle": func(t *testing.T, b bucket.Bucket) {
			for i, body := range bigBodies() {
				putArchive(t, b, docRows(i, body), 0)
			}
			putSmall(t, b, 3, maxSmall+1-3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, b := newMachine(t, "a"), newBucket(t, testRoot, key1)
			fill(t, b)
			fetch(t, m.s, b)
			if r := compact(t, m.s, b); r.Bundles == 0 || r.Deleted == 0 {
				t.Fatalf("the first Compact reports %+v, want bundles and deletes", r)
			}
			before, objectsBefore := tables(t, m), objects(t, b)
			puts := 0
			if r := compact(t, m.s, countingPuts(b, &puts)); r.Bundles != 0 || r.Deleted != 0 || puts != 0 {
				t.Errorf("the second Compact reports %+v after %d puts, want nothing", r, puts)
			}
			if after := objects(t, b); !reflect.DeepEqual(after, objectsBefore) {
				t.Errorf("the second Compact changed the bucket")
			}
			if after := tables(t, m); !reflect.DeepEqual(after, before) {
				t.Errorf("the second Compact changed the store")
			}
			// A fetch after the compaction changes no row either.
			fetch(t, m.s, b)
			if after := tables(t, m); !reflect.DeepEqual(after, before) {
				t.Errorf("a fetch after the compaction changed the store")
			}
		})
	}
}
