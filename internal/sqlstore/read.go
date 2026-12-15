package sqlstore

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// versions reads the versions that where selects.
func (s *Store) versions(where string, args ...any) ([]Version, error) {
	return queryVersions(s.db, `SELECT `+versionColumns+` FROM version WHERE `+where, args...)
}

// headsOfDoc returns the heads of the document doc, from the table head.
func headsOfDoc(q querier, doc string) ([]Version, error) {
	hs, err := queryVersions(q, headsQuery+`head.doc = ?`, doc)
	if err != nil {
		return nil, fmt.Errorf("read the heads of %s: %w", doc, err)
	}
	slices.SortFunc(hs, comparePaths)
	return hs, nil
}

// comparePaths orders versions by level, kind and name, then the newest first, then by id. It stops at the
// first field that differs, because Heads sorts every head with it.
func comparePaths(a, b Version) int {
	if c := strings.Compare(a.Level, b.Level); c != 0 {
		return c
	}
	if c := strings.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	if c := cmp.Compare(b.Time, a.Time); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// headsQuery selects the versions of the table head that where selects, in the order of the index head_path.
// So the sort of comparePaths finds them nearly sorted.
const headsQuery = `SELECT ` + versionColumns + ` FROM head CROSS JOIN version ON version.id = head.version WHERE `

// headsOrder orders the rows of headsQuery by the index head_path.
const headsOrder = ` ORDER BY head.level, head.kind, head.name`

// Heads returns every head of every document, a forget too, from the table head.
// It orders them by level, kind and name, then the newest first.
func (s *Store) Heads() ([]Version, error) {
	var n int
	if _, err := queryOne(s.db, &n, `SELECT count(*) FROM head`); err != nil {
		return nil, fmt.Errorf("count the heads: %w", err)
	}
	hs, err := queryVersionsCap(s.db, n, headsQuery+`1`+headsOrder)
	if err != nil {
		return nil, fmt.Errorf("read the heads: %w", err)
	}
	slices.SortFunc(hs, comparePaths)
	return hs, nil
}

// HeadsAt returns the heads of the given levels, a forget too, in the order of Heads.
func (s *Store) HeadsAt(levels []string) ([]Version, error) {
	if len(levels) == 0 {
		return nil, nil
	}
	args := make([]any, len(levels))
	for i, l := range levels {
		args[i] = l
	}
	hs, err := queryVersions(s.db, headsQuery+`head.level IN (?`+strings.Repeat(", ?", len(levels)-1)+`)`+headsOrder, args...)
	if err != nil {
		return nil, fmt.Errorf("read the heads of %d levels: %w", len(levels), err)
	}
	slices.SortFunc(hs, comparePaths)
	return hs, nil
}

// HeadsAsOf returns the heads of the given levels at the time at, a forget too, in the order of Heads. A version
// counts when its write time is at or earlier. A head is a counted version that no counted version names as a
// parent. It reads the tables version and parent, and not the table head.
func (s *Store) HeadsAsOf(levels []string, at int64) ([]Version, error) {
	if len(levels) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(levels)+2)
	for _, l := range levels {
		args = append(args, l)
	}
	args = append(args, at, at)
	hs, err := s.versions(`version.level IN (?`+strings.Repeat(", ?", len(levels)-1)+`) AND version.time <= ?
		AND NOT EXISTS (SELECT 1 FROM parent CROSS JOIN version AS child ON child.id = parent.child
			WHERE parent.parent = version.id AND child.time <= ?)`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the heads of %d levels at %d: %w", len(levels), at, err)
	}
	slices.SortFunc(hs, comparePaths)
	return hs, nil
}

// History returns the versions of the document doc from its heads back. Each version comes before its parents,
// and of two versions that could come next, the newer comes first.
func (s *Store) History(doc string) ([]Version, error) {
	all, err := s.versions(`doc = ?`, doc)
	if err != nil {
		return nil, fmt.Errorf("read the history of %s: %w", doc, err)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("read the history of %s: %w", doc, ErrNotFound)
	}
	return history(all), nil
}

// HistoryList holds version metadata and the immediate parents that the store knows.
// Held marks the listed versions that are current heads and still wait for an accept.
type HistoryList struct {
	Versions []Version
	Parents  map[string]Version
	Held     map[string]bool
}

