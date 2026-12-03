package commands

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// purgeStore writes an invented body into a new store, and returns its version and original text.
func purgeStore(t *testing.T) (string, *sqlstore.Store, sqlstore.Version, string) {
	t.Helper()
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	body := memoryText("locker", "Read when you open the invented locker.", "The invented locker phrase is apricot lantern.")
	v := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "locker", Body: []byte(body), Reason: "Keep the invented phrase."})
	return dir, s, v, body
}

// purgeVersion runs the command with a confirmation from the person.
func purgeVersion(t *testing.T, v sqlstore.Version) string {
	t.Helper()
	out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(true, new(string))}, "purge", "doc:"+v.Doc+"@"+v.ID)
	if err != nil {
		t.Fatalf("purge: %v\n%s", err, out)
	}
	return out
}

// purgeDB opens a second connection for assertions about purge rows and pending cleanup.
func purgeDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestPurgeRemovesTheBody(t *testing.T) {
	for _, form := range []string{"path", "short path", "document", "short document"} {
		t.Run(form, func(t *testing.T) {
			_, s, v, _ := purgeStore(t)
			refs := map[string]string{
				"path":           "memories/locker.md@" + v.ID,
				"short path":     "memories/locker.md@" + v.ID[:6],
				"document":       "doc:" + v.Doc + "@" + v.ID,
				"short document": "doc:" + v.Doc[:6] + "@" + v.ID[:6],
			}
			asked := 0
			out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(prompt string) (bool, error) {
				asked++
				if !strings.Contains(prompt, "[y/N]") {
					t.Errorf("the prompt is %q, want the default refusal", prompt)
				}
				if _, err := s.Body(v.Body); err != nil {
					t.Errorf("the body is gone before confirmation: %v", err)
				}
				return true, nil
			}}, "purge", refs[form])
			if err != nil || asked != 1 {
				t.Fatalf("purge asked %d times and returned %v:\n%s", asked, err, out)
			}
			if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
				t.Errorf("the body after purge: %v, want ErrPurged", err)
			}
			if vs, err := s.History(v.Doc); err != nil || !reflect.DeepEqual(vs, []sqlstore.Version{v}) {
				t.Errorf("purge changed the version rows: %v, %v", vs, err)
			}
		})
	}
}

func TestPurgeBeforeTheBodyArrives(t *testing.T) {
	_, source, v, _ := purgeStore(t)
	body, err := source.Body(v.Body)
	if err != nil {
		t.Fatal(err)
	}
	s := openSQL(t, sqlEnv(t))
	// An incomplete fetch can bring the version before the object with its body.
	if _, _, err := s.IngestPass([]sqlstore.IngestObject{{Name: "live/version", Rows: sqlstore.RowSet{Versions: []sqlstore.Version{v}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrNotFound) {
		t.Fatalf("the body before its arrival returned %v, want ErrNotFound", err)
	}
	purgeVersion(t, v)
	late := sqlstore.IngestObject{Name: "live/body", Rows: sqlstore.RowSet{Bodies: [][]byte{body}}}
	dirty, _, err := s.IngestPass([]sqlstore.IngestObject{late})
	if err != nil || !reflect.DeepEqual(dirty, []string{late.Name}) {
		t.Fatalf("the late object returned %v, %v; want it refused", dirty, err)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("the late body returned %v, want ErrPurged", err)
	}
	if vs, err := s.History(v.Doc); err != nil || !reflect.DeepEqual(vs, []sqlstore.Version{v}) {
		t.Errorf("purge changed the version rows: %v, %v", vs, err)
	}
}

func TestPurgeListsEveryVersionOfTheBody(t *testing.T) {
	_, s, first, body := purgeStore(t)
	next := nextSQL(first, body)
	next.Name, next.Reason = "moved", "Move the invented phrase."
	moved := writeSQL(t, s, next)
	other := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "other", Body: []byte(body), Reason: "A second document.\nKeep this reason."})
	unrelated := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "unrelated", Body: []byte("An unrelated fact.\n")})
	var out bytes.Buffer
	asked := false
	err := Run(Env{Dir: t.TempDir(), Out: &out, Err: &out, Confirm: func(string) (bool, error) {
		asked = true
		for _, v := range []sqlstore.Version{first, moved, other} {
			if v.Body != first.Body {
				t.Fatal("the fixture holds different bodies")
			}
			for _, want := range []string{versionPath(v) + "@" + v.ID, "doc:" + v.Doc, strconv.Quote(v.Reason)} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("the preview omits %q:\n%s", want, out.String())
				}
			}
		}
		if strings.Contains(out.String(), unrelated.ID) || strings.Contains(out.String(), "apricot lantern") {
			t.Errorf("the preview prints an unrelated version or the body:\n%s", out.String())
		}
		return false, nil
	}}, "purge", []string{"doc:" + first.Doc + "@" + first.ID})
	if err != nil || !asked {
		t.Fatalf("purge asked %v, returned %v:\n%s", asked, err, out.String())
	}
}

