package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// nearBoost multiplies the score of a document at a level on the path of the working directory.
const nearBoost = 2

// RankDoc is one document that Rank reads. Near marks a document at a level on the path of the working directory.
type RankDoc struct {
	Path, Description, Body string
	Near                    bool
}

// RankHit is one document that Rank found. Index is the place of the document in the input, and Text is the cut of
// FTS5 around the match, as rankText chooses it.
type RankHit struct {
	Index int
	Text  string
}

// Rank builds an FTS5 index of docs in a database in memory, and returns the documents that hold every word, the
// best first, at most limit of them. A limit of 0 or less keeps every hit. The score of a document is the sum of
// the bm25 of each column, with the weights 10 for the path, 5 for the description and 1 for the body, times
// nearBoost for a Near document. Each column has its own index, so bm25 measures the length of each column apart,
// and a long body does not weaken a match in the path. A tie goes
// to the lower index. Each word is a quoted string of FTS5, so no word is an operator, and a word with a space in it
// is a phrase. With prefix, the last word also matches as a prefix. No word gives an error, and no match gives no
// hit.
func Rank(docs []RankDoc, words []string, prefix bool, limit int) ([]RankHit, error) {
	query := rankQuery(words, prefix)
	if query == "" {
		return nil, errors.New("rank the documents: no word")
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("rank the documents: open the index: %w", err)
	}
	defer db.Close()
	// Each connection to :memory: has its own database, so one connection holds the index.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE doc USING fts5 (path, description, body, tokenize = 'unicode61')`); err != nil {
		return nil, fmt.Errorf("rank the documents: create the index: %w", err)
	}
	for _, c := range rankColumns {
		if _, err := db.Exec(`CREATE VIRTUAL TABLE ` + c.table + ` USING fts5 (text, tokenize = 'unicode61')`); err != nil {
			return nil, fmt.Errorf("rank the documents: create the index of the %s: %w", c.name, err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, fmt.Errorf("rank the documents: fill the index: %w", err)
	}
	defer tx.Rollback()
	insert, err := tx.Prepare(`INSERT INTO doc (rowid, path, description, body) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return nil, fmt.Errorf("rank the documents: fill the index: %w", err)
	}
	columns := make([]*sql.Stmt, len(rankColumns))
	for j, c := range rankColumns {
		if columns[j], err = tx.Prepare(`INSERT INTO ` + c.table + ` (rowid, text) VALUES (?, ?)`); err != nil {
			return nil, fmt.Errorf("rank the documents: fill the index of the %s: %w", c.name, err)
		}
		defer columns[j].Close()
	}
	for i, d := range docs {
		if _, err := insert.Exec(i, d.Path, d.Description, d.Body); err != nil {
			return nil, fmt.Errorf("rank the documents: index %s: %w", d.Path, err)
		}
		for j, text := range []string{d.Path, d.Description, d.Body} {
			if _, err := columns[j].Exec(i, text); err != nil {
				return nil, fmt.Errorf("rank the documents: index the %s of %s: %w", rankColumns[j].name, d.Path, err)
			}
		}
	}
	if err := insert.Close(); err != nil {
		return nil, fmt.Errorf("rank the documents: fill the index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("rank the documents: fill the index: %w", err)
	}
	scores, err := columnScores(db, rankAnyQuery(words, prefix))
	if err != nil {
		return nil, err
	}
	markOpen, markClose := rankMarks(docs)
	rows, err := db.Query(`SELECT rowid,
		snippet(doc, 2, ?1, ?2, '…', 16), snippet(doc, 1, ?1, ?2, '…', 16), snippet(doc, 0, ?1, ?2, '…', 16)
		FROM doc WHERE doc MATCH ?3`, markOpen, markClose, query)
	if err != nil {
		return nil, fmt.Errorf("rank the documents: search: %w", err)
	}
	defer rows.Close()
	type scored struct {
		RankHit
		score float64
	}
	var all []scored
	for rows.Next() {
		var s scored
		var body, description, path string
		if err := rows.Scan(&s.Index, &body, &description, &path); err != nil {
			return nil, fmt.Errorf("rank the documents: search: %w", err)
		}
		s.Text = rankText(body, description, path, markOpen, markClose)
		s.score = scores[s.Index]
		// bm25 gives a lower score to a better match, and every score is below zero.
		if s.Index >= 0 && s.Index < len(docs) && docs[s.Index].Near {
			s.score *= nearBoost
		}
		all = append(all, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rank the documents: search: %w", err)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score < all[j].score
		}
		return all[i].Index < all[j].Index
	})
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	hits := make([]RankHit, len(all))
	for i, s := range all {
		hits[i] = s.RankHit
	}
	return hits, nil
}

// rankMarks returns the two marks of a match in a cut of FTS5, so rankText knows which column matches: the shortest
// runs of the bytes 1 and 2 that no document holds. It reads each text once.
func rankMarks(docs []RankDoc) (markOpen, markClose string) {
	ones, twos := 0, 0
	for _, d := range docs {
		for _, text := range []string{d.Path, d.Description, d.Body} {
			ones = max(ones, longestRun(text, 1))
			twos = max(twos, longestRun(text, 2))
		}
	}
	return strings.Repeat("\x01", ones+1), strings.Repeat("\x02", twos+1)
}

// longestRun returns the length of the longest run of the byte b in text.
func longestRun(text string, b byte) int {
	longest, run := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] != b {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}

// rankText returns the text of a hit from the cuts of its columns, whose matches the marks markOpen and markClose
// enclose: the cut of the body when the body matches, else the cut of the description when it matches, else the
// start of the body. A document with no body and no description gives its path. So a match in the path alone never
// prints the path twice.
func rankText(body, description, path, markOpen, markClose string) string {
	clean := strings.NewReplacer(markOpen, "", markClose, "").Replace
	switch {
	case strings.Contains(body, markOpen):
		return clean(body)
	case strings.Contains(description, markOpen):
		return clean(description)
	case strings.TrimSpace(body) != "":
		return clean(body)
	case strings.TrimSpace(description) != "":
		return clean(description)
	}
	return clean(path)
}

// rankColumns are the columns of a document that Rank scores, each with the table of its own index and its weight,
// in the order path, description, body.
var rankColumns = []struct {
	name, table string
	weight      float64
}{
	{"path", "rank_path", 10},
	{"description", "rank_description", 5},
	{"body", "rank_body", 1},
}

// columnScores returns the score of each document that matches query in any column: the sum of the bm25 of each
// column that matches, times the weight of the column. A column with no match adds 0.
func columnScores(db *sql.DB, query string) (map[int]float64, error) {
	scores := map[int]float64{}
	for _, c := range rankColumns {
		rows, err := db.Query(`SELECT rowid, bm25(`+c.table+`) FROM `+c.table+` WHERE `+c.table+` MATCH ?`, query)
		if err != nil {
			return nil, fmt.Errorf("rank the documents: score the %s: %w", c.name, err)
		}
		for rows.Next() {
			var i int
			var score float64
			if err := rows.Scan(&i, &score); err != nil {
				rows.Close()
				return nil, fmt.Errorf("rank the documents: score the %s: %w", c.name, err)
			}
			scores[i] += c.weight * score
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("rank the documents: score the %s: %w", c.name, err)
		}
	}
	return scores, nil
}

// rankQuery returns the FTS5 query of words, as archive.matchQuery builds it: each word as a string, with each "
// doubled, joined with spaces, so FTS5 needs every one. A blank word counts for nothing. With prefix, the last word
// gets a * after its closing quote.
func rankQuery(words []string, prefix bool) string {
	return strings.Join(rankParts(words, prefix), " ")
}

// rankAnyQuery returns the FTS5 query of words that needs any one of them: the parts of rankQuery joined with OR.
func rankAnyQuery(words []string, prefix bool) string {
	return strings.Join(rankParts(words, prefix), " OR ")
}

// rankParts returns the parts of a query of words: each word as a string, with each " doubled. A blank word counts
// for nothing. With prefix, the last part gets a * after its closing quote.
func rankParts(words []string, prefix bool) []string {
	var parts []string
	for _, w := range words {
		if strings.TrimSpace(w) == "" {
			continue
		}
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	if prefix && len(parts) > 0 {
		parts[len(parts)-1] += "*"
	}
	return parts
}
