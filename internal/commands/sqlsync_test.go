package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/mailbox"
	"github.com/atmin/memcore/internal/sealed"
	"github.com/atmin/memcore/internal/sqlstore"
	"github.com/klauspost/compress/zstd"
)

// bytes32 returns 32 bytes of the value b. The tests of the sync build every key from fixed bytes.
func bytes32(b byte) [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = b
	}
	return k
}

// syncRoot is the root key of the tests of the sync.
var syncRoot = sealed.RootKeyOf(1, bytes32(0x5a))

// syncKey returns a data key of the number n, whose id and bytes come from b.
func syncKey(n uint32, b byte) sealed.DataKey {
	var id [16]byte
	for i := range id {
		id[i] = b
	}
	return sealed.DataKeyOf(id, n, bytes32(b))
}

// syncFolder returns a new bucket folder that holds the key objects of keys under syncRoot.
func syncFolder(t *testing.T, keys ...sealed.DataKey) (string, *bucket.Folder) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bucket")
	b, err := bucket.NewFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		putKeyObject(t, b, syncRoot, k)
	}
	return dir, b
}

// putKeyObject puts the key object of k under root into b, and returns its key.
func putKeyObject(t *testing.T, b bucket.Bucket, root sealed.RootKey, k sealed.DataKey) string {
	t.Helper()
	object, err := sealed.SealKey(root, k)
	if err != nil {
		t.Fatal(err)
	}
	key := "keys/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// connectT connects the store in dir to the bucket folder: it writes root.key with syncRoot, and the file of the
// bucket.
func connectT(t *testing.T, dir, folder string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := sealed.WriteRootKey(dir, syncRoot); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketFile(dir, bucketConfig{Folder: folder}); err != nil {
		t.Fatal(err)
	}
}

// writeDoc writes a first version of a memory into the store in dir.
func writeDoc(t *testing.T, dir, name, body string) sqlstore.Version {
	t.Helper()
	s := openSQL(t, dir)
	defer s.Close()
	v, err := s.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: name, Body: []byte(body)})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// headIDs returns the ids of the heads of the store in dir, sorted.
func headIDs(t *testing.T, dir string) []string {
	t.Helper()
	s := openSQL(t, dir)
	defer s.Close()
	hs, err := s.Heads()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range hs {
		out = append(out, h.ID)
	}
	slices.Sort(out)
	return out
}

// runSync runs sync on the store in dir, and returns what it printed and its error.
func runSync(t *testing.T, dir string) (string, error) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", dir)
	return run(t, t.TempDir(), "", "sync")
}

// syncT runs sync on the store in dir, and fails the test on an error.
func syncT(t *testing.T, dir string) {
	t.Helper()
	if out, err := runSync(t, dir); err != nil {
		t.Fatalf("sync of %s: %v\n%s", dir, err, out)
	}
}

// syncLogLines returns the lines of sync.log in dir that the bucket work wrote: every line but those of the archive
// pass.
func syncLogLines(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, line := range allSyncLogLines(t, dir) {
		if f := strings.Fields(line); len(f) < 2 || f[1] != "archive" {
			out = append(out, line)
		}
	}
	return out
}

// allSyncLogLines returns the lines of sync.log in dir.
func allSyncLogLines(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "sync.log"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// listKeys returns the keys under prefix in b.
func listKeys(t *testing.T, b bucket.Bucket, prefix string) []string {
	t.Helper()
	objects, err := b.List(context.Background(), prefix)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range objects {
		out = append(out, o.Key)
	}
	return out
}

// hookedBucket is a bucket that runs a hook before a put, a get or a list. A hook that returns an error fails the
// request.
type hookedBucket struct {
	bucket.Bucket
	put  func(key string) error
	get  func(key string) error
	list func(prefix string) error
}

func (h *hookedBucket) Put(ctx context.Context, key string, body []byte) error {
	if h.put != nil {
		if err := h.put(key); err != nil {
			return err
		}
	}
	return h.Bucket.Put(ctx, key, body)
}

func (h *hookedBucket) Get(ctx context.Context, key string) ([]byte, error) {
	if h.get != nil {
		if err := h.get(key); err != nil {
			return nil, err
		}
	}
	return h.Bucket.Get(ctx, key)
}

func (h *hookedBucket) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	if h.list != nil {
		if err := h.list(prefix); err != nil {
			return nil, err
		}
	}
	return h.Bucket.List(ctx, prefix)
}