func TestPurgeNeedsAConfirm(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"refusal", nil},
		{"end of input", io.EOF},
		{"redirected input without a terminal", guards.ErrNoPerson},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, s, v, _ := purgeStore(t)
			asked := 0
			_, err := runWith(t, Env{Dir: t.TempDir(), In: strings.NewReader("yes\n"), Confirm: func(string) (bool, error) {
				asked++
				return false, tt.err
			}}, "purge", "memories/locker.md@"+v.ID)
			if !errors.Is(err, tt.err) || asked != 1 {
				t.Errorf("purge asked %d times and returned %v, want %v", asked, err, tt.err)
			}
			if _, err := s.Body(v.Body); err != nil {
				t.Errorf("purge without confirmation removed the body: %v", err)
			}
		})
	}
}

func TestPurgeWithoutATerminalIgnoresStandardInput(t *testing.T) {
	const child = "MEMCORE_TEST_PURGE_NO_TTY"
	if os.Getenv(child) != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestPurgeWithoutATerminalIgnoresStandardInput$")
		cmd.Env = append(os.Environ(), child+"=1", procsVar+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("purge without a controlling terminal: %v\n%s", err, out)
		}
		return
	}
	dir, s, v, _ := purgeStore(t)
	writeT(t, dir, bucketFile, "{}\n")
	starts := syncStarts(t, nil)
	_, err := runWith(t, Env{Dir: t.TempDir(), In: strings.NewReader("yes\n")}, "purge", "memories/locker.md@"+v.ID)
	if !errors.Is(err, guards.ErrNoPerson) {
		t.Errorf("purge without a terminal returned %v, want ErrNoPerson", err)
	}
	if _, err := s.Body(v.Body); err != nil {
		t.Errorf("redirected input allowed the purge: %v", err)
	}
	if len(*starts) != 0 {
		t.Errorf("purge without a terminal started %v", *starts)
	}
}

func TestADeclinedPurgeStartsNoSync(t *testing.T) {
	dir, s, v, _ := purgeStore(t)
	// autoSync checks only whether this file exists. A declined purge must not read it.
	writeT(t, dir, bucketFile, "{}\n")
	starts := syncStarts(t, nil)
	if out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(false, new(string))}, "purge", "memories/locker.md@"+v.ID); err != nil {
		t.Fatalf("decline: %v\n%s", err, out)
	}
	if len(*starts) != 0 {
		t.Errorf("a declined purge started %v", *starts)
	}
	for _, name := range []string{syncStarted, "sync.schedule", "sync.lock", "sync.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a declined purge created %s, or its check failed: %v", name, err)
		}
	}
	if _, err := s.Body(v.Body); err != nil {
		t.Errorf("a declined purge removed the body: %v", err)
	}
}

func TestPurgeRefusesAnAgent(t *testing.T) {
	for _, bucket := range []bool{false, true} {
		t.Run(strconv.FormatBool(bucket), func(t *testing.T) {
			dir := sqlEnv(t)
			if bucket {
				writeT(t, dir, bucketFile, "{}\n")
			}
			t.Setenv("CLAUDECODE", "1")
			starts := syncStarts(t, nil)
			var out bytes.Buffer
			err := Run(Env{Dir: t.TempDir(), Out: &out, Err: &out, Confirm: func(string) (bool, error) {
				t.Error("an agent was asked to confirm")
				return true, nil
			}}, "purge", []string{"memories/locker.md@123456"})
			if !errors.Is(err, guards.ErrNoPerson) {
				t.Errorf("an agent's purge returned %v, want ErrNoPerson", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "memory.db")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("an agent opened the store, or its check failed: %v", err)
			}
			if len(*starts) != 0 {
				t.Errorf("an agent's purge started %v", *starts)
			}
		})
	}
}

func TestPurgeRefusesAForgottenVersion(t *testing.T) {
	_, s, v, _ := purgeStore(t)
	forgotten := writeSQL(t, s, forgetSQL(v))
	_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
		t.Error("a forgotten version was offered for confirmation")
		return true, nil
	}}, "purge", "memories/locker.md@"+forgotten.ID)
	if err == nil || !strings.Contains(err.Error(), "forgotten") || !strings.Contains(err.Error(), "no body") {
		t.Errorf("purge of a forgotten version returned %v", err)
	}
	if _, err := s.Body(v.Body); err != nil {
		t.Errorf("purge of a forgotten version removed an earlier body: %v", err)
	}
}

