package commands

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
)

// purgeStore writes an invented body into a new store, and returns its version and original text.
func purgeStore(t *testing.T) (string, *sqlstore.Store, sqlstore.Version, string) {
	t.Helper()
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	body := memoryText("locker", "Read when you open the invented locker.", "The invented locker phrase is apricot lantern.")
	v := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "locker", Body: []byte(body), Reason: "Keep the invented phrase."})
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
	s := openStoreT(t, storeEnv(t))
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
	next := nextChange(first, body)
	next.Name, next.Reason = "moved", "Move the invented phrase."
	moved := writeVersionT(t, s, next)
	other := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "other", Body: []byte(body), Reason: "A second document.\nKeep this reason."})
	unrelated := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "unrelated", Body: []byte("An unrelated fact.\n")})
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
			dir := storeEnv(t)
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
	forgotten := writeVersionT(t, s, forgetChange(v))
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
	later := writeVersionT(t, s, nextChange(first, memoryText("locker", "Read when you open the invented locker.", "An ordinary fact.")))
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
				writeVersionT(t, s, nextChange(first, memoryText("locker", "Read when you open the invented locker.", "An ordinary fact.")))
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
			other := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "garden", Body: []byte(memoryText(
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
	s := openStoreT(t, storeEnv(t))
	v := noteT(t, s, "locker", "The invented locker phrase is apricot lantern.\n")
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
	writeVersionT(t, s, sqlstore.Change{Kind: "script", Name: "literal@123456", Body: []byte("An invented helper.\n")})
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
	storeEnv(t)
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
	s := openStoreT(t, t.TempDir())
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
	probe := openStoreT(t, t.TempDir())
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
	dir := storeEnv(t)
	s := openStoreT(t, dir)
	body := purgeSyncBody()
	if findings := guards.Secrets(body); len(findings) != 0 {
		t.Fatalf("the invented body matches the secret guard: %v", findings)
	}
	v := writeVersionT(t, s, sqlstore.Change{Kind: "memory", Name: "locker", Body: []byte(body), Reason: "Keep the invented phrase."})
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
	b := openStoreT(t, second)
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
	other := openStoreT(t, second)
	late := writeVersionT(t, other, sqlstore.Change{Kind: "memory", Name: "late-locker", Body: []byte(purgeSyncBody()), Reason: "Keep an offline copy."})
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
	probe := openStoreT(t, joined)
	joinT(t, joined, syncRoot.Text(), folder)
	wantPurgedMachine(t, joined, probe, v, late)
}

func TestAMachineThatJoinsAfterAPurgeGetsNoBody(t *testing.T) {
	first, a, v, folder, _, k := syncedPurgeStore(t)
	purgeVersion(t, v)
	second := filepath.Join(t.TempDir(), "second")
	b := openStoreT(t, second)
	joinT(t, second, syncRoot.Text(), folder)
	wantPurgedMachine(t, first, a, v)
	wantPurgedMachine(t, second, b, v)
	if bucketBodies(t, folder, []sealed.DataKey{k})[v.Body] {
		t.Error("the bucket holds the body after the new machine joins")
	}
}

// The markers of the tests of a purge of a session: a text of a whole line, and a word inside another line.
const (
	purgedText = "Plant the marmalade quokka seeds by the north wall."
	purgedWord = "xylophonebadger"
)

// sessionKey returns the key of the session id of Claude Code in the project /work/shop.
func sessionKey(id string) string {
	return "claude/" + digest(shopFolder) + "/" + id + ".jsonl"
}

// writeSession writes the session id of Claude Code in the project /work/shop, with a line of the person for each
// text, into the folder of Claude Code under home.
func writeSession(t *testing.T, home, id string, texts ...string) {
	t.Helper()
	var b strings.Builder
	for _, text := range texts {
		b.WriteString(said(id, "/work/shop", text))
	}
	writeT(t, filepath.Join(home, ".claude", "projects"), shopFolder+"/"+id+".jsonl", b.String())
}

// purgeSessionRun runs purge session:<id> with the answer yes, and returns what it printed and its error.
func purgeSessionRun(t *testing.T, id string) (string, error) {
	t.Helper()
	return runWith(t, Env{Dir: t.TempDir(), Confirm: answer(true, new(string))}, "purge", "session:"+id)
}

// purgeSessionT runs purge session:<id> with the answer yes, fails the test on an error, and returns what it
// printed.
func purgeSessionT(t *testing.T, id string) string {
	t.Helper()
	out, err := purgeSessionRun(t, id)
	if err != nil {
		t.Fatalf("purge session:%s: %v\n%s", id, err, out)
	}
	return out
}

// sessionKeys returns the keys of the transcripts of the session s1 in the archive of the store dir, sorted.
func sessionKeys(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for key := range archived(t, a, "s1") {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

// purgedSessionStore sets up a store without a bucket whose archive holds the session s1 with the markers, a
// variant of it with a short hash, and the session s2. It returns the home and the folder of the store.
func purgedSessionStore(t *testing.T) (string, string) {
	t.Helper()
	home := newHome(t)
	dir := storeEnv(t)
	writeSession(t, home, "s1", purgedText, "The "+purgedWord+" sleeps.")
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	importInto(t, dir, transcriptTree(t, map[string][]string{shopVariant: {purgedText, "Another " + purgedWord + "."}}))
	if got := sessionKeys(t, dir); !reflect.DeepEqual(got, []string{shopVariant, shopKey}) && !reflect.DeepEqual(got, []string{shopKey, shopVariant}) {
		t.Fatalf("the archive holds %v of s1, want the session and its variant", got)
	}
	return home, dir
}

// wantSessionGone checks the proof of a removal of the session s1 on the store dir: no search finds a marker, show
// session:s1 finds nothing, and no file of the folder of the store holds a marker.
func wantSessionGone(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", dir)
	for _, marker := range []string{purgedWord, "quokka"} {
		if out := searchT(t, marker); !strings.Contains(out, "No line of a transcript holds every word.") {
			t.Errorf("search %s on %s prints\n%s", marker, dir, out)
		}
	}
	if out, err := run(t, t.TempDir(), "", "show", "session:s1"); err == nil {
		t.Errorf("show session:s1 on %s prints\n%s", dir, out)
	}
	for _, marker := range []string{purgedText, purgedWord} {
		if found := purgeFilesWith(t, dir, []byte(marker)); len(found) != 0 {
			t.Errorf("the files %v of %s hold %q", found, dir, marker)
		}
	}
}

// wantSessionHeld checks that the files of the store dir hold the markers, as the control of a removal.
func wantSessionHeld(t *testing.T, dir string) {
	t.Helper()
	for _, marker := range []string{purgedText, purgedWord} {
		if len(purgeFilesWith(t, dir, []byte(marker))) == 0 {
			t.Fatalf("the control found no %q in the files of %s", marker, dir)
		}
	}
}

func TestPurgeSessionRemovesTheFamily(t *testing.T) {
	_, dir := purgedSessionStore(t)
	wantSessionHeld(t, dir)
	out := purgeSessionT(t, "s1")
	if !strings.Contains(out, "Removed the session here: 2 transcripts.") {
		t.Errorf("purge prints\n%s", out)
	}
	wantSessionGone(t, dir)
	if got := archived(t, storeArchive(t, dir), "s2"); len(got) != 1 {
		t.Errorf("the archive holds %v of s2, want the other session", got)
	}
}

func TestPurgeSessionListsTheFamily(t *testing.T) {
	_, dir := purgedSessionStore(t)
	var out bytes.Buffer
	asked := false
	err := Run(Env{Dir: t.TempDir(), Out: &out, Err: &out, Confirm: func(prompt string) (bool, error) {
		asked = true
		if !strings.Contains(prompt, "[y/N]") {
			t.Errorf("the prompt is %q, want the default refusal", prompt)
		}
		for _, want := range []string{"session:" + shopKey + ", 2 lines, in /work/shop", "session:" + shopVariant + ", 2 lines, in /work/shop"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("the list omits %q:\n%s", want, out.String())
			}
		}
		if strings.Contains(out.String(), sessionKey("s2")) || strings.Contains(out.String(), purgedWord) {
			t.Errorf("the list prints another session or a line:\n%s", out.String())
		}
		return false, nil
	}}, "purge", []string{"session:s1"})
	if err != nil || !asked {
		t.Fatalf("purge asked %v and returned %v:\n%s", asked, err, out.String())
	}
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Errorf("the archive holds %v after a refusal, want both transcripts", got)
	}
}

func TestPurgeSessionNeedsAConfirm(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"refusal", nil},
		{"end of input", io.EOF},
		{"redirected input without a terminal", guards.ErrNoPerson},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, dir := purgedSessionStore(t)
			asked := 0
			out, err := runWith(t, Env{Dir: t.TempDir(), In: strings.NewReader("yes\n"), Confirm: func(string) (bool, error) {
				asked++
				return false, tt.err
			}}, "purge", "session:s1")
			if !errors.Is(err, tt.err) || asked != 1 {
				t.Errorf("purge asked %d times and returned %v, want %v", asked, err, tt.err)
			}
			if tt.err == nil && !strings.Contains(out, "Nothing removed.") {
				t.Errorf("a refused purge prints\n%s", out)
			}
			if got := sessionKeys(t, dir); len(got) != 2 {
				t.Errorf("the archive holds %v, want both transcripts", got)
			}
			wantSessionHeld(t, dir)
		})
	}
}