// ScopeHistory reads the versions that touch a level or folder, newest first, then by id.
// An empty folder selects the decoded level. A nonempty folder is its full path without a trailing slash.
// Only a level can include child levels. The list includes versions that move out of the scope.
func (s *Store) ScopeHistory(level, folder string, recursive bool) (HistoryList, error) {
	list, _, err := s.scopeHistory(level, folder, recursive, 0)
	return list, err
}

// HistoryIDCollisions holds prefixes that name more than one id in the store.
type HistoryIDCollisions struct {
	Versions  map[string]bool
	Documents map[string]bool
}

// ScopeHistoryWithCollisions also reads prefixes that collide at the given length, in the same transaction.
func (s *Store) ScopeHistoryWithCollisions(level, folder string, recursive bool, prefixLen int) (HistoryList, HistoryIDCollisions, error) {
	return s.scopeHistory(level, folder, recursive, prefixLen)
}

func (s *Store) scopeHistory(level, folder string, recursive bool, prefixLen int) (HistoryList, HistoryIDCollisions, error) {
	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HistoryList{}, HistoryIDCollisions{}, fmt.Errorf("begin the scope history read: %w", err)
	}
	defer tx.Rollback()
	list, err := readScopeHistory(tx, level, folder, recursive)
	if err != nil || prefixLen <= 0 || len(list.Versions) == 0 {
		return list, HistoryIDCollisions{}, err
	}
	collisions, err := historyIDCollisions(tx, prefixLen)
	if err != nil {
		return HistoryList{}, HistoryIDCollisions{}, fmt.Errorf("read the history id collisions: %w", err)
	}
	return list, collisions, nil
}

func historyIDCollisions(q querier, prefixLen int) (HistoryIDCollisions, error) {
	rows, err := q.Query(`SELECT 0, substr(id, 1, ?1) AS prefix FROM version GROUP BY prefix HAVING count(*) > 1
		UNION ALL SELECT 1, substr(doc, 1, ?1) AS prefix FROM (SELECT DISTINCT doc FROM version)
		GROUP BY prefix HAVING count(*) > 1`, prefixLen)
	if err != nil {
		return HistoryIDCollisions{}, err
	}
	defer rows.Close()
	collisions := HistoryIDCollisions{Versions: make(map[string]bool), Documents: make(map[string]bool)}
	for rows.Next() {
		var doc bool
		var prefix string
		if err := rows.Scan(&doc, &prefix); err != nil {
			return HistoryIDCollisions{}, err
		}
		if doc {
			collisions.Documents[prefix] = true
		} else {
			collisions.Versions[prefix] = true
		}
	}
	return collisions, rows.Err()
}

func readScopeHistory(q querier, level, folder string, recursive bool) (HistoryList, error) {
	recursive = recursive && folder == ""
	// Select candidates by level, then include their immediate parents for both matching and display.
	// Match folders in Go with the same path rules as the wiki.
	versions, err := queryVersions(q, `WITH matching(id) AS (
			SELECT id FROM version WHERE level = ?1 OR (?2 AND (?1 = '' OR instr(level, ?1 || '/') = 1))
		), candidates(id) AS (
			SELECT id FROM matching
			UNION SELECT parent.child FROM matching JOIN parent ON parent.parent = matching.id
		)`+historyRelated, level, recursive)
	if err != nil {
		return HistoryList{}, fmt.Errorf("read the versions touching level %q: %w", level, err)
	}
	matches := func(v Version) bool {
		if v.Level != level {
			return recursive && (level == "" || strings.HasPrefix(v.Level, level+"/"))
		}
		if folder == "" {
			return true
		}
		// A version without a valid path can appear in its level or through a parent in the folder.
		// Its own path cannot match a folder.
		p, err := PathOf(v.Level, v.Kind, v.Name)
		return err == nil && strings.HasPrefix(p, folder+"/")
	}
	return collectHistory(q, versions, matches, true)
}

// historyRelated reads candidates and their known immediate parents without document bodies.
const historyRelated = `, related(id) AS (
		SELECT id FROM candidates
		UNION SELECT parent.parent FROM candidates JOIN parent ON parent.child = candidates.id
	)
	SELECT ` + versionColumns + ` FROM related JOIN version ON version.id = related.id
	ORDER BY version.time DESC, version.id`