func TestPurgeRefusesAPurgedBody(t *testing.T) {
	_, _, v, _ := purgeStore(t)
	purgeVersion(t, v)
	_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
		t.Error("a purged body was offered for confirmation")
		return true, nil
	}}, "purge", "doc:"+v.Doc+"@"+v.ID)
	if !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("purge of a purged body returned %v, want ErrPurged", err)
	}
}

func TestShowOfAPurgedVersion(t *testing.T) {
	_, _, v, _ := purgeStore(t)
	purgeVersion(t, v)
	for _, ref := range []string{"memories/locker.md@" + v.ID, "doc:" + v.Doc + "@" + v.ID} {
		out, err := run(t, t.TempDir(), "", "show", ref)
		if !errors.Is(err, sqlstore.ErrPurged) || !strings.Contains(err.Error(), "body") || out != "" {
			t.Errorf("show of a purged version returned %v and printed %q", err, out)
		}
	}
}

func TestHistoryListsAPurgedVersion(t *testing.T) {
	_, s, first, _ := purgeStore(t)
	later := writeSQL(t, s, nextSQL(first, memoryText("locker", "Read when you open the invented locker.", "An ordinary fact.")))
	purgeVersion(t, first)
	out, err := run(t, t.TempDir(), "", "history", "memories/locker.md")
	if err != nil {
		t.Fatalf("history: %v\n%s", err, out)
	}
	for _, want := range []string{first.ID[:12], later.ID[:12], first.Reason, "purged body"} {
		if !strings.Contains(out, want) {
			t.Errorf("history omits %q:\n%s", want, out)
		}
	}
}

func TestReviseRefusesAPurgedBody(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(fmt.Sprintf("current head=%t", current), func(t *testing.T) {
			home := newHome(t)
			_, s, first, body := purgeStore(t)
			if !current {
				writeSQL(t, s, nextSQL(first, memoryText("locker", "Read when you open the invented locker.", "An ordinary fact.")))
			}
			purgeVersion(t, first)
			before, err := s.History(first.Doc)
			if err != nil {
				t.Fatal(err)
			}
			out, err := run(t, home, body, "revise", "memories/locker.md", "--reason", "Try the old phrase.")
			if !errors.Is(err, sqlstore.ErrPurged) {
				t.Errorf("revise with a purged body returned %v:\n%s", err, out)
			}
			if after, err := s.History(first.Doc); err != nil || !reflect.DeepEqual(before, after) {
				t.Errorf("the refused revise changed the versions: %v, %v", after, err)
			}
		})
	}
}

func TestPurgeOfAHeadAllowsWrites(t *testing.T) {
	for _, tt := range []struct {
		command string
		target  string
	}{
		{"remember", "unrelated"},
		{"revise", "unrelated"},
		{"forget", "unrelated"},
		{"revise", "purged path"},
		{"revise", "purged name"},
		{"revise", "purged document"},
		{"forget", "purged path"},
		{"forget", "purged name"},
		{"forget", "purged document"},
	} {
		t.Run(tt.command+"/"+tt.target, func(t *testing.T) {
			home := newHome(t)
			_, s, purged, _ := purgeStore(t)
			other := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "garden", Body: []byte(memoryText(
				"garden", "Read when you water the garden.", "Water the seedlings."))})
			if err := s.AddSessions(purged.Doc, []string{"claude:locker-session"}); err != nil {
				t.Fatal(err)
			}
			purgeVersion(t, purged)

			target := other
			if strings.HasPrefix(tt.target, "purged") {
				target = purged
			}
			arg := "memories/" + target.Name + ".md"
			switch tt.target {
			case "purged name":
				arg = target.Name
			case "purged document":
				arg = "doc:" + target.Doc
			}
			name := target.Name
			args := []string{tt.command, arg, "--reason", "Keep an ordinary fact."}
			if tt.command == "remember" {
				name = "weather"
				args = []string{"remember", "--new"}
			}
			body := memoryText(name, "Read when you need the ordinary fact.", "The sky is clear.")
			out, err := run(t, home, body, args...)
			if err != nil {
				t.Fatalf("%s after purging a head: %v\n%s", tt.command, err, out)
			}
			heads, err := s.Heads()
			if err != nil {
				t.Fatal(err)
			}
			var changed []sqlstore.Version
			for _, h := range heads {
				if h.Kind == "memory" && h.Name == name {
					changed = append(changed, h)
				}
			}
			if len(changed) != 1 {
				t.Fatalf("the changed document has %d heads, want one", len(changed))
			}
			h := changed[0]
			if tt.command != "remember" && (h.Doc != target.Doc || !reflect.DeepEqual(h.Parents, []string{target.ID})) {
				t.Errorf("the new head does not follow the original document: %+v", h)
			}
			if tt.command == "forget" {
				if !h.Forgotten {
					t.Error("forget left a live head")
				}
			} else if h.Body != sqlstore.StoredHash("memory", []byte(body)) {
				t.Error("the new head does not hold the replacement body")
			}
			if _, err := s.Body(purged.Body); !errors.Is(err, sqlstore.ErrPurged) {
				t.Errorf("the original body after the write: %v, want ErrPurged", err)
			}
			if history, err := s.History(purged.Doc); err != nil || !slices.ContainsFunc(history, func(v sqlstore.Version) bool {
				return reflect.DeepEqual(v, purged)
			}) {
				t.Errorf("the write changed the purged version: %v, %v", history, err)
			}
			if got := sessionsOf(t, s, purged.Doc); !reflect.DeepEqual(got, []string{"claude:locker-session"}) {
				t.Errorf("the write changed the sessions: %v", got)
			}
		})
	}
}

