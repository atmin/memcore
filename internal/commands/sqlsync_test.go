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

// syncLogLines returns the lines of sync.log in dir that the bucket work of the rows wrote: every line but those of
// the archive pass and of the transcript work.
func syncLogLines(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, line := range allSyncLogLines(t, dir) {
		if f := strings.Fields(line); len(f) < 2 || f[1] != "archive" && f[1] != "transcripts" {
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
	if len(lines) != 3 || !strings.Contains(lines[0], " put=1 ") || !strings.Contains(lines[1], " archive transcripts=1 lines=1") || !strings.Contains(lines[2], " transcripts ") {
		t.Errorf("sync.log holds %q, want the line of the bucket, then the line of the archive, then the line of the transcripts", lines)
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
	if len(lines) != 2 || strings.Contains(lines[0], "archive") || !strings.HasSuffix(lines[1], " transcripts got=0 put=0 deleted=0 removals=0 large=0 refused=0; stopped pass held") {
		t.Errorf("sync.log holds %q, want only the line of the bucket, and the line of the transcripts that names the held pass", lines)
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
		archiveAt := len(lines) - 1
		if connected {
			archiveAt = 1
		}
		if archiveAt < 0 || archiveAt >= len(lines) || !strings.HasSuffix(lines[archiveAt], " archive stopped open") {
			t.Errorf("sync.log holds %q, want the line of the archive with the class open", lines)
		}
		if connected && (len(lines) != 3 || strings.Contains(lines[0], "stopped") || !strings.HasSuffix(lines[2], "; stopped pass open")) {
			t.Errorf("sync.log holds %q, want a bucket line without a stop, and a line of the transcripts that names the pass", lines)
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
	if lines := allSyncLogLines(t, dir); len(lines) != 3 || !strings.HasSuffix(lines[0], "; stopped deliver request") || !strings.Contains(lines[1], " archive transcripts=") ||
		!strings.HasSuffix(lines[2], "; stopped rows request") {
		t.Errorf("sync.log holds %q, want the stop of the bucket work, then the line of the archive, then the line of the transcripts", lines)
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

// restNow lowers the time of rest of a transcript to 0 until the end of the test, so a sync puts each session that
// it archived.
func restNow(t *testing.T) {
	t.Helper()
	old := transcriptRest
	transcriptRest = 0
	t.Cleanup(func() { transcriptRest = old })
}

// withSyncHook runs hook at each point of a sync until the end of the test.
func withSyncHook(t *testing.T, hook func(point string)) {
	t.Helper()
	old := syncHook
	syncHook = hook
	t.Cleanup(func() { syncHook = old })
}

// transcriptStore sets up a new home with the session s1 of the shop, and a store connected to a new bucket folder.
// It returns the home, the folder of the store, the folder of the bucket and the bucket.
func transcriptStore(t *testing.T, texts ...string) (string, string, string, *bucket.Folder) {
	t.Helper()
	home := newHome(t)
	dir := sqlEnv(t)
	folder, b := syncFolder(t, syncKey(1, 0x21))
	connectT(t, dir, folder)
	shopSession(t, home, texts...)
	return home, dir, folder, b
}

// transcriptLogLines returns the lines of sync.log in dir that the transcript work wrote.
func transcriptLogLines(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, line := range allSyncLogLines(t, dir) {
		if f := strings.Fields(line); len(f) >= 2 && f[1] == "transcripts" {
			out = append(out, line)
		}
	}
	return out
}

// lastTranscriptLine returns the last line of sync.log in dir that the transcript work wrote, and fails the test
// when it wrote none.
func lastTranscriptLine(t *testing.T, dir string) string {
	t.Helper()
	lines := transcriptLogLines(t, dir)
	if len(lines) == 0 {
		t.Fatalf("sync.log holds no line of the transcript work: %q", allSyncLogLines(t, dir))
	}
	return lines[len(lines)-1]
}

// sessionRequests is a bucket that records each request under session/.
type sessionRequests struct {
	bucket.Bucket
	requests []string
}

func (s *sessionRequests) note(kind, key string) {
	if strings.HasPrefix(key, "session/") {
		s.requests = append(s.requests, kind+" "+key)
	}
}

func (s *sessionRequests) Put(ctx context.Context, key string, body []byte) error {
	s.note("put", key)
	return s.Bucket.Put(ctx, key, body)
}

func (s *sessionRequests) Get(ctx context.Context, key string) ([]byte, error) {
	s.note("get", key)
	return s.Bucket.Get(ctx, key)
}

func (s *sessionRequests) List(ctx context.Context, prefix string) ([]bucket.Object, error) {
	s.note("list", prefix)
	return s.Bucket.List(ctx, prefix)
}

func (s *sessionRequests) Delete(ctx context.Context, key string) error {
	s.note("delete", key)
	return s.Bucket.Delete(ctx, key)
}

// putTranscriptObject puts a transcript object with the plain bytes plain, sealed with k, under session/ in b, and
// returns its key.
func putTranscriptObject(t *testing.T, b bucket.Bucket, k sealed.DataKey, plain []byte) string {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	object, err := sealed.SealRows(k, enc.EncodeAll(plain, nil))
	if err != nil {
		t.Fatal(err)
	}
	key := "session/" + sealed.Name(object)
	if err := b.Put(context.Background(), key, object); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSyncDeliversTheTranscripts(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	syncT(t, dir)
	objects := listKeys(t, b, "session/")
	if len(objects) != 1 {
		t.Fatalf("session/ holds %v after a sync, want one object", objects)
	}
	if line := lastTranscriptLine(t, dir); !strings.Contains(line, " put=1 ") {
		t.Errorf("the line of the transcript work is %q, want put=1", line)
	}
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); !reflect.DeepEqual(got, objects) {
		t.Errorf("session/ holds %v after a second sync, want %v", got, objects)
	}
	if line := lastTranscriptLine(t, dir); !strings.Contains(line, " got=0 put=0 deleted=0 ") {
		t.Errorf("the line of the second transcript work is %q, want nothing moved", line)
	}
}

func TestSyncArchivesBeforeItFetchesAndDelivers(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	writeDoc(t, dir, "fact", "fact\n")
	syncT(t, dir)
	lines := allSyncLogLines(t, dir)
	if len(lines) != 3 || !strings.Contains(lines[0], " put=1 bundles=") || !strings.Contains(lines[1], " archive transcripts=1 lines=1") ||
		!strings.Contains(lines[2], " transcripts got=0 put=1 ") {
		t.Errorf("sync.log holds %q, want the line of the rows, then of the archive, then of the transcripts", lines)
	}
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want the session that the pass of the same sync archived", got)
	}
}

func TestSyncLeavesASessionThatDoesNotRest(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing: the session changed less than 10 minutes ago", got)
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v, want the session", got)
	}
	restNow(t)
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v after the session rests, want one object", got)
	}
}

func TestSyncWithoutABucketSendsNoTranscript(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	restNow(t)
	shopSession(t, home, "Use small commits.")
	old := openBucket
	openBucket = func(c bucketConfig) (bucket.Bucket, error) {
		t.Error("a sync without a file of the bucket opened a bucket")
		return old(c)
	}
	t.Cleanup(func() { openBucket = old })
	syncT(t, dir)
	if got := archivedTexts(t, dir); !reflect.DeepEqual(got, []string{"Use small commits."}) {
		t.Errorf("the archive holds %v", got)
	}
	if lines := allSyncLogLines(t, dir); len(lines) != 1 || !strings.HasSuffix(lines[0], " archive transcripts=1 lines=1") {
		t.Errorf("sync.log holds %q, want only the line of the archive", lines)
	}
}

func TestAFailedTranscriptRequestKeepsThePassAndTheResult(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	var puts []string
	withBucket(t, &hookedBucket{Bucket: b, put: func(key string) error {
		if strings.HasPrefix(key, "session/") {
			puts = append(puts, key)
			return errors.New("the network is down")
		}
		return nil
	}})
	if out, err := runSync(t, dir); err != nil {
		t.Errorf("a sync whose transcript work failed returned %v, want the result of the rows\n%s", err, out)
	}
	if len(puts) != 1 {
		t.Errorf("the sync sent the puts %v, want one and no second attempt", puts)
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v, want the session", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; stopped deliver request") {
		t.Errorf("the line of the transcript work is %q, want the stop of the delivery", line)
	}
	withBucket(t, b)
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v after the next sync, want the transcript", got)
	}
}

func TestAStoppedRowSyncSendsNoTranscriptRequest(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, "Use small commits.")
	restNow(t)
	writeDoc(t, dir, "fact", "fact\n")
	s := &sessionRequests{Bucket: &hookedBucket{Bucket: folder, put: func(key string) error {
		if strings.HasPrefix(key, "live/") {
			return errors.New("the network is down")
		}
		return nil
	}}}
	withBucket(t, s)
	if _, err := runSync(t, dir); err == nil {
		t.Error("a sync whose row sync stopped returned no error")
	}
	if len(s.requests) != 0 {
		t.Errorf("the sync sent %v, want no request under session/", s.requests)
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v, want the session: the pass still runs", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; stopped rows request") {
		t.Errorf("the line of the transcript work is %q, want the stop of the rows", line)
	}
}

func TestAStoppedPassStartsNoDelivery(t *testing.T) {
	home, dir, _, b := transcriptStore(t, "Use small commits.")
	projects := filepath.Join(home, ".claude", "projects")
	writeT(t, projects, shopFolder+"/s0.jsonl", said("s0", "/work/shop", "An earlier session."))
	syncT(t, dir) // the pass archives both sessions, and neither rests yet
	if got := listKeys(t, b, "session/"); len(got) != 0 {
		t.Fatalf("session/ holds %v, want nothing yet", got)
	}
	// Both sessions change. The pass reads s0 first, and stops at it, so it never reads the change of s1.
	appendT(t, filepath.Join(projects, shopFolder, "s1.jsonl"), said("s1", "/work/shop", "A later line."))
	s0 := filepath.Join(projects, shopFolder, "s0.jsonl")
	appendT(t, s0, said("s0", "/work/shop", "More."))
	lockOut(t, s0)
	restNow(t)
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v after a pass that stopped, want nothing", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; stopped pass read") {
		t.Errorf("the line of the transcript work is %q, want the stop of the pass", line)
	}
	if err := os.Chmod(s0, 0o644); err != nil {
		t.Fatal(err)
	}
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 2 {
		t.Errorf("session/ holds %v after a pass that read every file, want both sessions", got)
	}
}

func TestABrokenCompressedFileDoesNotPreventTheDelivery(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	codex := t.TempDir()
	t.Setenv("CODEX_HOME", codex)
	writeT(t, codex, codexPath("z1")+".zst", "no zstd at all")
	syncT(t, dir)
	lines := allSyncLogLines(t, dir)
	if len(lines) != 3 || !strings.HasSuffix(lines[1], " archive stopped read") {
		t.Errorf("sync.log holds %q, want the stop of the archive with the class read", lines)
	}
	if line := lastTranscriptLine(t, dir); strings.Contains(line, "stopped") || !strings.Contains(line, " put=1 ") {
		t.Errorf("the line of the transcript work is %q, want the delivery of the session", line)
	}
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want the session", got)
	}
}

