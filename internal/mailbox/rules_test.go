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
