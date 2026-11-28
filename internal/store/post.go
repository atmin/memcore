package store

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Post is one message of a discussion: a heading that memcore writes, then the text of its author.
type Post struct {
	Number int
	Author string
	Time   string // the local time of the post, as YYYY-MM-DD HH:MM
	To     []string
	Re     int // the number of the post that it answers, or 0
	Line   int // the index of the heading among the lines of the text, from 0
}

// postTime is the layout of the time of a post.
const postTime = "2006-01-02 15:04"

var postRE = regexp.MustCompile(`^## ([1-9][0-9]*) - (\S+) - ([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2})(?: - to (\S+(?:, \S+)*))?(?: - re ([1-9][0-9]*))?$`)

// Posts returns the posts of a text, in the order of the file.
// A post heading is a whole line: ## <number> - <author> - <YYYY-MM-DD HH:MM>,
// then optionally - to <name>, <name>, then optionally - re <number>.
func Posts(text string) []Post {
	var posts []Post
	for i, line := range strings.Split(text, "\n") {
		if p, ok := parsePost(line); ok {
			p.Line = i
			posts = append(posts, p)
		}
	}
	return posts
}

// parsePost reads one line as a post heading.
func parsePost(line string) (Post, bool) {
	m := postRE.FindStringSubmatch(line)
	if m == nil {
		return Post{}, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return Post{}, false
	}
	if !ValidParticipant(m[2]) {
		return Post{}, false
	}
	if _, err := time.Parse(postTime, m[3]); err != nil {
		return Post{}, false
	}
	p := Post{Number: n, Author: m[2], Time: m[3]}
	if m[4] != "" {
		for _, name := range strings.Split(m[4], ", ") {
			if !ValidParticipant(name) {
				return Post{}, false
			}
			p.To = append(p.To, name)
		}
	}
	if m[5] != "" {
		if p.Re, err = strconv.Atoi(m[5]); err != nil {
			return Post{}, false
		}
	}
	return p, true
}

// Heading returns the heading of a post. Posts of the heading returns the same post.
func (p Post) Heading() string {
	h := "## " + strconv.Itoa(p.Number) + " - " + p.Author + " - " + p.Time
	if len(p.To) > 0 {
		h += " - to " + strings.Join(p.To, ", ")
	}
	if p.Re > 0 {
		h += " - re " + strconv.Itoa(p.Re)
	}
	return h
}

// ValidParticipant reports whether a name can author or receive a post:
// lower case letters and digits, in groups joined by one hyphen, 32 characters at most.
func ValidParticipant(name string) bool {
	return len(name) <= 32 && nameRE.MatchString(name)
}