func TestPurgeOfAHeadRefusesAMove(t *testing.T) {
	home := newHome(t)
	s := openSQL(t, sqlEnv(t))
	v := noteSQL(t, s, "locker", "The invented locker phrase is apricot lantern.\n")
	purgeVersion(t, v)

	out, err := run(t, home, "", "move", "notes/locker.md", "notes/cabinet.md", "--reason", "Rename the note.")
	if !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("move of a purged head returned %v:\n%s", err, out)
	}
	if history, err := s.History(v.Doc); err != nil || !reflect.DeepEqual(history, []sqlstore.Version{v}) {
		t.Errorf("the refused move changed the versions: %v, %v", history, err)
	}
}

func TestPurgeNamesWhatItDoesNotReach(t *testing.T) {
	_, _, v, _ := purgeStore(t)
	out := purgeVersion(t, v)
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "transcripts") && strings.Contains(line, "backups") && strings.Contains(line, "old git repo") {
			return
		}
	}
	t.Errorf("purge omits its limits:\n%s", out)
}

func TestADeclinedPurgeWritesNoPurgeRow(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(strconv.FormatBool(pending), func(t *testing.T) {
			dir, s, v, _ := purgeStore(t)
			db := purgeDB(t, dir)
			if pending {
				if _, err := db.Exec("INSERT INTO meta (key, value) VALUES ('scrub pending', 'unfinished cleanup')"); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(false, new(string))}, "purge", "memories/locker.md@"+v.ID); err != nil {
				t.Fatalf("decline with cleanup pending=%v: %v\n%s", pending, err, out)
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM purged").Scan(&count); err != nil || count != 0 {
				t.Errorf("a declined purge left %d purge rows: %v", count, err)
			}
			if err := db.QueryRow("SELECT count(*) FROM meta WHERE key = 'scrub pending'").Scan(&count); err != nil || count != 0 {
				t.Errorf("the earlier cleanup stays pending: %d, %v", count, err)
			}
			if _, err := s.Body(v.Body); err != nil {
				t.Errorf("a declined purge removed the body: %v", err)
			}
		})
	}
}

func TestPurgeRequiresAVersion(t *testing.T) {
	_, s, v, _ := purgeStore(t)
	writeSQL(t, s, sqlstore.Change{Kind: "script", Name: "literal@123456", Body: []byte("An invented helper.\n")})
	for _, args := range [][]string{nil, {"memories/locker.md"}, {"doc:" + v.Doc}, {"bin/literal@123456"}, {"memories/locker.md@123"}, {"memories/locker.md@" + strings.Repeat("f", 64)}, {"memories/locker.md@" + v.ID, "extra"}} {
		_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
			t.Errorf("purge %v asked for confirmation", args)
			return true, nil
		}}, append([]string{"purge"}, args...)...)
		if err == nil {
			t.Errorf("purge %v returned no error", args)
		}
	}
	if _, err := s.Body(v.Body); err != nil {
		t.Errorf("an invalid reference removed the body: %v", err)
	}
}

func TestPurgeIsListedForThePerson(t *testing.T) {
	sqlEnv(t)
	for _, c := range storeCommands() {
		if c.Name == "purge" {
			if !c.Yours {
				t.Error("purge is not marked as a command of the person")
			}
			out, err := run(t, t.TempDir(), "", "help", "purge")
			if err != nil || !strings.Contains(out, "Only the person") || !strings.Contains(out, "<path>@<version> | doc:<id>@<version>") {
				t.Errorf("help purge: %v\n%s", err, out)
			}
			return
		}
	}
	t.Fatal("the store commands omit purge")
}