// withBucket makes each command open b instead of the bucket of its file, until the end of the test.
func withBucket(t *testing.T, b bucket.Bucket) {
	t.Helper()
	old := openBucket
	openBucket = func(bucketConfig) (bucket.Bucket, error) { return b, nil }
	t.Cleanup(func() { openBucket = old })
}

// putMalformed puts a row object that k seals and whose rows are wrong in themselves: a purge with value as its
// hash. It returns the key of the object.
func putMalformed(t *testing.T, b bucket.Bucket, k sealed.DataKey, value string) string {
	t.Helper()
	plain := fmt.Sprintf("memcore object 1\npurged 2\nhash %d\n%s\ntime 1\n1\n", len(value), value)
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	object, err := sealed.SealRows(k, enc.EncodeAll([]byte(plain), nil))
	if err != nil {
		t.Fatal(err)
	}
	key := "live/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

// deliverMany writes n documents into a new store, and delivers each in its own object into b.
func deliverMany(t *testing.T, b bucket.Bucket, n int) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	s := openSQL(t, dir)
	for i := range n {
		if _, err := s.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: fmt.Sprintf("many-%03d", i), Body: []byte(fmt.Sprintf("%d\n", i))}); err != nil {
			t.Fatal(err)
		}
		if _, err := mailbox.Deliver(context.Background(), s, b, syncRoot); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSyncFetchesDeliversAndCompacts(t *testing.T) {
	sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	a, other := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	connectT(t, a, folder)
	connectT(t, other, folder)

	va := writeDoc(t, a, "from-a", "a\n")
	syncT(t, a)
	vb := writeDoc(t, other, "from-b", "b\n")
	syncT(t, other)
	syncT(t, a)
	want := []string{va.ID, vb.ID}
	slices.Sort(want)
	for _, dir := range []string{a, other} {
		if got := headIDs(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("the store %s holds the heads %v, want %v", dir, got, want)
		}
	}

	// More than 64 live objects: the next sync compacts them.
	deliverMany(t, b, 65)
	syncT(t, a)
	if got := headIDs(t, a); len(got) != 67 {
		t.Errorf("the store holds %d heads after the sync, want 67", len(got))
	}
	if live, archive := listKeys(t, b, "live/"), listKeys(t, b, "archive/"); len(live) != 0 || len(archive) == 0 {
		t.Errorf("after the compaction, live/ holds %d objects and archive/ %d, want none and some", len(live), len(archive))
	}
	if _, err := os.Stat(filepath.Join(a, "sync.ended")); err != nil {
		t.Errorf("the sync wrote no sync.ended: %v", err)
	}
}

// shopSession writes a session of Claude Code in the project /work/shop into the folder of Claude Code under home.
func shopSession(t *testing.T, home string, texts ...string) {
	t.Helper()
	var b strings.Builder
	for _, text := range texts {
		b.WriteString(said("s1", "/work/shop", text))
	}
	writeT(t, filepath.Join(home, ".claude", "projects"), shopFolder+"/s1.jsonl", b.String())
}

// archivedTexts returns the texts of the lines of the transcripts of the session s1 in the archive of the store dir.
func archivedTexts(t *testing.T, dir string) []string {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var out []string
	for _, lines := range archived(t, a, "s1") {
		out = append(out, textsOf(lines)...)
	}
	return out
}

func TestSyncArchivesAfterTheBucketWork(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	folder, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	shopSession(t, home, "Use small commits.")
	syncT(t, dir)
	if got := archivedTexts(t, dir); !reflect.DeepEqual(got, []string{"Use small commits."}) {
		t.Errorf("the archive holds %v after a sync", got)
	}
	lines := allSyncLogLines(t, dir)
	if len(lines) != 2 || !strings.Contains(lines[0], " put=1 ") || !strings.Contains(lines[1], " archive transcripts=1 lines=1") {
		t.Errorf("sync.log holds %q, want the line of the bucket, then the line of the archive", lines)
	}
}