// heldLocks returns the locks of the sync and of the archive that another process holds now.
func heldLocks(t *testing.T, dir string) []string {
	t.Helper()
	var held []string
	for _, name := range []string{"sync.lock", "archive.lock"} {
		unlock, ok, err := lockStoreFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			held = append(held, name)
			continue
		}
		unlock()
	}
	return held
}

func TestTheTranscriptWorkHoldsBothLocks(t *testing.T) {
	home, dir, path, folder := transcriptStore(t, "Use small commits.")
	restNow(t)
	// Another machine delivered the same transcript, so the fetch gets an object.
	other := filepath.Join(t.TempDir(), "other")
	connectT(t, other, path)
	syncT(t, other)
	t.Setenv("MEMCORE_HOME", dir)
	shopSession(t, home, "Use small commits.")
	var checked []string
	check := func(kind, key string) error {
		if strings.HasPrefix(key, "session/") {
			checked = append(checked, kind)
			if held := heldLocks(t, dir); len(held) != 2 {
				t.Errorf("the %s of %s runs while the locks %v are held, want both", kind, key, held)
			}
		}
		return nil
	}
	withBucket(t, &hookedBucket{Bucket: folder,
		put:  func(key string) error { return check("put", key) },
		get:  func(key string) error { return check("get", key) },
		list: func(prefix string) error { return check("list", prefix) },
	})
	syncT(t, dir)
	shopSession(t, home, "Use small commits.", "Push.")
	syncT(t, dir)
	for _, kind := range []string{"list", "get", "put"} {
		if !slices.Contains(checked, kind) {
			t.Errorf("the transcript work sent the requests %v, want a %s", checked, kind)
		}
	}
}