func TestPurgeSessionRefusesAnAgent(t *testing.T) {
	_, dir := purgedSessionStore(t)
	t.Setenv("CLAUDECODE", "1")
	starts := syncStarts(t, nil)
	_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
		t.Error("an agent was asked to confirm")
		return true, nil
	}}, "purge", "session:s1")
	if !errors.Is(err, guards.ErrNoPerson) {
		t.Errorf("an agent's purge returned %v, want ErrNoPerson", err)
	}
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Errorf("the archive holds %v, want both transcripts", got)
	}
	if len(*starts) != 0 {
		t.Errorf("an agent's purge started %v", *starts)
	}
}

func TestPurgeSessionOfSeveralRootsListsTheKeys(t *testing.T) {
	_, dir := purgedSessionStore(t)
	out, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
		t.Error("purge of several sessions asked for a confirm")
		return true, nil
	}}, "purge", "session:s")
	var ie *inputError
	if !errors.As(err, &ie) || !strings.Contains(err.Error(), "2 sessions") {
		t.Errorf("purge session:s returned %v, want an input error that names two sessions", err)
	}
	for _, key := range []string{shopKey, shopVariant, sessionKey("s2")} {
		if !strings.Contains(out, "session:"+key+"\n") {
			t.Errorf("purge omits the key %s:\n%s", key, out)
		}
	}
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Errorf("the archive holds %v, want both transcripts", got)
	}
}

