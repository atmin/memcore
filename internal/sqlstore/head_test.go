package sqlstore

import (
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// headRow is one row of the table head.
type headRow struct {
	Version, Doc, Level, Kind, Name string
	Forgotten                       bool
}

// headTable returns the rows of the table head of s, sorted by version.
func headTable(t *testing.T, s *Store) []headRow {
	t.Helper()
	rows, err := s.db.Query(`SELECT version, doc, level, kind, name, forgotten FROM head ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []headRow
	for rows.Next() {
		var r headRow
		if err := rows.Scan(&r.Version, &r.Doc, &r.Level, &r.Kind, &r.Name, &r.Forgotten); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// heads returns the versions of all that no version of all names as a parent: the scan that the table head must equal.
func heads(all []Version) []Version {
	named := make(map[string]bool, len(all))
	for _, v := range all {
		for _, p := range v.Parents {
			named[p] = true
		}
	}
	var out []Version
	for _, v := range all {
		if !named[v.ID] {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, comparePaths)
	return out
}

// scannedHeads returns the heads that a scan of the table version of s gives, as rows of the table head.
func scannedHeads(t *testing.T, s *Store) []headRow {
	t.Helper()
	all, err := queryVersions(s.db, `SELECT `+versionColumns+` FROM version`)
	if err != nil {
		t.Fatal(err)
	}
	var out []headRow
	for _, h := range heads(all) {
		out = append(out, headRow{h.ID, h.Doc, h.Level, h.Kind, h.Name, h.Forgotten})
	}
	slices.SortFunc(out, func(a, b headRow) int { return strings.Compare(a.Version, b.Version) })
	return out
}

// parentTable returns the rows of the table parent of s, as "child parent", sorted.
func parentTable(t *testing.T, s *Store) []string {
	t.Helper()
	return texts(t, s.db, `SELECT child || ' ' || parent FROM parent ORDER BY child, parent`)
}

// summaryTable returns the rows of the table summary of s, as "hash kind description", sorted.
func summaryTable(t *testing.T, s *Store) []string {
	t.Helper()
	return texts(t, s.db, `SELECT hash || ' ' || kind || ' ' || description FROM summary ORDER BY hash, kind`)
}

// texts returns the one text column that query selects.
func texts(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// scannedParents returns the parent rows that a scan of the table version of s gives, as "child parent", sorted.
func scannedParents(t *testing.T, s *Store) []string {
	t.Helper()
	all, err := queryVersions(s.db, `SELECT `+versionColumns+` FROM version`)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range all {
		for _, p := range v.Parents {
			out = append(out, v.ID+" "+p)
		}
	}
	slices.Sort(out)
	return out
}

// wantDerivedTables checks that the tables head and parent equal a scan of the table version.
func wantDerivedTables(t *testing.T, s *Store, after string) {
	t.Helper()
	if got, want := headTable(t, s), scannedHeads(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("after %s, the table head is %+v, want the scan %+v", after, got, want)
	}
	if got, want := parentTable(t, s), scannedParents(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("after %s, the table parent is %v, want the scan %v", after, got, want)
	}
}

func TestHeadTableEqualsAScan(t *testing.T) {
	tests := []struct {
		name   string
		writes func(t *testing.T, s *Store)
	}{
		{"a chain", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			v2 := write(t, s, next(v1, "2\n"))
			write(t, s, next(v2, "3\n"))
		}},
		{"a conflict of heads", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			write(t, s, next(v1, "left\n"))
			write(t, s, next(v1, "right\n"))
		}},
		{"a merge", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			left := write(t, s, next(v1, "left\n"))
			right := write(t, s, next(v1, "right\n"))
			write(t, s, Change{Parents: []string{left.ID, right.ID}, Kind: "memory", Name: "fact", Body: []byte("merge\n")})
		}},
		{"a forget", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			write(t, s, forget(v1))
		}},
		{"a return", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			gone := write(t, s, forget(v1))
			write(t, s, Change{Parents: []string{gone.ID}, Kind: "memory", Name: "fact", Body: []byte("back\n")})
		}},
		{"a move", func(t *testing.T, s *Store) {
			v1 := write(t, s, first("memory", "fact", "1\n"))
			write(t, s, Change{Parents: []string{v1.ID}, Level: "dev/app", Kind: "memory", Name: "payments/fact", Body: []byte("1\n")})
		}},
		{"two documents on one path", func(t *testing.T, s *Store) {
			write(t, s, first("memory", "fact", "a\n"))
			write(t, s, first("memory", "fact", "b\n"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			write(t, s, first("note", "other", "other\n"))
			tt.writes(t, s)
			wantDerivedTables(t, s, tt.name)
			if len(headTable(t, s)) == 0 {
				t.Errorf("the table head is empty")
			}
		})
	}
}

// chain returns three versions of one document as a fetch inserts them: a first version, a child and a grandchild.
func chain() []Version {
	var out []Version
	var parents []string
	for i, body := range []string{"1\n", "2\n", "3\n"} {
		v := Version{Fields: Fields{Doc: refDoc, Parents: parents, Kind: "memory", Name: "fact", Body: BodyHash([]byte(body))},
			Machine: "elsewhere", Time: int64(i + 1)}
		v.ID = VersionID(v.Fields)
		out = append(out, v)
		parents = []string{v.ID}
	}
	return out
}

// insertAll inserts versions with insertVersion in one transaction, as a fetch does.
func insertAll(t *testing.T, s *Store, versions ...Version) {
	t.Helper()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, v := range versions {
		if err := insertVersion(tx, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestHeadTableWhenAChildArrivesFirst(t *testing.T) {
	c := chain()
	for _, order := range [][]int{{2, 1, 0}, {2, 0, 1}, {1, 2, 0}, {0, 2, 1}} {
		s := newStore(t)
		for i, n := range order {
			insertAll(t, s, c[n])
			wantDerivedTables(t, s, "the insert "+string(rune('1'+i)))
		}
		if got := headTable(t, s); len(got) != 1 || got[0].Version != c[2].ID {
			t.Errorf("the order %v gives the heads %+v, want only %s", order, got, c[2].ID)
		}
	}
}

func TestHeadTableAfterARepeatedInsert(t *testing.T) {
	s := newStore(t)
	c := chain()
	insertAll(t, s, c...)
	for _, v := range c {
		again := v
		again.Machine, again.Time = "third", 99
		insertAll(t, s, again)
		wantDerivedTables(t, s, "a repeated insert of "+v.ID)
	}
	if got := headTable(t, s); len(got) != 1 || got[0].Version != c[2].ID {
		t.Errorf("the heads are %+v, want only %s", got, c[2].ID)
	}
	if n := count(t, s.db, "version"); n != 3 {
		t.Errorf("the store holds %d versions, want 3", n)
	}

	// A first write that is repeated after later versions exist changes neither table.
	s = newStore(t)
	firstWrite := first("memory", "fact", "1\n")
	v1 := write(t, s, firstWrite)
	v2 := write(t, s, next(v1, "2\n"))
	again := write(t, s, firstWrite)
	if again.ID != v1.ID {
		t.Errorf("the repeated first write gave %s, want %s", again.ID, v1.ID)
	}
	wantDerivedTables(t, s, "a repeated first write")
	if got := headTable(t, s); len(got) != 1 || got[0].Version != v2.ID {
		t.Errorf("the heads are %+v, want only %s", got, v2.ID)
	}
}

func TestRebuildMakesTheSameTables(t *testing.T) {
	s := newStore(t)
	v1 := write(t, s, first("memory", "fact", "---\ndescription: Read when you need the fact.\n---\n\n1\n"))
	left := write(t, s, next(v1, "left\n"))
	write(t, s, next(v1, "right\n"))
	gone := write(t, s, forget(left))
	write(t, s, Change{Parents: []string{gone.ID}, Level: "dev", Kind: "memory", Name: "back", Body: []byte("back\n")})
	const shared = "#!/bin/sh\n# Run when you check.\n"
	write(t, s, Change{Doc: NewDocID(), Kind: "script", Name: "check", Exec: true, Body: []byte(shared)})
	write(t, s, first("skill", "check/check.sh", shared))
	leak := write(t, s, first("script", "leak", "#!/bin/sh\n# Run when you leak.\n"))
	purge(t, s, leak.Body)
	heads, parents, summaries := headTable(t, s), parentTable(t, s), summaryTable(t, s)
	// The write before the purge made a summary of the purged body, and a rebuild makes none.
	summaries = slices.DeleteFunc(summaries, func(r string) bool { return strings.HasPrefix(r, leak.Body) })

	for _, table := range []string{"head", "parent", "summary"} {
		if _, err := s.db.Exec(`DELETE FROM ` + table); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}

	if got := headTable(t, s); !reflect.DeepEqual(got, heads) {
		t.Errorf("the rebuilt table head is %+v, want %+v", got, heads)
	}
	if got := parentTable(t, s); !reflect.DeepEqual(got, parents) {
		t.Errorf("the rebuilt table parent is %v, want %v", got, parents)
	}
	if got := summaryTable(t, s); !reflect.DeepEqual(got, summaries) {
		t.Errorf("the rebuilt table summary is %v, want %v", got, summaries)
	}
	if !slices.Contains(summaries, BodyHash([]byte(shared))+" script Run when you check.") ||
		!slices.Contains(summaries, BodyHash([]byte(shared))+" skill ") {
		t.Errorf("the summaries %v hold no row for each kind of the shared body", summaries)
	}

	// A second rebuild over full tables gives the same tables.
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	wantDerivedTables(t, s, "a second rebuild")
	if got := summaryTable(t, s); !reflect.DeepEqual(got, summaries) {
		t.Errorf("the table summary after a second rebuild is %v, want %v", got, summaries)
	}
}

func TestHeadsAt(t *testing.T) {
	s := newStore(t)
	root := write(t, s, first("memory", "root", "root\n"))
	dev1 := write(t, s, Change{Doc: NewDocID(), Level: "dev", Kind: "memory", Name: "a", Body: []byte("1\n")})
	dev := write(t, s, next(dev1, "2\n"))
	app := write(t, s, Change{Doc: NewDocID(), Level: "dev/app", Kind: "note", Name: "n", Body: []byte("n\n")})
	gone := write(t, s, forget(app))
	other := write(t, s, Change{Doc: NewDocID(), Level: "dev/other", Kind: "plan", Name: "p", Body: []byte("p\n")})
	moved := write(t, s, Change{Parents: []string{other.ID}, Level: "work", Kind: "plan", Name: "p", Body: []byte("p\n")})

	tests := []struct {
		levels []string
		want   []Version
	}{
		{nil, nil},
		{[]string{""}, []Version{root}},
		{[]string{"dev"}, []Version{dev}},
		{[]string{"dev/app", "", "dev"}, []Version{root, dev, gone}},
		{[]string{"dev/other"}, nil},
		{[]string{"work", "work"}, []Version{moved}},
		{[]string{"none"}, nil},
	}
	for _, tt := range tests {
		got, err := s.HeadsAt(tt.levels)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ids(got), ids(tt.want)) {
			t.Errorf("HeadsAt(%q) = %v, want %v", tt.levels, ids(got), ids(tt.want))
		}
	}
	all, err := s.HeadsAt([]string{"", "dev", "dev/app", "dev/other", "work"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(all, headsOf(t, s)) {
		t.Errorf("HeadsAt of every level gives %v, want the heads %v", ids(all), ids(headsOf(t, s)))
	}
}