// DocumentHistory reads the metadata of one document from its heads back.
func (s *Store) DocumentHistory(doc string) (HistoryList, error) {
	list, err := s.selectedHistory(`doc = ?`, []any{doc}, func(v Version) bool { return v.Doc == doc })
	if err != nil {
		return HistoryList{}, fmt.Errorf("read the history metadata of %s: %w", doc, err)
	}
	if len(list.Versions) == 0 {
		return HistoryList{}, fmt.Errorf("read the history metadata of %s: %w", doc, ErrNotFound)
	}
	list.Versions = history(list.Versions)
	return list, nil
}

// PathHistory reads versions written at one path, newest first, then by id. It includes every document id.
func (s *Store) PathHistory(level, kind, name string) (HistoryList, error) {
	list, err := s.selectedHistory(`level = ? AND kind = ? AND name = ?`, []any{level, kind, name}, func(v Version) bool {
		return v.Level == level && v.Kind == kind && v.Name == name
	})
	if err != nil {
		return HistoryList{}, fmt.Errorf("read the history metadata of %s: %w", where(level, kind, name), err)
	}
	return list, nil
}

func (s *Store) selectedHistory(where string, args []any, matches func(Version) bool) (HistoryList, error) {
	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HistoryList{}, fmt.Errorf("begin the history read: %w", err)
	}
	defer tx.Rollback()
	versions, err := queryVersions(tx, `WITH candidates(id) AS (SELECT id FROM version WHERE `+where+`)`+historyRelated, args...)
	if err != nil {
		return HistoryList{}, fmt.Errorf("read the versions and their parents: %w", err)
	}
	return collectHistory(tx, versions, matches, false)
}

func collectHistory(q querier, versions []Version, matches func(Version) bool, includeMoves bool) (HistoryList, error) {
	all := make(map[string]Version, len(versions))
	matching := make(map[string]bool, len(versions))
	for _, v := range versions {
		all[v.ID] = v
		matching[v.ID] = matches(v)
	}
	list := HistoryList{Parents: make(map[string]Version)}
	for _, v := range versions {
		if !matching[v.ID] && !(includeMoves && slices.ContainsFunc(v.Parents, func(id string) bool { return matching[id] })) {
			continue
		}
		list.Versions = append(list.Versions, v)
		for _, id := range v.Parents {
			if parent, ok := all[id]; ok {
				list.Parents[id] = parent
			}
		}
	}
	held, err := historyHeld(q, list.Versions)
	if err != nil {
		return HistoryList{}, fmt.Errorf("read the held versions of the history: %w", err)
	}
	list.Held = held
	return list, nil
}

func historyHeld(q querier, versions []Version) (map[string]bool, error) {
	// Keep only ids of kinds that wait. A scope can list many versions that need no accept.
	waits := make(map[string]bool)
	for _, v := range versions {
		if Waits(v.Kind) {
			waits[v.ID] = true
		}
	}
	rows, err := q.Query(`SELECT head.version FROM head WHERE ` + unacceptedHeads)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	held := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if waits[id] {
			held[id] = true
		}
	}
	return held, rows.Err()
}

// VersionsByPrefix returns each version, of any document, whose id starts with prefix, ordered by id. A prefix
// is lower-case hex, as a version id is.
func (s *Store) VersionsByPrefix(prefix string) ([]Version, error) {
	vs, err := s.versions(`id >= ? AND id < ? ORDER BY id`, prefix, prefix+"g") // "g" sorts after every hex digit
	if err != nil {
		return nil, fmt.Errorf("find the versions whose id starts with %s: %w", prefix, err)
	}
	return vs, nil
}

// history orders the versions of one document from its heads back: a version comes after all its children.
func history(versions []Version) []Version {
	all := make(map[string]Version, len(versions))
	for _, v := range versions {
		all[v.ID] = v
	}
	children := map[string]int{}
	for _, v := range all {
		for _, p := range v.Parents {
			children[p]++
		}
	}
	var ready, out []Version
	for id, v := range all {
		if children[id] == 0 {
			ready = append(ready, v)
		}
	}
	newest := func(a, b Version) int { return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.ID, b.ID)) }
	for len(ready) > 0 {
		slices.SortFunc(ready, newest)
		v := ready[0]
		ready = ready[1:]
		out = append(out, v)
		for _, p := range v.Parents {
			children[p]--
			if parent, ok := all[p]; ok && children[p] == 0 {
				ready = append(ready, parent)
			}
		}
	}
	return out
}