func TestTheArchivePassRunsWithoutTheLockOfTheSync(t *testing.T) {
	_, dir, _, _ := transcriptStore(t, "Use small commits.")
	ran := false
	withSyncHook(t, func(point string) {
		if point != "pass" {
			return
		}
		ran = true
		if held := heldLocks(t, dir); !reflect.DeepEqual(held, []string{"archive.lock"}) {
			t.Errorf("the pass runs while the locks %v are held, want only archive.lock", held)
		}
	})
	syncT(t, dir)
	if !ran {
		t.Error("the pass did not run")
	}
}

// lockedWhileTheTranscriptWorkRuns runs command inside the first put under session/ of a sync of the store dir, and
// returns its error.
func lockedWhileTheTranscriptWorkRuns(t *testing.T, dir string, b bucket.Bucket, command func() error) error {
	t.Helper()
	var err error
	ran := false
	withBucket(t, &hookedBucket{Bucket: b, put: func(key string) error {
		if strings.HasPrefix(key, "session/") && !ran {
			ran = true
			err = command()
		}
		return nil
	}})
	syncT(t, dir)
	if !ran {
		t.Fatal("the sync put no transcript object")
	}
	return err
}

func TestInitFailsWhileTheTranscriptWorkRuns(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	err := lockedWhileTheTranscriptWorkRuns(t, dir, b, func() error {
		_, err := runStoreInit(t, dir, newFolderPath(t))
		return err
	})
	if !errors.Is(err, errLocked) {
		t.Errorf("init inside the transcript work returned %v, want errLocked", err)
	}
}