func TestPurgeSessionOfAnUnknownId(t *testing.T) {
	dir := storeEnv(t)
	for _, archived := range []bool{false, true} {
		if archived {
			archiveLines(t, dir, "Use small commits.")
		}
		_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: func(string) (bool, error) {
			t.Error("purge of an unknown id asked for a confirm")
			return true, nil
		}}, "purge", "session:nosuch")
		var ie *inputError
		if !errors.As(err, &ie) || !strings.Contains(err.Error(), "names no transcript") {
			t.Errorf("with an archive %v, purge session:nosuch returned %v, want its input error", archived, err)
		}
		if !archived {
			if _, err := os.Stat(filepath.Join(dir, archive.File)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("purge created the archive, or its check failed: %v", err)
			}
		}
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v, want the transcript", got)
	}
}

func TestPurgeSessionNamesWhatItDoesNotReach(t *testing.T) {
	purgedSessionStore(t)
	out := purgeSessionT(t, "s1")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "session file of the agent") && strings.Contains(line, "backups") && strings.Contains(line, "old git repo") {
			return
		}
	}
	t.Errorf("purge omits its limits:\n%s", out)
}

func TestTheEventOfAPurgeOfASessionHoldsNoKey(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	writeSession(t, home, "sess-alpha1", "Plant the tomatoes.")
	writeSession(t, home, "sess-alpha2", "Water the beans.")
	syncT(t, dir)
	wantNoKey := func(when string) {
		t.Helper()
		e := lastStoreEvent(t, dir)
		if e.Command != "purge" || len(e.Paths) != 0 {
			t.Errorf("after %s, the event is %+v, want the command purge and no path", when, e)
		}
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"sess-alpha", digest(shopFolder), "/work/shop"} {
			if strings.Contains(string(line), s) {
				t.Errorf("after %s, the event holds %q: %s", when, s, line)
			}
		}
	}
	if _, err := purgeSessionRun(t, "sess-alpha"); err == nil {
		t.Fatal("purge of two sessions returned no error")
	}
	wantNoKey("the error of two sessions")
	if e := lastStoreEvent(t, dir); e.Outcome != "error" {
		t.Errorf("the event of the error is %+v", e)
	}
	purgeSessionT(t, "sess-alpha1")
	wantNoKey("a yes")
	if e := lastStoreEvent(t, dir); e.Outcome != "ok" {
		t.Errorf("the event of the removal is %+v", e)
	}
	if _, err := purgeSessionRun(t, "sess-alpha1"); err == nil {
		t.Fatal("purge of a removed session returned no error")
	}
	wantNoKey("the error of an unknown session")
}

