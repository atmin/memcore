package wiki

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	historyPagePath   = Prefix + "history"
	historyAPIPath    = Prefix + "api/history"
	historyVersionAPI = historyAPIPath + "/version"
)

// ErrBadHistoryQuery marks an invalid history selector. The server answers it with 400.
var ErrBadHistoryQuery = errors.New("give one history scope, full document id or exact document path, or a full version id for detail")

// HistoryQuery selects a scope, a document, or an exact historical path. An empty scope names the root.
type HistoryQuery struct {
	Scope     *string
	Doc       string
	Path      string
	Recursive bool
}

// History is a metadata list. CanRecurse reports whether its scope is a level.
type History struct {
	Rows       []HistoryRow `json:"rows"`
	CanRecurse bool         `json:"can_recurse"`
}

// HistoryRow is one change in the CLI and wiki lists. It carries no body or session.
type HistoryRow struct {
	MissingParentIDs []string  `json:"missing_parent_ids,omitempty"`
	ClockDiscrepancy bool      `json:"clock_discrepancy,omitempty"`
	VersionID        string    `json:"version_id"`
	DocID            string    `json:"doc_id"`
	Time             time.Time `json:"time"`
	Action           string    `json:"action"`
	Path             string    `json:"path"`
	From             []string  `json:"from,omitempty"`
	Executable       *bool     `json:"executable,omitempty"`
	Parents          []string  `json:"parents"`
	Reason           string    `json:"reason,omitempty"`
	Held             bool      `json:"held"`
	MissingParent    bool      `json:"missing_parent,omitempty"`
}

// HistoryVersion is the detail of one version. A readable body has Text, even when it is empty.
type HistoryVersion struct {
	VersionID string   `json:"version_id"`
	DocID     string   `json:"doc_id"`
	Path      string   `json:"path"`
	Parents   []string `json:"parents"`
	State     string   `json:"state"`
	Text      *string  `json:"text,omitempty"`
}

func (s *Server) serveHistory(w http.ResponseWriter, r *http.Request) {
	q, err := historyQuery(r.URL.RawQuery)
	if err != nil {
		reply(w)(nil, err)
		return
	}
	list, err := s.Backend.History(r.Context(), q)
	if list.Rows == nil {
		list.Rows = []HistoryRow{}
	}
	reply(w)(list, err)
}

func (s *Server) serveHistoryVersion(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	ids := q["id"]
	if err != nil || len(q) != 1 || len(ids) != 1 || !fullHistoryID(ids[0], 64) {
		reply(w)(nil, ErrBadHistoryQuery)
		return
	}
	reply(w)(s.Backend.HistoryVersion(r.Context(), ids[0]))
}

func historyQuery(raw string) (HistoryQuery, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return HistoryQuery{}, ErrBadHistoryQuery
	}
	var q HistoryQuery
	selectors := 0
	for key, vs := range values {
		if len(vs) != 1 {
			return HistoryQuery{}, ErrBadHistoryQuery
		}
		v := vs[0]
		switch {
		case key == "scope" && (v == "" || cleanHistoryPath(v)):
			q.Scope = &v
		case key == "doc" && fullHistoryID(v, 32):
			q.Doc = v
		case key == "path" && cleanHistoryPath(v):
			q.Path = v
		case key == "recursive" && v == "1":
			q.Recursive = true
			continue
		default:
			return HistoryQuery{}, ErrBadHistoryQuery
		}
		selectors++
	}
	if selectors != 1 || (q.Recursive && q.Scope == nil) {
		return HistoryQuery{}, ErrBadHistoryQuery
	}
	return q, nil
}

func fullHistoryID(id string, length int) bool {
	return len(id) == length && strings.IndexFunc(id, func(r rune) bool {
		return !('0' <= r && r <= '9' || 'a' <= r && r <= 'f')
	}) < 0
}

// cleanHistoryPath reports whether p has the form of a canonical path in the store.
func cleanHistoryPath(p string) bool {
	return p != "" && p != "." && p != ".." && path.Clean(p) == p && utf8.ValidString(p) &&
		!strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "../") && !strings.HasPrefix(p, "-/") && !strings.ContainsRune(p, 0)
}

func underHistory(p string) bool {
	return p == historyPagePath || strings.HasPrefix(p, historyPagePath+"/") ||
		p == historyAPIPath || strings.HasPrefix(p, historyAPIPath+"/")
}

// allowHistoryRoute rejects malformed history paths before ServeMux can redirect them.
func allowHistoryRoute(u *url.URL) bool {
	if !underHistory(u.Path) && !underHistory(path.Clean(u.Path)) {
		return true
	}
	raw := u.EscapedPath()
	switch raw {
	case historyAPIPath, historyVersionAPI, historyPagePath, historyPagePath + "/", historyPagePath + "/scope":
		return true
	}
	rest, ok := strings.CutPrefix(raw, historyPagePath+"/")
	if !ok {
		return false
	}
	kind, value, _ := strings.Cut(rest, "/")
	switch kind {
	case "scope":
		p, err := url.PathUnescape(value)
		return err == nil && strings.Count(p, "/") == strings.Count(value, "/") && cleanHistoryPath(p)
	case "doc":
		return fullHistoryID(value, 32)
	case "version":
		return fullHistoryID(value, 64)
	}
	return false
}