func TestJoinFailsWhileTheTranscriptWorkRuns(t *testing.T) {
	_, dir, folder, b := transcriptStore(t, "Use small commits.")
	restNow(t)
	err := lockedWhileTheTranscriptWorkRuns(t, dir, b, func() error {
		_, err := runJoin(t, dir, syncRoot.Text()+"\n", folder)
		return err
	})
	if !errors.Is(err, errLocked) {
		t.Errorf("join inside the transcript work returned %v, want errLocked", err)
	}
}

func TestTheTranscriptWorkDoesNotStartWhileALockIsHeld(t *testing.T) {
	for _, name := range []string{"sync.lock", "archive.lock"} {
		t.Run(name, func(t *testing.T) {
			_, dir, _, folder := transcriptStore(t, "Use small commits.")
			restNow(t)
			var unlock func()
			withSyncHook(t, func(point string) {
				if point != "transcripts" {
					return
				}
				// Another process takes the lock between the pass and the transcript work.
				var ok bool
				var err error
				if unlock, ok, err = lockStoreFile(dir, name); err != nil || !ok {
					t.Fatalf("lock %s: %v, %v", name, ok, err)
				}
			})
			s := &sessionRequests{Bucket: folder}
			withBucket(t, s)
			if out, err := runSync(t, dir); err != nil {
				t.Errorf("sync returned %v, want no error\n%s", err, out)
			}
			unlock()
			if len(s.requests) != 0 {
				t.Errorf("the sync sent %v while %s was held, want no request under session/", s.requests, name)
			}
			if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; stopped lock held") {
				t.Errorf("the line of the transcript work is %q, want the stop of the lock", line)
			}
			withSyncHook(t, nil)
			syncT(t, dir)
			if got := listKeys(t, folder, "session/"); len(got) != 1 {
				t.Errorf("session/ holds %v after the next sync, want the transcript", got)
			}
		})
	}
}

func TestAReconnectBetweenThePassAndTheTranscriptWorkUsesTheNewBucket(t *testing.T) {
	_, dir, _, old := transcriptStore(t, "Use small commits.")
	restNow(t)
	newFolder, b := syncFolder(t, syncKey(1, 0x31))
	withSyncHook(t, func(point string) {
		if point == "pass" {
			connectT(t, dir, newFolder) // a join while the pass runs, which holds no lock of the sync
		}
	})
	syncT(t, dir)
	if got := listKeys(t, old, "session/"); len(got) != 0 {
		t.Errorf("the old bucket holds %v, want no transcript", got)
	}
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("the new bucket holds %v, want the transcript", got)
	}
}

func TestSyncLogsTheTranscriptWork(t *testing.T) {
	_, dir, _, _ := transcriptStore(t, "Use small commits.")
	restNow(t)
	syncT(t, dir)
	syncT(t, dir)
	lines := transcriptLogLines(t, dir)
	want := []string{" transcripts got=0 put=1 deleted=0 removals=0 large=0 refused=0", " transcripts got=0 put=0 deleted=0 removals=0 large=0 refused=0"}
	if len(lines) != len(want) {
		t.Fatalf("sync.log holds the lines %q of the transcript work, want %d", lines, len(want))
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("the line %d of the transcript work is %q, want it to end with %q", i, lines[i], w)
		}
		if _, err := time.Parse(time.RFC3339, strings.Fields(lines[i])[0]); err != nil {
			t.Errorf("the line %d of the transcript work starts with no time: %q", i, lines[i])
		}
	}
}

