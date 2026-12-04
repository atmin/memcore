package commands

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/store"
)

// faultKey names a fault apart from where the move puts its document. A fault of the moved document counts
// at from. A dead link counts by the path that it resolves to, from the folder of its document.
func faultKey(f guards.Finding, from, to string) string {
	doc := f.Path
	if doc == to {
		doc = from
	}
	msg := f.Message
	if target, ok := strings.CutPrefix(msg, "dead link to "); ok {
		if t, err := strconv.Unquote(target); err == nil {
			if i := strings.IndexAny(t, "#?"); i >= 0 {
				t = t[:i]
			}
			if !strings.HasPrefix(t, "/") {
				t = path.Join(path.Dir(f.Path), t)
			}
			msg = "dead link to " + path.Clean(strings.TrimPrefix(t, "/"))
		}
	}
	return fmt.Sprintf("%s:%d: %s", doc, f.Line, msg)
}

// moveTarget returns the new path of a document from the second argument of move. An argument without a /
// is a new name in the same folder. A path that ends in / names a folder, and keeps the name. A path that ends
// in .md names the new path. The folder is the kind folder of from at any level, or a topic folder in it.
func moveTarget(repo, from, arg string) (string, error) {
	if !strings.Contains(arg, "/") {
		return path.Join(path.Dir(from), strings.TrimSuffix(arg, ".md")+".md"), nil
	}
	var to string
	switch {
	case strings.HasSuffix(arg, "/"):
		to = path.Join(path.Clean(arg), path.Base(from))
	case strings.HasSuffix(arg, ".md"):
		to = path.Clean(arg)
	default:
		return "", inputErrf("%s ends in neither / nor .md: a folder ends in /, and a new path in .md", arg)
	}
	if path.IsAbs(to) || to == ".." || strings.HasPrefix(to, "../") {
		return "", inputErrf("%s is not a path in the store", arg)
	}
	toLevel, ok := docLevel(to)
	if !ok {
		return "", inputErrf("%s is at no level: name a kind folder, as dev/memories/", arg)
	}
	kind := docKind(from)
	if docKind(to) != kind {
		return "", inputErrf("%s is not in the %s folder of %s: move keeps the kind of a document", arg, kind, title(toLevel))
	}
	dir := path.Dir(to)
	if top := path.Join(store.Folder(toLevel), kind); dir != top {
		if kind == "plans" {
			return "", inputErrf("%s is a folder inside plans: a plan has no topic folder", dir)
		}
		if err := needTopic(repo, toLevel, kind, strings.TrimPrefix(dir, top+"/")); err != nil {
			return "", err
		}
	}
	return to, nil
}

// renamed sets the name in the frontmatter of a document. It replaces only the name line, so every other line
// keeps its place. A document without a name keeps its frontmatter.
func renamed(content []byte, name string) ([]byte, error) {
	text := string(content)
	if !store.HasFrontmatter(text) {
		return content, nil
	}
	if _, _, err := store.ParseFrontmatter(strings.NewReader(text)); err != nil {
		return nil, fmt.Errorf("read the frontmatter: %w", err)
	}
	lines := strings.SplitAfter(text, "\n")
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r\n")
		if line == "---" {
			break
		}
		if strings.HasPrefix(line, "name:") {
			lines[i] = "name: " + name + lines[i][len(line):]
			return []byte(strings.Join(lines, "")), nil
		}
	}
	return content, nil
}