func TestPurgeSessionLeavesNoByteInTheFiles(t *testing.T) {
	home, dir, folder, _ := transcriptStore(t, purgedText, "The "+purgedWord+" sleeps.")
	restNow(t)
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	importInto(t, dir, transcriptTree(t, map[string][]string{shopVariant: {purgedText, "Another " + purgedWord + "."}}))
	syncT(t, dir)
	wantSessionHeld(t, dir)
	purgeSessionT(t, "s1")
	wantSessionGone(t, dir)
	for _, marker := range []string{purgedText, purgedWord, shopKey} {
		if found := purgeFilesWith(t, folder, []byte(marker)); len(found) != 0 {
			t.Errorf("the files %v of the bucket hold %q", found, marker)
		}
	}
}

func TestPurgeSessionRemovesBeforeAnyRequest(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText, "The "+purgedWord+" sleeps.")
	restNow(t)
	syncT(t, dir)
	checked := false
	check := func(string) error {
		if !checked {
			checked = true
			if got := archivedTexts(t, dir); len(got) != 0 {
				t.Errorf("the first request runs while the archive holds %v", got)
			}
			for _, marker := range []string{purgedText, purgedWord} {
				if found := purgeFilesWith(t, dir, []byte(marker)); len(found) != 0 {
					t.Errorf("the first request runs while the files %v hold %q", found, marker)
				}
			}
		}
		return nil
	}
	withBucket(t, &hookedBucket{Bucket: folder, put: check, get: check, list: check})
	purgeSessionT(t, "s1")
	if !checked {
		t.Error("the purge sent no request")
	}
}

func TestPurgeSessionWithoutABucketSendsNoRequest(t *testing.T) {
	_, dir := purgedSessionStore(t)
	// The sync of the fixture made the file of the lock.
	if err := os.Remove(filepath.Join(dir, syncLock)); err != nil {
		t.Fatal(err)
	}
	withBucket(t, noRequests{t: t})
	starts := syncStarts(t, nil)
	before := allSyncLogLines(t, dir)
	purgeSessionT(t, "s1")
	wantSessionGone(t, dir)
	if len(*starts) != 0 {
		t.Errorf("the purge started %v", *starts)
	}
	if got := allSyncLogLines(t, dir); !reflect.DeepEqual(got, before) {
		t.Errorf("sync.log holds %q after the purge, want %q: no pass and no transcript work", got, before)
	}
	if _, err := os.Stat(filepath.Join(dir, syncLock)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the purge took the lock of the sync: %v", err)
	}
}

func TestPurgeSessionDeletesTheObjectsAndPutsTheRemoval(t *testing.T) {
	home, dir, path, folder := transcriptStore(t, purgedText)
	restNow(t)
	writeSession(t, home, "s2", "Water the beans.")
	syncT(t, dir)
	importInto(t, dir, transcriptTree(t, map[string][]string{shopVariant: {"Pick the peas."}}))
	syncT(t, dir)
	if got := listKeys(t, folder, "session/"); len(got) != 3 {
		t.Fatalf("session/ holds %v, want three transcripts", got)
	}
	starts := syncStarts(t, nil)
	out := purgeSessionT(t, "s1")
	if !strings.Contains(out, "The bucket holds the removal") {
		t.Errorf("purge prints\n%s", out)
	}
	objects := listKeys(t, folder, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v, want the object of s2", objects)
	}
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want one removal object", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.Contains(line, " deleted=2 removals=1 ") || strings.Contains(line, "stopped") {
		t.Errorf("the line of the transcript work is %q, want two deletes and one removal", line)
	}
	if len(*starts) != 0 {
		t.Errorf("the purge started %v", *starts)
	}
	// A second machine that joins later gets s2 and nothing of s1.
	other := filepath.Join(t.TempDir(), "other")
	connectT(t, other, path)
	syncT(t, other)
	if got := sessionKeys(t, other); len(got) != 0 {
		t.Errorf("the other machine holds %v of s1", got)
	}
}