func TestTheTranscriptLineHoldsNoKeyAndNoText(t *testing.T) {
	const marker = "zanzibarquokka"
	_, dir, _, b := transcriptStore(t, "The "+marker+" text.")
	restNow(t)
	k := syncKey(1, 0x21)
	putTranscriptObject(t, b, k, []byte("memcore transcript 1\n{\"key\":\"claude/"+marker+".jsonl\"}\n{\"agent\":\""+marker+"\"}\n{\"text\":\""+marker+"\"}\n"))
	out, err := runSync(t, dir)
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	line := lastTranscriptLine(t, dir)
	if !strings.Contains(line, " put=1 ") || !strings.Contains(line, "refused=1") {
		t.Errorf("the line of the transcript work is %q, want the put and the refused object", line)
	}
	text := out + strings.Join(allSyncLogLines(t, dir), "\n")
	for _, s := range []string{marker, shopKey, digest(shopFolder), "/work/shop"} {
		if strings.Contains(text, s) {
			t.Errorf("the print or sync.log holds %q:\n%s", s, text)
		}
	}
}

func TestSyncLogsARefusedTranscriptObject(t *testing.T) {
	_, dir, _, b := transcriptStore(t, "Use small commits.")
	k := syncKey(1, 0x21)
	bad := putTranscriptObject(t, b, k, []byte("memcore transcript 1\n{\"key\":\"a/b.jsonl\"}\n"))
	syncT(t, dir)
	line := lastTranscriptLine(t, dir)
	if !strings.Contains(line, " got=1 ") || !strings.Contains(line, " refused=1") || !strings.HasSuffix(line, "; refused "+bad+" rows") {
		t.Errorf("the line of the transcript work is %q, want the refused %s with the class rows", line, bad)
	}
	syncT(t, dir)
	if line := lastTranscriptLine(t, dir); !strings.HasSuffix(line, "; refused "+bad+" rows") {
		t.Errorf("the line of the next transcript work is %q, want the refused object again", line)
	}
}

func TestTheTranscriptWorkAppendsNoEvent(t *testing.T) {
	_, dir, _, _ := transcriptStore(t, "Use small commits.")
	restNow(t)
	writeDoc(t, dir, "fact", "fact\n")
	syncT(t, dir)
	// A command of the store logs an event. The sync of a moment ago keeps it from starting another.
	searchT(t, "commits")
	before := len(storeEvents(t, dir))
	syncT(t, dir)
	if lines := transcriptLogLines(t, dir); len(lines) != 2 || !strings.Contains(lines[0], " put=1 ") {
		t.Errorf("sync.log holds the lines %q of the transcript work, want two runs", lines)
	}
	events := storeEvents(t, dir)
	if len(events) != before {
		t.Errorf("the use log holds %d events after the sync, want %d", len(events), before)
	}
	for _, e := range events {
		if e.Command == "sync" {
			t.Errorf("the use log holds an event of sync: %+v", e)
		}
	}
}

func TestPurgeStillRefusesASession(t *testing.T) {
	dir := sqlEnv(t)
	archiveLines(t, dir, "Use small commits.")
	asked := ""
	_, err := runWith(t, Env{Dir: t.TempDir(), Confirm: answer(true, &asked)}, "purge", "session:s1")
	var ie *inputError
	if !errors.As(err, &ie) || !strings.Contains(err.Error(), "names a transcript") {
		t.Errorf("purge session:s1 returned %v, want its input error", err)
	}
	if asked != "" {
		t.Errorf("purge asked %q", asked)
	}
	if got := archivedTexts(t, dir); len(got) != 1 {
		t.Errorf("the archive holds %v after the refused purge, want the transcript", got)
	}
}

func TestALongFetchDeliversNoSessionThatWasActiveAtThePass(t *testing.T) {
	_, dir, _, folder := transcriptStore(t, "Use small commits.")
	old := transcriptRest
	transcriptRest = 300 * time.Millisecond
	t.Cleanup(func() { transcriptRest = old })
	// The session changed just before the pass, and the fetch takes longer than the rest.
	withBucket(t, &hookedBucket{Bucket: folder, list: func(prefix string) error {
		if prefix == "session/" {
			time.Sleep(500 * time.Millisecond)
		}
		return nil
	}})
	syncT(t, dir)
	if got := listKeys(t, folder, "session/"); len(got) != 0 {
		t.Errorf("session/ holds %v, want nothing: the session did not rest at the pass", got)
	}
}