// purgeBucket connects the invented document to a folder bucket without fetching or delivering it.
func purgeBucket(t *testing.T) (string, *sqlstore.Store, sqlstore.Version, string, *bucket.Folder, sealed.DataKey) {
	t.Helper()
	dir, s, v, _ := purgeStore(t)
	k := syncKey(1, 0x21)
	folder, b := syncFolder(t, k)
	connectT(t, dir, folder)
	return dir, s, v, folder, b, k
}

// deliverPurgeBody delivers the local rows without fetching, and returns their one object key.
func deliverPurgeBody(t *testing.T, s *sqlstore.Store, b bucket.Bucket) string {
	t.Helper()
	if r, err := mailbox.Deliver(t.Context(), s, b, syncRoot); err != nil || r.Put != 1 {
		t.Fatalf("deliver the fixture: %+v, %v", r, err)
	}
	keys := listKeys(t, b, "live/")
	if len(keys) != 1 {
		t.Fatalf("the fixture holds %d live objects, want one", len(keys))
	}
	return keys[0]
}

// purgeDelivered checks only newly delivered live objects in a separate folder, without changing the source.
func purgeDelivered(t *testing.T, b bucket.Bucket, before []string, hash string) {
	t.Helper()
	_, copy := syncFolder(t)
	for _, key := range append(listKeys(t, b, "keys/"), listKeys(t, b, "live/")...) {
		if slices.Contains(before, key) {
			continue
		}
		data, err := b.Get(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		if err := copy.Put(t.Context(), key, data); err != nil {
			t.Fatal(err)
		}
	}
	s := openSQL(t, t.TempDir())
	if r, err := mailbox.Fetch(t.Context(), s, copy, syncRoot); err != nil || !r.Ended || len(r.Refused) != 0 || r.Deleted != 0 {
		t.Fatalf("read the delivery: %+v, %v", r, err)
	}
	if _, err := s.Body(hash); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("the delivery holds no purge row: %v", err)
	}
}

func TestPurgeRewritesTheObjectsOfTheBody(t *testing.T) {
	_, s, v, folder, b, k := purgeBucket(t)
	live := deliverPurgeBody(t, s, b)
	data, err := b.Get(t.Context(), live)
	if err != nil {
		t.Fatal(err)
	}
	archive := "archive/" + strings.TrimPrefix(live, "live/")
	if err := b.Put(t.Context(), archive, data); err != nil {
		t.Fatal(err)
	}
	// An unrelated object must keep its bytes and key.
	keepBody := []byte("An ordinary invented fact.\n")
	keep := putRows(t, b, k, sqlstore.RowSet{Bodies: [][]byte{keepBody}})
	keepBytes, err := b.Get(t.Context(), keep)
	if err != nil {
		t.Fatal(err)
	}
	if bodies := bucketBodies(t, folder, []sealed.DataKey{k}); !bodies[v.Body] {
		t.Fatal("the bucket fixture has no body to purge")
	}
	if ingested, err := s.Ingested([]string{live, archive}); err != nil || len(ingested) != 0 {
		t.Fatalf("the fixture already fetched its own objects: %v, %v", ingested, err)
	}
	purgeVersion(t, v)
	for _, key := range []string{live, archive} {
		if _, err := b.Get(t.Context(), key); !errors.Is(err, bucket.ErrNotFound) {
			t.Errorf("the old object %s remains: %v", key, err)
		}
	}
	if bodies := bucketBodies(t, folder, []sealed.DataKey{k}); bodies[v.Body] || !bodies[sqlstore.BodyHash(keepBody)] {
		t.Errorf("the rewritten bucket has the wrong bodies: %v", bodies)
	}
	if got, err := b.Get(t.Context(), keep); err != nil || !bytes.Equal(got, keepBytes) {
		t.Errorf("purge changed the unrelated object: %v", err)
	}
	// The rewrites preserve the version rows, even though the body is gone.
	probe := openSQL(t, t.TempDir())
	if _, err := mailbox.Fetch(t.Context(), probe, b, syncRoot); err != nil {
		t.Fatal(err)
	}
	if vs, err := probe.History(v.Doc); err != nil || !reflect.DeepEqual(vs, []sqlstore.Version{v}) {
		t.Errorf("the rewrites lost the version: %v, %v", vs, err)
	}
}