func TestSyncArchivesWithoutABucket(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	shopSession(t, home, "Use small commits.")
	if out, err := runSync(t, dir); err != nil {
		t.Errorf("sync without a bucket file returned %v, want no error\n%s", err, out)
	}
	if got := archivedTexts(t, dir); !reflect.DeepEqual(got, []string{"Use small commits."}) {
		t.Errorf("the archive holds %v after a sync without a bucket", got)
	}
	if lines := allSyncLogLines(t, dir); len(lines) != 1 || !strings.HasSuffix(lines[0], " archive transcripts=1 lines=1") {
		t.Errorf("sync without a bucket file logged %q, want only the line of the archive", lines)
	}
	if _, err := os.Stat(filepath.Join(dir, "sync.ended")); err != nil {
		t.Errorf("the sync wrote no sync.ended: %v", err)
	}
}

func TestASecondArchivePassEndsAtOnce(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	folder, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	shopSession(t, home, "Use small commits.")
	unlock, ok, err := lockStoreFile(dir, "archive.lock")
	if err != nil || !ok {
		t.Fatalf("lock the archive: %v, %v", ok, err)
	}
	syncT(t, dir)
	unlock()
	if got := archivedTexts(t, dir); len(got) != 0 {
		t.Errorf("a pass while another holds the lock archived %v", got)
	}
	lines := allSyncLogLines(t, dir)
	if len(lines) != 1 || strings.Contains(lines[0], "archive") {
		t.Errorf("sync.log holds %q, want only the line of the bucket", lines)
	}
}

func TestAFailedArchivePassKeepsTheResultOfTheSync(t *testing.T) {
	home := newHome(t)
	for _, connected := range []bool{true, false} {
		dir := sqlEnv(t)
		if connected {
			folder, _ := syncFolder(t, syncKey(1, 0x21))
			connectT(t, dir, folder)
		}
		writeDoc(t, dir, "fact", "fact\n")
		shopSession(t, home, "Use small commits.")
		// A folder in the place of the file of the archive: the archive fails to open.
		mkdirT(t, filepath.Join(dir, "archive.db"))
		if out, err := runSync(t, dir); err != nil {
			t.Errorf("a sync whose archive failed returned %v, want no error\n%s", err, out)
		}
		lines := allSyncLogLines(t, dir)
		if len(lines) == 0 || !strings.HasSuffix(lines[len(lines)-1], " archive stopped open") {
			t.Errorf("sync.log holds %q, want the line of the archive with the class open", lines)
		}
		if connected && (len(lines) != 2 || strings.Contains(lines[0], "stopped")) {
			t.Errorf("sync.log holds %q, want a bucket line without a stop", lines)
		}
	}

	// A failed bucket work keeps its error after a pass that succeeds.
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	withBucket(t, &hookedBucket{Bucket: b, put: func(string) error { return errors.New("the network is down") }})
	if _, err := runSync(t, dir); err == nil {
		t.Error("a sync whose bucket work failed returned no error")
	}
	if lines := allSyncLogLines(t, dir); len(lines) != 2 || !strings.HasSuffix(lines[0], "; stopped deliver request") || !strings.Contains(lines[1], " archive transcripts=") {
		t.Errorf("sync.log holds %q, want the stop of the bucket work, then the line of the archive", lines)
	}
}