func TestSyncMarksItsEndAfterTheTranscriptWork(t *testing.T) {
	_, dir, _, _ := transcriptStore(t, "Use small commits.")
	restNow(t)
	var reached time.Time
	withSyncHook(t, func(point string) {
		if point == "transcripts" {
			time.Sleep(20 * time.Millisecond)
			reached = time.Now()
		}
	})
	syncT(t, dir)
	info, err := os.Stat(filepath.Join(dir, "sync.ended"))
	if err != nil {
		t.Fatal(err)
	}
	if reached.IsZero() || info.ModTime().Before(reached) {
		t.Errorf("sync.ended has the time %v, want a time after the start of the transcript work at %v", info.ModTime(), reached)
	}
}

// storeContents returns the header and the lines of each transcript of the session s1 in the archive of the store
// dir as one text each, sorted, and their keys in the same order.
func storeContents(t *testing.T, dir string) ([]string, []string) {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts, err := a.Transcripts("s1")
	if err != nil {
		t.Fatal(err)
	}
	type pair struct{ content, key string }
	var pairs []pair
	for _, tr := range ts {
		lines, err := a.Lines(tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, pair{fmt.Sprintf("%+v %q", tr.Header, textsOf(lines)), tr.Key})
	}
	slices.SortFunc(pairs, func(x, y pair) int { return strings.Compare(x.content, y.content) })
	var cs, ks []string
	for _, p := range pairs {
		cs = append(cs, p.content)
		ks = append(ks, p.key)
	}
	return cs, ks
}

// shopContent returns the text of storeContents for a transcript of the shop with texts.
func shopContent(texts ...string) string {
	return fmt.Sprintf("%+v %q", shopHeader, texts)
}

// transcriptTree writes a folder in the layout of the transcripts branch, with a trimmed transcript of the shop
// under each key of files and their texts, and returns it.
func transcriptTree(t *testing.T, files map[string][]string) string {
	t.Helper()
	tree := t.TempDir()
	for key, texts := range files {
		writeT(t, tree, key, trimmedT(t, shopHeader, texts...))
	}
	return tree
}

// importInto imports the transcripts of tree into the store dir.
func importInto(t *testing.T, dir, tree string) {
	t.Helper()
	t.Setenv("MEMCORE_HOME", dir)
	importTranscriptsT(t, tree)
}

// shopVariant is the key of a variant of the session s1 of the shop, with a short hash of git.
var shopVariant = strings.TrimSuffix(shopKey, ".jsonl") + ".0a1b2c3d.jsonl"

func TestATranscriptReachesTheOtherMachine(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	restNow(t)
	shopSession(t, a.home, "Plant the tomatoes.", "Water the beans.")
	a.sync(t)
	b.sync(t)
	b.use(t)
	if out := searchT(t, "tomatoes"); !strings.Contains(out, "session:s1") || !strings.Contains(out, "Plant the tomatoes.") {
		t.Errorf("search on the second machine prints\n%s\nwant the line of the first machine", out)
	}
	if out := showT(t, "session:s1"); !strings.Contains(out, "Plant the tomatoes.") || !strings.Contains(out, "Water the beans.") {
		t.Errorf("show session:s1 on the second machine prints\n%s", out)
	}
}

func TestASecondSyncOfTwoMachinesMovesNoTranscript(t *testing.T) {
	a, b, _, folder := twoMachines(t)
	restNow(t)
	shopSession(t, a.home, "Plant the tomatoes.")
	shopSession(t, b.home, "Water the beans.")
	a.sync(t)
	b.sync(t)
	a.sync(t)
	s := &sessionRequests{Bucket: folder}
	withBucket(t, s)
	b.sync(t)
	a.sync(t)
	if want := []string{"list session/", "list session/"}; !reflect.DeepEqual(s.requests, want) {
		t.Errorf("the second syncs sent %v under session/, want %v", s.requests, want)
	}
	for _, dir := range []string{a.dir, b.dir} {
		if line := lastTranscriptLine(t, dir); !strings.Contains(line, " got=0 put=0 deleted=0 ") {
			t.Errorf("the line of the transcript work is %q, want nothing moved", line)
		}
	}
	want := []string{shopContent("Plant the tomatoes."), shopContent("Water the beans.")}
	slices.Sort(want)
	for _, dir := range []string{a.dir, b.dir} {
		if got, _ := storeContents(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("the archive of %s holds %v, want %v", dir, got, want)
		}
	}
}