func TestPurgeDeliversThePurgeRow(t *testing.T) {
	_, _, v, _, b, _ := purgeBucket(t)
	starts := syncStarts(t, nil)
	purgeVersion(t, v)
	purgeDelivered(t, b, nil, v.Body)
	if len(*starts) != 0 {
		t.Errorf("purge also started a background sync: %v", *starts)
	}
}

func TestPurgeUnderTheLockOfTheSync(t *testing.T) {
	dir, s, v, _, b, _ := purgeBucket(t)
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil || !ok {
		t.Fatalf("take the test lock: %v, %v", ok, err)
	}
	withBucket(t, noRequests{t: t})
	out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(true, new(string))}, "purge", "doc:"+v.Doc+"@"+v.ID)
	unlock()
	if !errors.Is(err, errLocked) {
		t.Errorf("purge under another sync returned %v:\n%s", err, out)
	}
	if _, err := s.Body(v.Body); err != nil {
		t.Fatalf("purge wrote while another sync held the lock: %v", err)
	}
	// Every request of the first fetch, the rewrite and the delivery must hold the same lock.
	deliverPurgeBody(t, s, b)
	checkLock := func(string) error {
		unlock, ok, err := lockStoreFile(dir, syncLock)
		if err != nil {
			return err
		}
		if ok {
			unlock()
			t.Error("a purge request runs without the sync lock")
		}
		return nil
	}
	withBucket(t, &purgeHookBucket{hookedBucket: &hookedBucket{Bucket: b, list: checkLock, get: checkLock, put: checkLock}, delete: checkLock})
	purgeVersion(t, v)
	unlock, ok, err = lockStoreFile(dir, syncLock)
	if err != nil || !ok {
		t.Fatalf("purge left the sync lock held: %v, %v", ok, err)
	}
	unlock()
}

// purgeHookBucket adds a delete hook to the hooks of the sync tests.
type purgeHookBucket struct {
	*hookedBucket
	delete func(string) error
}

func (b *purgeHookBucket) Delete(ctx context.Context, key string) error {
	if b.delete != nil {
		if err := b.delete(key); err != nil {
			return err
		}
	}
	return b.Bucket.Delete(ctx, key)
}

func TestPurgeSurvivesAFailedRequest(t *testing.T) {
	for _, step := range []string{"first fetch", "second fetch", "rewrite", "delete", "delivery"} {
		t.Run(step, func(t *testing.T) {
			dir, s, v, folder, b, k := purgeBucket(t)
			oldKey := deliverPurgeBody(t, s, b)
			failed := false
			failure := errors.New("the invented request failed with apricot lantern")
			isPurged := func() bool {
				_, err := s.Body(v.Body)
				return errors.Is(err, sqlstore.ErrPurged)
			}
			h := &purgeHookBucket{hookedBucket: &hookedBucket{Bucket: b}}
			h.list = func(prefix string) error {
				if prefix == "live/" && (step == "first fetch" && !isPurged() || step == "second fetch" && isPurged()) {
					failed = true
					return failure
				}
				return nil
			}
			h.put = func(key string) error {
				if step == "rewrite" && strings.HasPrefix(key, "archive/") || step == "delivery" && strings.HasPrefix(key, "live/") {
					if !isPurged() {
						t.Error("the failure precedes the purge row")
					}
					failed = true
					return failure
				}
				return nil
			}
			h.delete = func(string) error {
				if step == "delete" {
					failed = true
					return failure
				}
				return nil
			}
			withBucket(t, h)
			out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(true, new(string))}, "purge", "doc:"+v.Doc+"@"+v.ID)
			if !failed || err == nil {
				t.Fatalf("purge failed a request=%v, error=%v:\n%s", failed, err, out)
			}
			if !isPurged() {
				t.Error("a failed request undid the local purge")
			}
			text := out + err.Error()
			if !strings.Contains(text, "bucket") || !strings.Contains(text, "body") || !strings.Contains(text, "next sync") || strings.Contains(text, "apricot lantern") {
				t.Errorf("purge omits its pending bucket work or quotes the request error:\n%s", text)
			}
			if step != "delivery" {
				purgeDelivered(t, b, []string{oldKey}, v.Body)
			}
			withBucket(t, b)
			syncT(t, dir)
			if bodies := bucketBodies(t, folder, []sealed.DataKey{k}); bodies[v.Body] {
				t.Error("the next sync left the body in the bucket")
			}
			purgeDelivered(t, b, []string{oldKey}, v.Body)
		})
	}
}