func TestSyncLogsTheArchivePass(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	writeDoc(t, dir, "fact", "fact\n")
	shopSession(t, home, "Use small commits.", "Squash before a push.")
	syncT(t, dir)
	syncT(t, dir)
	shopSession(t, home, "Use small commits.", "Squash before a push.", "Tag the release.")
	syncT(t, dir)
	lines := allSyncLogLines(t, dir)
	want := []string{" archive transcripts=1 lines=2", " archive transcripts=0 lines=0", " archive transcripts=1 lines=1"}
	if len(lines) != len(want) {
		t.Fatalf("sync.log holds %q, want %d lines", lines, len(want))
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("the line %d of sync.log is %q, want it to end with %q", i, lines[i], w)
		}
		if _, err := time.Parse(time.RFC3339, strings.Fields(lines[i])[0]); err != nil {
			t.Errorf("the line %d of sync.log starts with no time: %q", i, lines[i])
		}
	}
	// A file that the pass cannot read stops it with the class read, and names no file.
	file := filepath.Join(home, ".claude", "projects", shopFolder, "s1.jsonl")
	appendT(t, file, said("s1", "/work/shop", "Ship it."))
	lockOut(t, file)
	syncT(t, dir)
	lines = allSyncLogLines(t, dir)
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, " archive stopped read") || strings.Contains(last, "s1") {
		t.Errorf("the last line of sync.log is %q, want the class read and no file", last)
	}
	// A folder of Claude Code that fails to read stops the pass with the class read too.
	claude := filepath.Join(home, ".claude")
	lockOut(t, claude)
	t.Cleanup(func() { os.Chmod(claude, 0o755) })
	syncT(t, dir)
	lines = allSyncLogLines(t, dir)
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, " archive stopped read") {
		t.Errorf("after a folder that fails to read, the last line of sync.log is %q, want the class read", last)
	}
}

func TestASecondSyncEndsAtOnce(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("lock the store: %v, %v", ok, err)
	}
	defer unlock()
	old := openBucket
	openBucket = func(bucketConfig) (bucket.Bucket, error) {
		t.Error("a second sync opened the bucket")
		return old(bucketConfig{Folder: folder})
	}
	t.Cleanup(func() { openBucket = old })
	if out, err := runSync(t, dir); err != nil {
		t.Errorf("a second sync returned %v, want nothing\n%s", err, out)
	}
	if got := listKeys(t, b, "live/"); len(got) != 0 {
		t.Errorf("a second sync put %v", got)
	}
	if lines := syncLogLines(t, dir); len(lines) != 0 {
		t.Errorf("a second sync logged %v, want nothing", lines)
	}
}