func TestAGrownTranscriptReachesTheOtherMachine(t *testing.T) {
	a, b, _, folder := twoMachines(t)
	restNow(t)
	shopSession(t, a.home, "Plant the tomatoes.")
	a.sync(t)
	first := listKeys(t, folder, "session/")
	b.sync(t)
	shopSession(t, a.home, "Plant the tomatoes.", "Water the beans.")
	a.sync(t)
	if got := listKeys(t, folder, "session/"); len(got) != 2 {
		t.Fatalf("session/ holds %v after the growth, want the older and the newer object", got)
	}
	b.sync(t)
	want := []string{shopContent("Plant the tomatoes.", "Water the beans.")}
	if got, _ := storeContents(t, b.dir); !reflect.DeepEqual(got, want) {
		t.Errorf("the second machine holds %v, want %v", got, want)
	}
	a.sync(t)
	if got := listKeys(t, folder, "session/"); len(got) != 1 || got[0] == first[0] {
		t.Errorf("session/ holds %v after the next sync of the first machine, want only the newer object", got)
	}
	b.sync(t)
	if got, _ := storeContents(t, b.dir); !reflect.DeepEqual(got, want) {
		t.Errorf("after the delete, the second machine holds %v, want %v", got, want)
	}
}

func TestTwoMachinesWithTheSameImportHoldEachTranscriptOnce(t *testing.T) {
	a, b, _, folder := twoMachines(t)
	tree := transcriptTree(t, map[string][]string{shopKey: {"Plant the tomatoes.", "Water the beans."}})
	importInto(t, a.dir, tree)
	importInto(t, b.dir, tree)
	a.sync(t)
	b.sync(t)
	a.sync(t)
	want := []string{shopContent("Plant the tomatoes.", "Water the beans.")}
	for _, dir := range []string{a.dir, b.dir} {
		if got, keys := storeContents(t, dir); !reflect.DeepEqual(got, want) || keys[0] != shopKey {
			t.Errorf("the archive of %s holds %v under %v, want one transcript under %s", dir, got, keys, shopKey)
		}
	}
	// The second machine fetches the object of the first before its delivery, so it puts none.
	if got := listKeys(t, folder, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v, want the one object of the first machine", got)
	}
}

func TestTwoMachinesWithOtherVariantsHoldTheSameContents(t *testing.T) {
	a, b, _, _ := twoMachines(t)
	x, y := []string{"Plant the tomatoes.", "Water the beans."}, []string{"Plant the tomatoes.", "Pick the peas."}
	importInto(t, a.dir, transcriptTree(t, map[string][]string{shopKey: x, shopVariant: y}))
	importInto(t, b.dir, transcriptTree(t, map[string][]string{shopKey: y, shopVariant: x}))
	a.sync(t)
	b.sync(t)
	a.sync(t)
	want := []string{shopContent(x...), shopContent(y...)}
	slices.Sort(want)
	for _, dir := range []string{a.dir, b.dir} {
		if got, keys := storeContents(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("the archive of %s holds %v under %v, want %v", dir, got, keys, want)
		}
	}
	// The first machine grows x under its key.
	grown := append(slices.Clone(x), "Harvest.")
	importInto(t, a.dir, transcriptTree(t, map[string][]string{shopKey: grown}))
	a.sync(t)
	b.sync(t)
	a.sync(t)
	want = []string{shopContent(grown...), shopContent(y...)}
	slices.Sort(want)
	for _, dir := range []string{a.dir, b.dir} {
		if got, keys := storeContents(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("after the growth, the archive of %s holds %v under %v, want %v", dir, got, keys, want)
		}
	}
}

