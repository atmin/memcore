package sqlstore

import (
	"cmp"
	"database/sql"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// versions reads the versions that where selects from the copy and the outbox, and joins them by id.
// For an id in both files, it keeps the row of the copy. It opens the copy for this read only.
func (s *Store) versions(where string, args ...any) ([]Version, error) {
	cp, err := s.openCopy()
	if err != nil {
		return nil, err
	}
	if cp != nil {
		defer cp.Close()
	}
	return joinVersions(s.db, cp, where, args...)
}

// joinVersions reads the versions that where selects from the outbox and the copy, which may be nil.
// For an id in both files, it keeps the row of the copy.
func joinVersions(outbox querier, cp *sql.DB, where string, args ...any) ([]Version, error) {
	query := `SELECT ` + versionColumns + ` FROM version WHERE ` + where
	local, err := queryVersions(outbox, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read the outbox: %w", err)
	}
	if cp == nil {
		return local, nil
	}
	shared, err := queryVersions(cp, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read the copy: %w", err)
	}
	if len(local) == 0 {
		return shared, nil
	}
	ids := make(map[string]bool, len(local))
	for _, v := range local {
		ids[v.ID] = true
	}
	for _, v := range shared {
		delete(ids, v.ID) // the copy holds it too
	}
	for _, v := range local {
		if ids[v.ID] {
			shared = append(shared, v)
		}
	}
	return shared, nil
}

// heads returns the versions of all that no version of all names as a parent.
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

// comparePaths orders versions by level, kind and name, then the newest first, then by id.
func comparePaths(a, b Version) int {
	return cmp.Or(
		cmp.Compare(a.Level, b.Level),
		cmp.Compare(a.Kind, b.Kind),
		cmp.Compare(a.Name, b.Name),
		cmp.Compare(b.Time, a.Time),
		cmp.Compare(a.ID, b.ID),
	)
}

// Heads returns every head of every document, a forget too, over the copy and the outbox.
// It orders them by level, kind and name, then the newest first.
func (s *Store) Heads() ([]Version, error) {
	all, err := s.versions(`1`)
	if err != nil {
		return nil, fmt.Errorf("read the heads: %w", err)
	}
	return heads(all), nil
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

// Body returns the stored bytes of the body with hash, from the copy or the outbox.
func (s *Store) Body(hash string) ([]byte, error) {
	cp, err := s.openCopy()
	if err != nil {
		return nil, err
	}
	if cp != nil {
		defer cp.Close()
	}
	b, err := body(s.db, cp, hash)
	if err != nil {
		return nil, fmt.Errorf("read the body %s: %w", hash, err)
	}
	return b, nil
}

// Description returns the description of the body with hash as a document of kind, which a write derived
// from the body. A purged body has no description.
func (s *Store) Description(hash, kind string) (string, error) {
	cp, err := s.openCopy()
	if err != nil {
		return "", err
	}
	if cp != nil {
		defer cp.Close()
	}
	purged, err := isPurged(s.db, cp, hash)
	if err != nil {
		return "", fmt.Errorf("read the description of %s: %w", hash, err)
	}
	if purged {
		return "", fmt.Errorf("read the description of %s: %w", hash, ErrPurged)
	}
	files := []querier{s.db}
	if cp != nil {
		files = []querier{cp, s.db}
	}
	for _, q := range files {
		var d string
		found, err := queryOne(q, "summary", &d, `SELECT description FROM summary WHERE hash = ? AND kind = ?`, hash, kind)
		if err != nil {
			return "", fmt.Errorf("read the description of %s: %w", hash, err)
		}
		if found {
			return d, nil
		}
	}
	return "", fmt.Errorf("read the description of %s as a %s: %w", hash, kind, ErrNotFound)
}

// body reads the body with hash from the copy, which may be nil, and then from the outbox.
// It returns ErrPurged when either file marks the hash as purged.
func body(outbox querier, cp *sql.DB, hash string) ([]byte, error) {
	purged, err := isPurged(outbox, cp, hash)
	if err != nil {
		return nil, err
	}
	if purged {
		return nil, ErrPurged
	}
	files := []querier{outbox}
	if cp != nil {
		files = []querier{cp, outbox}
	}
	for _, q := range files {
		var b []byte
		found, err := queryOne(q, "content", &b, `SELECT bytes FROM content WHERE hash = ?`, hash)
		if err != nil {
			return nil, err
		}
		if found {
			if b == nil {
				b = []byte{}
			}
			return b, nil
		}
	}
	return nil, ErrNotFound
}

// Render returns the document of a version as a file. A memory, a plan and a note with a frontmatter get
// the key name back, as the last part of the name of the row. Every other body is returned byte for byte.
func (s *Store) Render(v Version) ([]byte, error) {
	if v.Forgotten {
		return nil, fmt.Errorf("render %s: a forget has no body: %w", v.ID, ErrNotFound)
	}
	b, err := s.Body(v.Body)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", v.ID, err)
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