func TestPurgeSessionDeliversNoTranscriptThatDoesNotRest(t *testing.T) {
	home, dir, _, folder := transcriptStore(t, purgedText)
	writeSession(t, home, "s2", "Water the beans.")
	old := transcriptRest
	transcriptRest = 0
	syncT(t, dir)
	transcriptRest = old
	t.Cleanup(func() { transcriptRest = old })
	if got := listKeys(t, folder, "session/"); len(got) != 2 {
		t.Fatalf("session/ holds %v, want both sessions", got)
	}
	// s2 goes on after its last archive pass.
	writeSession(t, home, "s2", "Water the beans.", "Pick the peas.")
	purgeSessionT(t, "s1")
	if got := listKeys(t, folder, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want only the older object of s2", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.Contains(line, " put=0 ") {
		t.Errorf("the line of the transcript work is %q, want no transcript put", line)
	}
	if got := archived(t, storeArchive(t, dir), "s2"); len(got) != 1 || len(got[sessionKey("s2")]) != 2 {
		t.Errorf("the archive holds %v of s2, want the pass of the purge to read its growth", got)
	}
}

func TestPurgeSessionSurvivesAFailedRequest(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	syncT(t, dir)
	withBucket(t, &hookedBucket{Bucket: folder, put: func(key string) error {
		if strings.HasPrefix(key, "removed/") {
			return errors.New("the invented request failed with " + purgedWord)
		}
		return nil
	}})
	out, err := purgeSessionRun(t, "s1")
	if err == nil {
		t.Fatalf("purge with a failed request returned no error:\n%s", out)
	}
	text := out + err.Error()
	if !strings.Contains(text, "bucket") || !strings.Contains(text, "next sync") || strings.Contains(err.Error(), purgedWord) || strings.Contains(err.Error(), shopKey) {
		t.Errorf("purge omits its pending bucket work, or quotes a key or the request:\n%s", text)
	}
	wantSessionGone(t, dir)
	withBucket(t, folder)
	syncT(t, dir)
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v after the next sync, want the removal", got)
	}
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after the next sync, want nothing", got)
	}
}