// Body returns the stored bytes of the body with hash.
func (s *Store) Body(hash string) ([]byte, error) {
	b, err := body(s.db, hash)
	if err != nil {
		return nil, fmt.Errorf("read the body %s: %w", hash, err)
	}
	return b, nil
}

// Description returns the description of the body with hash as a document of kind, which a write derived
// from the body. A purged body has no description.
func (s *Store) Description(hash, kind string) (string, error) {
	purged, err := isPurged(s.db, hash)
	if err != nil {
		return "", fmt.Errorf("read the description of %s: %w", hash, err)
	}
	if purged {
		return "", fmt.Errorf("read the description of %s: %w", hash, ErrPurged)
	}
	var d string
	found, err := queryOne(s.db, &d, `SELECT description FROM summary WHERE hash = ? AND kind = ?`, hash, kind)
	if err != nil {
		return "", fmt.Errorf("read the description of %s: %w", hash, err)
	}
	if !found {
		return "", fmt.Errorf("read the description of %s as a %s: %w", hash, kind, ErrNotFound)
	}
	return d, nil
}

// body reads the body with hash. It returns ErrPurged when the store marks the hash as purged.
func body(q querier, hash string) ([]byte, error) {
	purged, err := isPurged(q, hash)
	if err != nil {
		return nil, err
	}
	if purged {
		return nil, ErrPurged
	}
	var b []byte
	found, err := queryOne(q, &b, `SELECT bytes FROM content WHERE hash = ?`, hash)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// Render returns the document of a version as a file. A memory, a plan and a note with a frontmatter get
// the key name back, as the last part of the name of the row. Every other body is returned byte for byte.
func (s *Store) Render(v Version) ([]byte, error) {
	return renderVersion(s.db, v)
}

// RenderVersion reads a full version id and renders its body from the same read transaction.
// When a version exists but its body cannot be rendered, the version and the body error are both returned.
func (s *Store) RenderVersion(id string) (Version, []byte, error) {
	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Version{}, nil, fmt.Errorf("begin the version read: %w", err)
	}
	defer tx.Rollback()
	v, found, err := versionByID(tx, id)
	if err != nil {
		return Version{}, nil, err
	}
	if !found {
		return Version{}, nil, fmt.Errorf("find the version %s: %w", id, ErrNotFound)
	}
	b, err := renderVersion(tx, v)
	return v, b, err
}

func renderVersion(q querier, v Version) ([]byte, error) {
	if v.Forgotten {
		return nil, fmt.Errorf("render %s: a forget has no body: %w", v.ID, ErrNotFound)
	}
	b, err := body(q, v.Body)
	if err != nil {
		return nil, fmt.Errorf("render %s: read the body %s: %w", v.ID, v.Body, err)
	}
	return render(v.Kind, v.Name, b), nil
}

// plainName matches a name that YAML reads back as the same string without quotes, unless it is a word of
// yamlWords. A name that starts with a digit could read as a number or a date, so it gets quotes.
var plainName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)

// yamlWords are the plain words that a YAML reader takes for a boolean or a null, in lower case.
var yamlWords = []string{"true", "false", "yes", "no", "on", "off", "y", "n", "null"}

// render puts the key name back into the frontmatter of a stored body of a memory, a plan or a note.
func render(kind, name string, body []byte) []byte {
	if !slices.Contains([]string{"memory", "plan", "note"}, kind) {
		return body
	}
	lines, end := frontmatterLines(body)
	if end < 0 {
		return body
	}
	value := path.Base(name)
	if !plainName.MatchString(value) || slices.Contains(yamlWords, strings.ToLower(value)) {
		value = strconv.Quote(value)
	}
	eol := "\n"
	if strings.HasSuffix(lines[0], "\r\n") {
		eol = "\r\n"
	}
	out := make([]byte, 0, len(body)+len(value)+8)
	out = append(out, lines[0]...)
	out = append(out, "name: "+value+eol...)
	return append(out, body[len(lines[0]):]...)
}