func TestPurgeAfterAFetchThatDidNotEnd(t *testing.T) {
	_, s, v, _, b, k := purgeBucket(t)
	oldKey := deliverPurgeBody(t, s, b)
	lists := 0
	withBucket(t, &hookedBucket{Bucket: b, list: func(prefix string) error {
		if prefix == "live/" {
			lists++
			putRows(t, b, k, sqlstore.RowSet{Bodies: [][]byte{[]byte(fmt.Sprintf("An invented fact %d.\n", lists))}})
		}
		return nil
	}})
	out := purgeVersion(t, v)
	if lists < 8 || !strings.Contains(out, "next sync") {
		t.Errorf("purge after %d lists omits the unfinished fetch:\n%s", lists, out)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("an unfinished fetch prevented the purge: %v", err)
	}
	purgeDelivered(t, b, []string{oldKey}, v.Body)
}

func TestPurgeWithARefusedObject(t *testing.T) {
	_, s, v, _, b, k := purgeBucket(t)
	oldKey := deliverPurgeBody(t, s, b)
	bad := putMalformed(t, b, k, "invented-refused-value")
	out := purgeVersion(t, v)
	if !strings.Contains(out, "next sync") || strings.Contains(out, "invented-refused-value") {
		t.Errorf("purge omits the refused object or quotes its field:\n%s", out)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("a refused object prevented the purge: %v", err)
	}
	if _, err := b.Get(t.Context(), bad); err != nil {
		t.Errorf("purge removed the refused object: %v", err)
	}
	purgeDelivered(t, b, []string{oldKey, bad}, v.Body)
}

func TestPurgeWithoutABucketSendsNoRequest(t *testing.T) {
	dir, s, v, _ := purgeStore(t)
	withBucket(t, noRequests{t: t})
	starts := syncStarts(t, nil)
	purgeVersion(t, v)
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("a store without a bucket kept the body: %v", err)
	}
	if len(*starts) != 0 {
		t.Errorf("a store without a bucket started %v", *starts)
	}
	if _, err := os.Stat(filepath.Join(dir, syncLock)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a local purge took a sync lock: %v", err)
	}
}

// purgeSyncMarker repeats every 512 bytes, so a page border cannot hide all its copies.
const purgeSyncMarker = "apricot-lantern!"

func purgeSyncBody() string {
	return memoryText("locker", "Read when you open the invented locker.",
		strings.Repeat(purgeSyncMarker+strings.Repeat(".", 512-len(purgeSyncMarker)), 128))
}

// purgeFilesWith searches every file of an open store, including the WAL and free database pages.
func purgeFilesWith(t *testing.T, dir string, marker []byte) []string {
	t.Helper()
	var found []string
	for path, data := range treeFiles(t, dir) {
		if strings.Contains(data, string(marker)) {
			found = append(found, path)
		}
	}
	slices.Sort(found)
	return found
}

// syncedPurgeStore delivers a marked body to a folder bucket and proves that both copies exist.
func syncedPurgeStore(t *testing.T) (string, *sqlstore.Store, sqlstore.Version, string, *bucket.Folder, sealed.DataKey) {
	t.Helper()
	dir := sqlEnv(t)
	s := openSQL(t, dir)
	body := purgeSyncBody()
	if findings := guards.Secrets(body); len(findings) != 0 {
		t.Fatalf("the invented body matches the secret guard: %v", findings)
	}
	v := writeSQL(t, s, sqlstore.Change{Kind: "memory", Name: "locker", Body: []byte(body), Reason: "Keep the invented phrase."})
	k := syncKey(1, 0x21)
	folder, b := syncFolder(t, k)
	connectT(t, dir, folder)
	syncT(t, dir)
	if len(purgeFilesWith(t, dir, []byte(purgeSyncMarker))) == 0 {
		t.Fatal("the control found no body bytes in the first store")
	}
	if !bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Fatal("the control found no body in the bucket")
	}
	return dir, s, v, folder, b, k
}

// wantPurgedMachine checks the body, the unchanged version rows, and every file while the store stays open.
func wantPurgedMachine(t *testing.T, dir string, s *sqlstore.Store, versions ...sqlstore.Version) {
	t.Helper()
	for _, v := range versions {
		if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
			t.Errorf("the body of %s after the purge: %v, want ErrPurged", v.ID, err)
		}
		if got, err := s.History(v.Doc); err != nil || !reflect.DeepEqual(got, []sqlstore.Version{v}) {
			t.Errorf("the purge changed the history of %s: %v, %v", v.Doc, got, err)
		}
	}
	if found := purgeFilesWith(t, dir, []byte(purgeSyncMarker)); len(found) != 0 {
		t.Errorf("the body bytes remain in %v", found)
	}
}

