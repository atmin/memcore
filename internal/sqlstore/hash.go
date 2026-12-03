// Package sqlstore stores documents as immutable versions in one SQLite file of each machine, memory.db, which
// holds every row. With MEMCORE_STORE=sqlite, thirteen listed commands use it: orient, show, history, remember,
// revise, forget, move, draft, verify, import, export, init and join. The hidden command sync uses it too.
// At the cutover it replaces the package store.
package sqlstore

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// Fields are the fields of a version that its id hashes. The reason, the machine, the session and the time
// describe a write, so they are not hashed.
type Fields struct {
	Doc       string   // the id of the document: 16 random bytes in hex
	Parents   []string // the ids of the parent versions; none for a first version
	Level     string   // "" for the root, else a path such as "dev/app"
	Kind      string   // memory, plan, note, skill, script, conventions, glossary or topic
	Name      string   // the path of the file below the folder of its kind
	Exec      bool     // an executable file
	Forgotten bool     // the version forgets the document
	Body      string   // the hash of the body; "" when forgotten
}

// versionPrefix starts the bytes that the id of a version hashes. It names the version of the encoding.
const versionPrefix = "memcore version 1\n"

// VersionID returns the id of a version: the SHA-256, in lower-case hex, of its fields in a fixed encoding.
// The encoding is versionPrefix, then one record for each field in the order of Fields. A record is the
// field name, a space, the byte length of the value in decimal, a line feed, the value and a line feed.
// The parents are sorted and joined by one space, and exec and forgotten are 0 or 1.
func VersionID(f Fields) string {
	parents := slices.Clone(f.Parents)
	slices.Sort(parents)
	var b strings.Builder
	b.WriteString(versionPrefix)
	for _, r := range [][2]string{
		{"doc", f.Doc},
		{"parents", strings.Join(parents, " ")},
		{"level", f.Level},
		{"kind", f.Kind},
		{"name", f.Name},
		{"exec", flag(f.Exec)},
		{"forgotten", flag(f.Forgotten)},
		{"body", f.Body},
	} {
		b.WriteString(r[0])
		b.WriteByte(' ')
		b.WriteString(strconv.Itoa(len(r[1])))
		b.WriteByte('\n')
		b.WriteString(r[1])
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// BodyHash returns the hash of a body: the SHA-256 of its bytes, in lower-case hex.
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// flag returns "1" for true and "0" for false.
func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