// holdArchiveReader opens a read transaction on the archive of the store dir, so a checkpoint cannot truncate the
// write-ahead log. It returns the function that ends the transaction.
func holdArchiveReader(t *testing.T, dir string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM line`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	release := func() {
		tx.Rollback()
		db.Close()
	}
	t.Cleanup(release)
	return release
}

func TestPurgeSessionSendsNoRequestWhileTheCleanupFails(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText, "The "+purgedWord+" sleeps.")
	restNow(t)
	syncT(t, dir)
	release := holdArchiveReader(t, dir)
	var requests []string
	record := func(key string) error {
		requests = append(requests, key)
		return nil
	}
	withBucket(t, &hookedBucket{Bucket: folder, put: record, get: record, list: record})
	out, err := purgeSessionRun(t, "s1")
	if err == nil {
		t.Fatalf("purge with a failed cleanup returned no error:\n%s", out)
	}
	if text := out + err.Error(); !strings.Contains(text, "bucket may still hold") || !strings.Contains(text, "next sync") {
		t.Errorf("purge omits its pending cleanup and bucket work:\n%s", text)
	}
	if len(requests) != 0 {
		t.Errorf("the purge sent %v while the cleanup failed", requests)
	}
	if got := archivedTexts(t, dir); len(got) != 0 {
		t.Errorf("the archive holds %v after the purge", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; stopped pass cleanup") {
		t.Errorf("the line of the transcript work is %q, want the stop of the cleanup", line)
	}
	release()
	withBucket(t, folder)
	syncT(t, dir)
	wantSessionGone(t, dir)
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v after the next sync, want the removal", got)
	}
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after the next sync, want nothing", got)
	}
}

func TestPurgeSessionSaysTheBucketMayHoldARefusedObject(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	syncT(t, dir)
	if err := folder.Put(context.Background(), "session/broken", []byte("no object")); err != nil {
		t.Fatal(err)
	}
	out, err := purgeSessionRun(t, "s1")
	if err == nil {
		t.Fatalf("purge with a refused object returned no error:\n%s", out)
	}
	text := out + err.Error()
	if !strings.Contains(text, "bucket may still hold") || !strings.Contains(text, "next sync") || strings.Contains(out, "no transcript of the session") {
		t.Errorf("purge claims a clean bucket despite a refused object:\n%s", text)
	}
	wantSessionGone(t, dir)
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want the removal", got)
	}
}

func TestPurgeSessionFailsWhileAPassRuns(t *testing.T) {
	_, dir := purgedSessionStore(t)
	unlock, ok, err := lockStoreFile(dir, archiveLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	out, err := purgeSessionRun(t, "s1")
	unlock()
	if !errors.Is(err, errPassRuns) {
		t.Errorf("purge while a pass runs returned %v, want errPassRuns:\n%s", err, out)
	}
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Errorf("the archive holds %v, want both transcripts", got)
	}
}

func TestPurgeSessionWhileASyncRunsRemovesLocally(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	syncT(t, dir)
	unlock, ok, err := lockStoreFile(dir, syncLock)
	if err != nil || !ok {
		t.Fatalf("take the lock: %v, %v", ok, err)
	}
	s := &sessionRequests{Bucket: folder}
	withBucket(t, s)
	out, err := purgeSessionRun(t, "s1")
	unlock()
	if err == nil || !strings.Contains(err.Error(), "bucket") || !strings.Contains(err.Error(), "next sync") {
		t.Errorf("purge while a sync runs returned %v, want the pending bucket work:\n%s", err, out)
	}
	if len(s.requests) != 0 {
		t.Errorf("the purge sent %v while the sync held its lock", s.requests)
	}
	wantSessionGone(t, dir)
	withBucket(t, folder)
	syncT(t, dir)
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v after the next sync, want the removal", got)
	}
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after the next sync, want nothing", got)
	}
}

func TestInitFailsWhileAPurgeOfASessionRuns(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, purgedText)
	restNow(t)
	syncT(t, dir)
	var initErr error
	ran := false
	withBucket(t, &hookedBucket{Bucket: folder, put: func(key string) error {
		if strings.HasPrefix(key, "removed/") && !ran {
			ran = true
			_, initErr = runStoreInit(t, dir, newFolderPath(t))
			t.Setenv("MEMCORE_HOME", dir)
		}
		return nil
	}})
	purgeSessionT(t, "s1")
	if !ran {
		t.Fatal("the purge put no removal object")
	}
	if !errors.Is(initErr, errLocked) {
		t.Errorf("init inside the purge returned %v, want errLocked", initErr)
	}
}

func TestThePassSkipsARemovedSession(t *testing.T) {
	home, dir := purgedSessionStore(t)
	purgeSessionT(t, "s1")
	writeSession(t, home, "s1", purgedText, "The "+purgedWord+" sleeps.", "It grows.")
	syncT(t, dir)
	wantSessionGone(t, dir)
	if got := archived(t, storeArchive(t, dir), "s2"); len(got) != 1 {
		t.Errorf("the archive holds %v of s2", got)
	}
}

func TestThePassSkipsARemovedSessionWithAnImportedVariant(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	importInto(t, dir, transcriptTree(t, map[string][]string{shopVariant: {purgedText, "Another " + purgedWord + "."}}))
	writeSession(t, home, "s1", "Plant the tomatoes.")
	syncT(t, dir)
	if got := sessionKeys(t, dir); len(got) != 2 {
		t.Fatalf("the archive holds %v, want the variant and the session", got)
	}
	// The person names the variant with a short hash.
	purgeSessionT(t, shopVariant)
	writeSession(t, home, "s1", "Plant the tomatoes.", "The "+purgedWord+" grows.")
	syncT(t, dir)
	wantSessionGone(t, dir)
}

func TestHelpOfPurgeNamesTheSession(t *testing.T) {
	storeEnv(t)
	out, err := run(t, t.TempDir(), "", "help", "purge")
	if err != nil || !strings.Contains(out, "session:<id>") || !strings.Contains(out, "<path>@<version> | doc:<id>@<version>") {
		t.Errorf("help purge: %v\n%s", err, out)
	}
}

func TestPurgeOfADocumentIsUnchanged(t *testing.T) {
	dir, s, v, _ := purgeStore(t)
	archiveLines(t, dir, "Use small commits.")
	out := purgeVersion(t, v)
	if !strings.Contains(out, "Purged the body "+v.Body) {
		t.Errorf("purge prints\n%s", out)
	}
	if _, err := s.Body(v.Body); !errors.Is(err, sqlstore.ErrPurged) {
		t.Errorf("the body after purge: %v, want ErrPurged", err)
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v after the purge of a document, want the transcript", got)
	}
	if e := lastStoreEvent(t, dir); e.Command != "purge" || !reflect.DeepEqual(e.Paths, []string{"memories/locker.md"}) {
		t.Errorf("the event of the purge is %+v", e)
	}
}

func TestARemovalReachesTheOtherMachine(t *testing.T) {
	a, b, _, folder := twoMachines(t)
	restNow(t)
	writeSession(t, a.home, "s1", purgedText, "The "+purgedWord+" sleeps.")
	a.sync(t)
	b.sync(t)
	wantSessionHeld(t, b.dir)
	a.use(t)
	purgeSessionT(t, "s1")
	wantSessionGone(t, a.dir)
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after the purge, want nothing", got)
	}
	wantSessionHeld(t, b.dir)
	b.sync(t)
	wantSessionGone(t, b.dir)
	if got := listKeys(t, folder, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v, want the removal object", got)
	}
}

func TestALateTranscriptOfARemovedSessionIsDeleted(t *testing.T) {
	a, b, path, folder := twoMachines(t)
	restNow(t)
	writeSession(t, a.home, "s1", purgedText)
	a.sync(t)
	b.sync(t)
	// A machine that was offline holds the session, and has not fetched the removal.
	offline := filepath.Join(t.TempDir(), "offline")
	connectT(t, offline, path)
	oa := storeArchive(t, offline)
	if _, err := oa.Append(shopKey, shopHeader, []archive.Line{{Time: "2026-11-04T10:00:00Z", Who: "you", Text: purgedText}, {Time: "2026-11-04T10:01:00Z", Who: "you", Text: "The " + purgedWord + " is late."}}, nil); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	purgeSessionT(t, "s1")
	// It delivers without a fetch, as a delivery that started before the purge.
	if r, err := mailbox.DeliverTranscripts(t.Context(), oa, openStoreT(t, offline), folder, syncRoot, 1<<62); err != nil || r.Put != 1 {
		t.Fatalf("the late delivery reports %+v, %v", r, err)
	}
	if got := listKeys(t, folder, "session/"); len(got) != 1 {
		t.Fatalf("session/ holds %v, want the late object", got)
	}
	b.sync(t)
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after the sync of the other machine, want nothing", got)
	}
	wantSessionGone(t, b.dir)
	a.sync(t)
	wantSessionGone(t, a.dir)
}

func TestAMachineThatJoinsAfterARemovalGetsNoTranscript(t *testing.T) {
	newHome(t)
	first := machine{dir: filepath.Join(t.TempDir(), "first"), home: t.TempDir()}
	second := machine{dir: filepath.Join(t.TempDir(), "second"), home: t.TempDir()}
	folder := newFolderPath(t)
	first.use(t)
	initT(t, first.dir, folder)
	restNow(t)
	writeSession(t, first.home, "s1", purgedText, "The "+purgedWord+" sleeps.")
	writeSession(t, first.home, "s2", "Water the beans.")
	first.sync(t)
	first.use(t)
	purgeSessionT(t, "s1")
	// The second machine holds the session in its own files of Claude Code.
	writeSession(t, second.home, "s1", purgedText, "The "+purgedWord+" sleeps.")
	second.use(t)
	joinT(t, second.dir, rootKeyOf(t, first.dir).Text(), folder)
	second.sync(t)
	wantSessionGone(t, second.dir)
	if got := archived(t, storeArchive(t, second.dir), "s2"); len(got) != 1 {
		t.Errorf("the second machine holds %v of s2, want the other session", got)
	}
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want only s2", got)
	}
}

func TestARefilledBucketGetsTheRemoval(t *testing.T) {
	home := newHome(t)
	dir := storeEnv(t)
	folder := newFolderPath(t)
	initT(t, dir, folder)
	restNow(t)
	writeSession(t, home, "s1", purgedText)
	syncT(t, dir)
	purgeSessionT(t, "s1")
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := listKeys(t, b, "removed/"); len(got) != 1 {
		t.Fatalf("removed/ holds %v, want the removal", got)
	}
	// The bucket is lost, and the person fills an empty one.
	for _, key := range listKeys(t, b, "") {
		if err := b.Delete(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	initT(t, dir, folder)
	syncT(t, dir)
	if got := listKeys(t, b, "removed/"); len(got) != 1 {
		t.Errorf("removed/ holds %v after the refill and a sync, want the removal again", got)
	}
	if got := listKeys(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing", got)
	}
}