func TestAPurgeReachesTheOtherMachine(t *testing.T) {
	first, a, v, folder, _, k := syncedPurgeStore(t)
	wantBody, err := a.Body(v.Body)
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(t.TempDir(), "second")
	joinT(t, second, syncRoot.Text(), folder)
	b := openSQL(t, second)
	if body, err := b.Body(v.Body); err != nil || !bytes.Equal(body, wantBody) {
		t.Fatalf("the second machine did not receive the body: %v", err)
	}
	if len(purgeFilesWith(t, second, []byte(purgeSyncMarker))) == 0 {
		t.Fatal("the control found no body bytes in the second store")
	}

	t.Setenv("MEMCORE_HOME", first)
	purgeVersion(t, v)
	wantPurgedMachine(t, first, a, v)
	if body, err := b.Body(v.Body); err != nil || !bytes.Equal(body, wantBody) {
		t.Fatalf("the second machine lost the body before its sync: %v", err)
	}
	// Exactly one sync must remove the body that this machine already fetched.
	syncT(t, second)
	wantPurgedMachine(t, first, a, v)
	wantPurgedMachine(t, second, b, v)
	if bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Error("the bucket still holds the body after the second machine's sync")
	}
}

func TestALateDeliveryLosesThePurgedBody(t *testing.T) {
	first, a, v, folder, b, k := syncedPurgeStore(t)
	second := filepath.Join(t.TempDir(), "second")
	other := openSQL(t, second)
	late := writeSQL(t, other, sqlstore.Change{Kind: "memory", Name: "late-locker", Body: []byte(purgeSyncBody()), Reason: "Keep an offline copy."})
	if late.Body != v.Body {
		t.Fatal("the machines hold different bodies")
	}
	connectT(t, second, folder)
	// A failed put leaves a sealed outgoing object on the machine that has not fetched the purge.
	failure := errors.New("the invented put failed")
	stalled := &hookedBucket{Bucket: b, put: func(string) error { return failure }}
	if _, err := mailbox.Deliver(t.Context(), other, stalled, syncRoot); !errors.Is(err, failure) {
		t.Fatalf("queue the late delivery: %v", err)
	}
	queued, ok, err := other.NextOutgoing()
	if err != nil || !ok || len(queued.Bytes) < 64 {
		t.Fatalf("the failed put left no sealed object: %v, %v", ok, err)
	}
	sealedMarker := queued.Bytes[len(queued.Bytes)/2 : len(queued.Bytes)/2+32]
	for _, marker := range [][]byte{[]byte(purgeSyncMarker), sealedMarker} {
		if len(purgeFilesWith(t, second, marker)) == 0 {
			t.Fatal("the control found no plain or sealed bytes in the offline store")
		}
	}

	t.Setenv("MEMCORE_HOME", first)
	purgeVersion(t, v)
	if bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Fatal("the first purge left the body in the bucket")
	}
	// Deliver without fetching, as a delivery that started before the other machine's purge can do.
	if r, err := mailbox.Deliver(t.Context(), other, b, syncRoot); err != nil || r.Put != 1 {
		t.Fatalf("deliver the late object: %+v, %v", r, err)
	}
	key := "live/" + queued.Name
	if got, err := b.Get(t.Context(), key); err != nil || !bytes.Equal(got, queued.Bytes) {
		t.Fatalf("the late delivery did not put the queued bytes: %v", err)
	}
	if !bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Fatal("the control found no late body in the bucket")
	}

	syncT(t, second)
	wantPurgedMachine(t, first, a, v)
	wantPurgedMachine(t, second, other, v, late)
	if found := purgeFilesWith(t, second, sealedMarker); len(found) != 0 {
		t.Errorf("the sealed outgoing bytes remain in %v", found)
	}
	if _, err := b.Get(t.Context(), key); !errors.Is(err, bucket.ErrNotFound) {
		t.Errorf("the late object remains in the bucket: %v", err)
	}
	if bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Error("the late body remains in the bucket after one sync")
	}
	// A fresh store proves that the bucket kept both versions and the purge after replacing the late object.
	joined := filepath.Join(t.TempDir(), "joined")
	probe := openSQL(t, joined)
	joinT(t, joined, syncRoot.Text(), folder)
	wantPurgedMachine(t, joined, probe, v, late)
}

func TestAMachineThatJoinsAfterAPurgeGetsNoBody(t *testing.T) {
	first, a, v, folder, _, k := syncedPurgeStore(t)
	purgeVersion(t, v)
	second := filepath.Join(t.TempDir(), "second")
	b := openSQL(t, second)
	joinT(t, second, syncRoot.Text(), folder)
	wantPurgedMachine(t, first, a, v)
	wantPurgedMachine(t, second, b, v)
	if bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Error("the bucket holds the body after the new machine joins")
	}
}