func TestTwoMachinesWithOtherImportsHoldTheSameContents(t *testing.T) {
	short, long := []string{"Plant the tomatoes."}, []string{"Plant the tomatoes.", "Water the beans."}
	other, longer := []string{"Plant the tomatoes.", "Pick the peas."}, []string{"Plant the tomatoes.", "Water the beans.", "Harvest."}
	want := []string{shopContent(longer...), shopContent(other...)}
	slices.Sort(want)
	for _, aFirst := range []bool{true, false} {
		a, b, _, _ := twoMachines(t)
		// Each machine holds a covered transcript of the family.
		// One import of a folder lets the archive absorb a covered transcript, so each key gets its own import.
		for _, key := range []string{shopKey, shopVariant} {
			files := map[string][]string{shopKey: short, shopVariant: long}
			importInto(t, a.dir, transcriptTree(t, map[string][]string{key: files[key]}))
		}
		feedface := strings.TrimSuffix(shopKey, ".jsonl") + ".feedface.jsonl"
		for _, key := range []string{shopKey, shopVariant, feedface} {
			files := map[string][]string{shopKey: other, shopVariant: short, feedface: longer}
			importInto(t, b.dir, transcriptTree(t, map[string][]string{key: files[key]}))
		}
		wantA := []string{shopContent(short...), shopContent(long...)}
		wantB := []string{shopContent(short...), shopContent(longer...), shopContent(other...)}
		slices.Sort(wantA)
		slices.Sort(wantB)
		if got, _ := storeContents(t, a.dir); !reflect.DeepEqual(got, wantA) {
			t.Fatalf("the first machine holds %v before the syncs, want %v", got, wantA)
		}
		if got, _ := storeContents(t, b.dir); !reflect.DeepEqual(got, wantB) {
			t.Fatalf("the second machine holds %v before the syncs, want %v", got, wantB)
		}
		order := []func(){func() { a.sync(t) }, func() { b.sync(t) }}
		if !aFirst {
			slices.Reverse(order)
		}
		for range 2 {
			for _, s := range order {
				s()
			}
		}
		for _, dir := range []string{a.dir, b.dir} {
			if got, keys := storeContents(t, dir); !reflect.DeepEqual(got, want) {
				t.Errorf("with the first machine first %v, the archive of %s holds %v under %v, want %v", aFirst, dir, got, keys, want)
			}
		}
	}
}

func TestARefilledBucketGetsEveryTranscript(t *testing.T) {
	home := newHome(t)
	dir := sqlEnv(t)
	folder := newFolderPath(t)
	initT(t, dir, folder)
	restNow(t)
	shopSession(t, home, "Plant the tomatoes.")
	syncT(t, dir)
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Fatalf("session/ holds %v, want the transcript", got)
	}
	// The bucket is lost, and the person fills an empty one.
	for _, key := range listKeys(t, b, "") {
		if err := b.Delete(context.Background(), key); err != nil {
			t.Fatal(err)
		}
	}
	initT(t, dir, folder)
	syncT(t, dir)
	if got := listKeys(t, b, "session/"); len(got) != 1 {
		t.Errorf("session/ holds %v after the refill and a sync, want the transcript again", got)
	}
	if line := lastTranscriptLine(t, dir); !strings.Contains(line, " put=1 ") {
		t.Errorf("the line of the transcript work is %q, want put=1", line)
	}
}

func TestJoinDeliversNoTranscriptThatTheBucketHolds(t *testing.T) {
	newHome(t)
	t.Setenv("MEMCORE_STORE", "sqlite")
	first, second := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "second")
	folder := newFolderPath(t)
	initT(t, first, folder)
	tree := transcriptTree(t, map[string][]string{shopKey: {"Plant the tomatoes.", "Water the beans."}, shopVariant: {"Pick the peas."}})
	importInto(t, first, tree)
	syncT(t, first)
	b, err := bucket.NewFolder(folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := listKeys(t, b, "session/"); len(got) != 2 {
		t.Fatalf("session/ holds %v, want the two transcripts", got)
	}
	// The second machine holds the same transcripts, and joins.
	importInto(t, second, tree)
	joinT(t, second, rootKeyOf(t, first).Text(), folder)
	if got, _ := storeContents(t, second); len(got) != 2 {
		t.Fatalf("the second machine holds %v before its sync, want the two transcripts", got)
	}
	s := &sessionRequests{Bucket: b}
	withBucket(t, s)
	syncT(t, second)
	gets := 0
	for _, r := range s.requests {
		if strings.HasPrefix(r, "put ") {
			t.Errorf("the sync after the join sent %s, want no put", r)
		}
		if strings.HasPrefix(r, "get ") {
			gets++
		}
	}
	if gets != 2 {
		t.Errorf("the sync after the join sent %v, want a get of each object", s.requests)
	}
	if got := listKeys(t, b, "session/"); len(got) != 2 {
		t.Errorf("session/ holds %v, want the two transcripts of the first machine", got)
	}
}