func TestSyncLogsItsReport(t *testing.T) {
	dir := sqlEnv(t)
	folder, _ := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	syncT(t, dir)
	syncT(t, dir)
	lines := syncLogLines(t, dir)
	if len(lines) != 2 {
		t.Fatalf("sync.log holds %d lines after two syncs, want 2:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, want := range [][]string{
		{"got=0", "passes=0", "ended=true", "put=1", "bundles=0", "deleted=0", "refused=0"},
		{"got=1", "passes=1", "ended=true", "put=0", "refused=0"},
	} {
		for _, w := range want {
			if !strings.Contains(" "+lines[i]+" ", " "+w+" ") {
				t.Errorf("the line %d of sync.log is %q, want %q in it", i, lines[i], w)
			}
		}
		if strings.Contains(lines[i], "stopped") {
			t.Errorf("the line %d of sync.log names a stop: %q", i, lines[i])
		}
	}
	info, err := os.Stat(filepath.Join(dir, "sync.log"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("sync.log has the mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
}

func TestSyncLogsARefusedObject(t *testing.T) {
	dir := sqlEnv(t)
	k := syncKey(1, 0x21)
	folder, b := syncFolder(t, k)
	connectT(t, dir, folder)
	bad := putMalformed(t, b, k, "not-a-hash")
	syncT(t, dir)
	lines := syncLogLines(t, dir)
	if len(lines) != 1 || !strings.Contains(lines[0], "refused=1") || !strings.Contains(lines[0], "; refused "+bad+" rows") {
		t.Errorf("sync.log holds %q, want one line that names the refused %s with the class rows", lines, bad)
	}
}

// failingTransport answers every request with an error of S3 whose message holds the secret.
type failingTransport struct {
	secret string
	calls  int
}

func (f *failingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	body := "<Error><Code>SignatureDoesNotMatch</Code><Message>the secret " + f.secret + " does not fit</Message></Error>"
	return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
}

func TestSyncLogHoldsNoKey(t *testing.T) {
	const secret = "invented-secret-of-the-test-0000"
	keyText := strings.Split(syncRoot.Text(), "-")[4] // the key part of the text of the root key

	t.Run("the secret key of the bucket file", func(t *testing.T) {
		dir := sqlEnv(t)
		connectT(t, dir, "/unused")
		if err := writeBucketFile(dir, bucketConfig{Endpoint: "https://store.example.com", Region: "test-1", Bucket: "invented-bucket", AccessKey: "test-access", SecretKey: secret, PathStyle: true}); err != nil {
			t.Fatal(err)
		}
		transport := &failingTransport{secret: secret}
		old := s3Transport
		s3Transport = transport
		t.Cleanup(func() { s3Transport = old })
		writeDoc(t, dir, "fact", "fact\n")
		out, err := runSync(t, dir)
		if err == nil || transport.calls == 0 {
			t.Fatalf("sync against a failing bucket returned %v after %d requests, want an error", err, transport.calls)
		}
		text := out + err.Error() + strings.Join(syncLogLines(t, dir), "\n")
		for _, s := range []string{secret, keyText, syncRoot.Text()} {
			if strings.Contains(text, s) {
				t.Errorf("the print, the error or sync.log holds the secret %q:\n%s", s, text)
			}
		}
		if lines := syncLogLines(t, dir); len(lines) != 1 || !strings.Contains(lines[0], "stopped keys request") {
			t.Errorf("sync.log holds %q, want one line that stops at the keys with a request", lines)
		}
	})

	t.Run("a field of a malformed object", func(t *testing.T) {
		dir := sqlEnv(t)
		k := syncKey(1, 0x21)
		folder, b := syncFolder(t, k)
		connectT(t, dir, folder)
		putMalformed(t, b, k, secret)
		out, err := runSync(t, dir)
		if err != nil {
			t.Fatalf("sync: %v\n%s", err, out)
		}
		text := out + strings.Join(syncLogLines(t, dir), "\n")
		for _, s := range []string{secret, keyText, syncRoot.Text()} {
			if strings.Contains(text, s) {
				t.Errorf("the print or sync.log holds the secret %q:\n%s", s, text)
			}
		}
	})
}

func TestSyncDoesNotCompactAfterAFetchThatDidNotEnd(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	deliverMany(t, b, 65)
	// Each list of live/ finds a new object, so the fetch ends at its count of passes.
	more := filepath.Join(t.TempDir(), "more")
	s := openSQL(t, more)
	lists := 0
	withBucket(t, &hookedBucket{Bucket: b, list: func(prefix string) error {
		if prefix != "live/" {
			return nil
		}
		lists++
		if _, err := s.Write(sqlstore.Change{Doc: sqlstore.NewDocID(), Kind: "memory", Name: fmt.Sprintf("more-%d", lists), Body: []byte("more\n")}); err != nil {
			return err
		}
		_, err := mailbox.Deliver(context.Background(), s, b, syncRoot)
		return err
	}})
	syncT(t, dir)
	if got := listKeys(t, b, "archive/"); len(got) != 0 {
		t.Errorf("a sync whose fetch did not end compacted into %v", got)
	}
	if lines := syncLogLines(t, dir); len(lines) != 1 || !strings.Contains(lines[0], "ended=false") || !strings.Contains(lines[0], "bundles=0") {
		t.Errorf("sync.log holds %q, want a fetch that did not end and no bundle", lines)
	}
}

func TestSyncLogsAFailedRequestOnce(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	writeDoc(t, dir, "fact", "fact\n")
	var puts []string
	withBucket(t, &hookedBucket{Bucket: b, put: func(key string) error {
		puts = append(puts, key)
		return errors.New("the network is down")
	}})
	out, err := runSync(t, dir)
	if err == nil || strings.Contains(err.Error()+out, "the network is down") {
		t.Errorf("sync with a failing put returned %v, want an error that holds only the class\n%s", err, out)
	}
	if len(puts) != 1 {
		t.Errorf("sync sent %d puts %v, want one and no second attempt", len(puts), puts)
	}
	lines := syncLogLines(t, dir)
	if len(lines) != 1 || !strings.Contains(lines[0], "put=0") || !strings.Contains(lines[0], "ended=true") || !strings.HasSuffix(lines[0], "; stopped deliver request") {
		t.Errorf("sync.log holds %q, want one line with the counts and the stop at the delivery", lines)
	}
}

func TestSyncStopsAfterAFailedGetOfAKey(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21), syncKey(2, 0x22), syncKey(3, 0x23))
	connectT(t, dir, folder)
	keys := listKeys(t, b, "keys/")
	var gets, lists []string
	withBucket(t, &hookedBucket{Bucket: b,
		get: func(key string) error {
			gets = append(gets, key)
			if key == keys[0] {
				return errors.New("the network is down")
			}
			return nil
		},
		list: func(prefix string) error {
			lists = append(lists, prefix)
			return nil
		},
	})
	if _, err := runSync(t, dir); err == nil {
		t.Error("sync with a failed get of a key returned no error")
	}
	if !reflect.DeepEqual(gets, keys) {
		t.Errorf("sync got %v, want each of the three key objects once", gets)
	}
	if !reflect.DeepEqual(lists, []string{"keys/"}) {
		t.Errorf("sync listed %v, want only keys/", lists)
	}
	if lines := syncLogLines(t, dir); len(lines) != 1 || !strings.HasSuffix(lines[0], "; stopped keys request") {
		t.Errorf("sync.log holds %q, want one line that stops at the keys", lines)
	}
}

func TestSyncIsNotListed(t *testing.T) {
	home := newHome(t)
	sqlEnv(t)
	for _, name := range []string{"help", "orient"} {
		out, err := run(t, home, "", name)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if strings.Contains(out, "memcore sync") {
			t.Errorf("%s names the command sync:\n%s", name, out)
		}
	}
}

func TestBucketFileRoundTrip(t *testing.T) {
	for _, c := range []bucketConfig{
		{Folder: "/shared/bucket"},
		{Endpoint: "https://store.example.com", Region: "test-1", Bucket: "invented-bucket", Prefix: "memory/", AccessKey: "test-access", SecretKey: "invented-secret", PathStyle: true},
		{Endpoint: "http://127.0.0.1:9000", Region: "test-1", Bucket: "invented-bucket", AccessKey: "test-access", SecretKey: "invented-secret"},
	} {
		dir := t.TempDir()
		if err := writeBucketFile(dir, c); err != nil {
			t.Fatal(err)
		}
		got, err := readBucketFile(dir)
		if err != nil || got != c {
			t.Errorf("readBucketFile returned %+v, %v; want %+v", got, err, c)
		}
	}
}

func TestBucketFileHasTheMode0600(t *testing.T) {
	dir := t.TempDir()
	if err := writeBucketFile(dir, bucketConfig{Folder: "/shared/bucket"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "bucket.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("bucket.json has the mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
}

func TestReadBucketFileRefusesAnOpenFile(t *testing.T) {
	const secret = "invented-secret"
	dir := t.TempDir()
	if err := writeBucketFile(dir, bucketConfig{Endpoint: "https://store.example.com", Region: "test-1", Bucket: "invented-bucket", AccessKey: "test-access", SecretKey: secret}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "bucket.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readBucketFile(dir); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("readBucketFile of a file of the mode 0644 returned %v, want an error without the secret", err)
	}

	// A file that is no bucket file is refused without its content.
	if err := os.WriteFile(filepath.Join(dir, "bucket.json"), []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "bucket.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBucketFile(dir); err == nil || strings.Contains(err.Error(), secret) || bytes.Contains([]byte(err.Error()), []byte("'i'")) {
		t.Errorf("readBucketFile of a file that is no JSON returned %v, want an error without the content", err)
	}
}

// stalledBucket is a bucket whose list of live/ waits until its context ends.
type stalledBucket struct{ bucket.Bucket }

func (s stalledBucket) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	if prefix == "live/" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.Bucket.List(ctx, prefix)
}

func TestSyncEndsAStalledRequest(t *testing.T) {
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })
	withBucket(t, stalledBucket{b})
	if _, err := runSync(t, dir); err == nil {
		t.Fatal("sync with a stalled request returned no error")
	}
	if lines := syncLogLines(t, dir); len(lines) != 1 || !strings.HasSuffix(lines[0], "; stopped fetch request") {
		t.Errorf("sync.log holds %q, want one line that stops at the fetch with a request", lines)
	}
	unlock, ok, err := lockStoreFile(dir, "sync.lock")
	if err != nil || !ok {
		t.Fatalf("the lock after the stalled sync: %v, %v; want it free", ok, err)
	}
	unlock()
}
