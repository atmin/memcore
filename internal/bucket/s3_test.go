package bucket_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/bucket/buckettest"
)

// The keys of these tests are made up. They are no keys of any account.
const (
	testBucket = "test-bucket"
	testRegion = "test-region-1"
	testAccess = "TESTACCESSKEY"
	testSecret = "test+secret/key=0123456789abcdefghijklmn"
)

// A testServer is a bucket of S3 in memory. It answers the five requests in the XML of S3, a list in pages of
// two keys, and it refuses a request whose signature differs from its own canonical request.
type testServer struct {
	*httptest.Server
	mu         sync.Mutex
	objects    map[string][]byte
	versioning string // the Status of the versioning state; empty for none
	lists      int    // the count of list requests
	refused    []string
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	s := &testServer{objects: map[string][]byte{}}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	t.Cleanup(func() {
		if len(s.refused) > 0 {
			t.Errorf("the test server refused %d requests: %v", len(s.refused), s.refused)
		}
	})
	return s
}

// config returns a config for the server. In host style, the transport sends every request to the server.
func (s *testServer) config(pathStyle bool) bucket.Config {
	cfg := bucket.Config{
		Region:    testRegion,
		Bucket:    testBucket,
		AccessKey: testAccess,
		SecretKey: testSecret,
		PathStyle: pathStyle,
	}
	if pathStyle {
		cfg.Endpoint = s.URL // the transport stays nil: http.DefaultTransport
		return cfg
	}
	cfg.Endpoint = "http://s3.test"
	addr := s.Listener.Addr().String()
	cfg.Transport = &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	return cfg
}

func (s *testServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkSignature(r, body); err != nil {
		s.refused = append(s.refused, r.Method+" "+r.URL.String()+": "+err.Error())
		writeError(w, http.StatusForbidden, "SignatureDoesNotMatch", err.Error())
		return
	}

	var rest string
	host, _, _ := strings.Cut(r.Host, ":")
	switch {
	case host == testBucket+".s3.test":
		rest = r.URL.Path
	case strings.HasPrefix(r.URL.Path, "/"+testBucket+"/"):
		rest = strings.TrimPrefix(r.URL.Path, "/"+testBucket)
	default:
		writeError(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	key := strings.TrimPrefix(rest, "/")
	q := r.URL.Query()

	switch {
	case key == "" && r.Method == http.MethodGet && q.Get("list-type") == "2":
		s.list(w, q)
	case key == "" && r.Method == http.MethodGet && q.Has("versioning"):
		status := ""
		if s.versioning != "" {
			status = "<Status>" + s.versioning + "</Status>"
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</VersioningConfiguration>`, status)
	case key == "":
		writeError(w, http.StatusBadRequest, "InvalidRequest", "unknown request of the bucket")
	case r.Method == http.MethodPut:
		s.objects[key] = body
	case r.Method == http.MethodGet:
		b, ok := s.objects[key]
		if !ok {
			writeError(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
			return
		}
		w.Write(b)
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method)
	}
}

// list answers a list in pages of two keys. A continuation token holds +, / and =, so the request must encode it.
func (s *testServer) list(w http.ResponseWriter, q url.Values) {
	s.lists++
	prefix := q.Get("prefix")
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	start := 0
	if token := q.Get("continuation-token"); token != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(token, "page+/="))
		if err != nil || n > len(keys) {
			writeError(w, http.StatusBadRequest, "InvalidArgument", "the continuation token is invalid")
			return
		}
		start = n
	}
	end := min(start+2, len(keys))
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	b.WriteString("<Name>" + testBucket + "</Name><Prefix>" + escape(prefix) + "</Prefix>")
	fmt.Fprintf(&b, "<KeyCount>%d</KeyCount><MaxKeys>2</MaxKeys>", end-start)
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated>", end < len(keys))
	for _, k := range keys[start:end] {
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>",
			escape(k), len(s.objects[k]))
	}
	if end < len(keys) {
		b.WriteString("<NextContinuationToken>" + escape("page+/="+strconv.Itoa(end)) + "</NextContinuationToken>")
	}
	b.WriteString("</ListBucketResult>")
	io.WriteString(w, b.String())
}

func escape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`,
		escape(code), escape(message))
}

// checkSignature builds the canonical request from what the server received, and compares the signature. It
// has its own code, apart from the signer of the package.
func checkSignature(r *http.Request, body []byte) error {
	auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ")
	if !ok {
		return errors.New("no Authorization of Signature Version 4")
	}
	fields := map[string]string{}
	for f := range strings.SplitSeq(auth, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(f), "=")
		fields[name] = value
	}
	stamp := r.Header.Get("X-Amz-Date")
	if len(stamp) != 16 {
		return fmt.Errorf("the x-amz-date %q", stamp)
	}
	scope := stamp[:8] + "/" + testRegion + "/s3/aws4_request"
	if fields["Credential"] != testAccess+"/"+scope {
		return fmt.Errorf("the credential %q", fields["Credential"])
	}
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	if r.Header.Get("X-Amz-Content-Sha256") != payload {
		return errors.New("the x-amz-content-sha256 differs from the hash of the body")
	}
	signed := strings.Split(fields["SignedHeaders"], ";")
	for _, need := range []string{"host", "x-amz-content-sha256", "x-amz-date"} {
		if !slices.Contains(signed, need) {
			return fmt.Errorf("the signed headers %v lack %s", signed, need)
		}
	}

	path := awsEscape(r.URL.Path, false)
	sentPath, sentQuery, _ := strings.Cut(r.RequestURI, "?")
	if sentPath != path {
		return fmt.Errorf("the sent path %q is not the canonical path %q", sentPath, path)
	}
	values, err := url.ParseQuery(sentQuery)
	if err != nil {
		return fmt.Errorf("the query %q: %w", sentQuery, err)
	}
	var params []string
	for name, vs := range values {
		for _, v := range vs {
			params = append(params, awsEscape(name, true)+"="+awsEscape(v, true))
		}
	}
	slices.Sort(params)
	query := strings.Join(params, "&")
	if sentQuery != query {
		return fmt.Errorf("the sent query %q is not the canonical query %q", sentQuery, query)
	}

	var c strings.Builder
	c.WriteString(r.Method + "\n" + path + "\n" + query + "\n")
	for _, name := range signed {
		value := strings.Join(r.Header.Values(name), ",")
		if name == "host" {
			value = r.Host
		}
		c.WriteString(name + ":" + strings.TrimSpace(value) + "\n")
	}
	c.WriteString("\n" + strings.Join(signed, ";") + "\n" + payload)
	hash := sha256.Sum256([]byte(c.String()))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])

	mac := func(key []byte, data string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(data))
		return m.Sum(nil)
	}
	key := mac([]byte("AWS4"+testSecret), stamp[:8])
	key = mac(key, testRegion)
	key = mac(key, "s3")
	key = mac(key, "aws4_request")
	want := hex.EncodeToString(mac(key, toSign))
	if !hmac.Equal([]byte(fields["Signature"]), []byte(want)) {
		return fmt.Errorf("the signature differs; the canonical request of the server:\n%s", c.String())
	}
	return nil
}

func awsEscape(s string, slash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			strings.IndexByte("-_.~", c) >= 0 || c == '/' && !slash {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func newS3(t *testing.T, cfg bucket.Config) *bucket.S3 {
	t.Helper()
	b, err := bucket.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestS3(t *testing.T) {
	for _, style := range []struct {
		name      string
		pathStyle bool
	}{{"path style", true}, {"host style", false}} {
		t.Run(style.name, func(t *testing.T) {
			s := newTestServer(t)
			b := newS3(t, s.config(style.pathStyle))
			buckettest.Run(t, b)
			keeps, err := b.KeepsVersions(t.Context())
			if err != nil || keeps {
				t.Errorf("KeepsVersions() = %v, %v, want false, nil", keeps, err)
			}
		})
	}
}

func TestS3ListFollowsThePages(t *testing.T) {
	s := newTestServer(t)
	b := newS3(t, s.config(true))
	ctx := t.Context()
	var want []bucket.Object
	for i, name := range []string{"e", "c", "a", "d", "b"} {
		if err := b.Put(ctx, "live/"+name, make([]byte, i)); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		want = append(want, bucket.Object{Key: "live/" + name, Size: int64([]int{2, 4, 1, 3, 0}[i])})
	}
	got, err := b.List(ctx, "live/")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("List() = %v, want %v", got, want)
	}
	if s.lists != 3 {
		t.Errorf("List() sent %d requests, want 3 pages of at most two keys", s.lists)
	}
}

// A roundTripper answers each request with a function, and counts the requests.
type roundTripper struct {
	mu     sync.Mutex
	calls  int
	answer func(r *http.Request, call int) (*http.Response, error)
}

func (rt *roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.calls++
	call := rt.calls
	rt.mu.Unlock()
	if r.Body != nil {
		r.Body.Close()
	}
	return rt.answer(r, call)
}

func response(r *http.Request, status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

// canned returns a bucket whose every request gets the answer of the function.
func canned(t *testing.T, answer func(r *http.Request, call int) (*http.Response, error)) (*bucket.S3, *roundTripper) {
	t.Helper()
	rt := &roundTripper{answer: answer}
	b := newS3(t, bucket.Config{
		Endpoint:  "https://s3.test",
		Region:    testRegion,
		Bucket:    testBucket,
		AccessKey: testAccess,
		SecretKey: testSecret,
		Transport: rt,
	})
	return b, rt
}

func cannedStatus(t *testing.T, status int, header http.Header, body string) (*bucket.S3, *roundTripper) {
	t.Helper()
	return canned(t, func(r *http.Request, _ int) (*http.Response, error) {
		return response(r, status, header, body), nil
	})
}

const listHead = `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`

func TestS3ListRefusesABrokenPaging(t *testing.T) {
	cases := []struct {
		name string
		page string
	}{
		{"a truncated page without a token",
			listHead + `<IsTruncated>true</IsTruncated><Contents><Key>live/a</Key><Size>1</Size></Contents></ListBucketResult>`},
		{"a repeated token",
			listHead + `<IsTruncated>true</IsTruncated><Contents><Key>live/a</Key><Size>1</Size></Contents>` +
				`<NextContinuationToken>same</NextContinuationToken></ListBucketResult>`},
		{"a 200 with the root Error",
			`<?xml version="1.0" encoding="UTF-8"?><Error><Code>InternalError</Code><Message>try again</Message></Error>`},
		{"an answer without IsTruncated",
			listHead + `<Contents><Key>live/a</Key><Size>1</Size></Contents></ListBucketResult>`},
		{"a key of another form",
			listHead + `<IsTruncated>false</IsTruncated><Contents><Key>live/a/b</Key><Size>1</Size></Contents></ListBucketResult>`},
		{"a key outside the prefix",
			listHead + `<IsTruncated>false</IsTruncated><Contents><Key>other/a</Key><Size>1</Size></Contents></ListBucketResult>`},
		{"an answer that is no XML", `<html><body>a list</body></html>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, rt := cannedStatus(t, http.StatusOK, nil, c.page)
			objects, err := b.List(t.Context(), "live/")
			if err == nil {
				t.Fatalf("List() = %v, want an error", objects)
			}
			if rt.calls > 2 {
				t.Errorf("List() sent %d requests, want at most 2", rt.calls)
			}
		})
	}
}

func TestS3KeepsVersions(t *testing.T) {
	const head = `<?xml version="1.0" encoding="UTF-8"?>`
	cases := []struct {
		name  string
		body  string
		keeps bool
		fails bool
	}{
		{"Enabled", head + `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>Enabled</Status></VersioningConfiguration>`, true, false},
		{"Suspended", head + `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>Suspended</Status></VersioningConfiguration>`, true, false},
		{"no status", head + `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`, false, false},
		{"an empty status, as Scaleway answers", head + "\n<VersioningConfiguration><Status></Status></VersioningConfiguration>", false, false},
		{"another root element", head + `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`, false, true},
		{"an unknown status", head + `<VersioningConfiguration><Status>Paused</Status></VersioningConfiguration>`, false, true},
		{"an answer that is no XML", `versioning is off`, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var query string
			b, _ := canned(t, func(r *http.Request, _ int) (*http.Response, error) {
				query = r.URL.RawQuery
				return response(r, http.StatusOK, nil, c.body), nil
			})
			keeps, err := b.KeepsVersions(t.Context())
			if c.fails {
				if err == nil {
					t.Errorf("KeepsVersions() = %v, want an error", keeps)
				}
				return
			}
			if err != nil || keeps != c.keeps {
				t.Errorf("KeepsVersions() = %v, %v, want %v, nil", keeps, err, c.keeps)
			}
			if query != "versioning=" {
				t.Errorf("the query is %q, want versioning=", query)
			}
		})
	}
}

func TestS3NamesAFailedRequest(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{"a 403 with a code", http.StatusForbidden,
			`<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`,
			[]string{"GET", "live/a", "403", "AccessDenied"}},
		{"a 500 with an empty body", http.StatusInternalServerError, "", []string{"GET", "live/a", "500"}},
		{"a 500 with HTML", http.StatusInternalServerError, "<html><body><h1>Internal Error</h1></body></html>",
			[]string{"GET", "live/a", "500"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, _ := cannedStatus(t, c.status, nil, c.body)
			_, err := b.Get(t.Context(), "live/a")
			if err == nil {
				t.Fatal("Get() passed, want an error")
			}
			if errors.Is(err, bucket.ErrNotFound) {
				t.Errorf("Get() = %v, want an error that is not ErrNotFound", err)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("Get() = %q, want it to name %q", err, w)
				}
			}
		})
	}
}

func TestS3DeleteOfAMissingBucketFails(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"NoSuchBucket", `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message></Error>`},
		{"no XML", "404 page not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, _ := cannedStatus(t, http.StatusNotFound, nil, c.body)
			if err := b.Delete(t.Context(), "live/a"); err == nil || !strings.Contains(err.Error(), "404") {
				t.Errorf("Delete() = %v, want an error that names 404", err)
			}
			if _, err := b.Get(t.Context(), "live/a"); err == nil || errors.Is(err, bucket.ErrNotFound) {
				t.Errorf("Get() = %v, want an error that is not ErrNotFound", err)
			}
		})
	}
}

func TestS3FollowsNoRedirect(t *testing.T) {
	for _, location := range []string{"https://elsewhere.test/live/a", "http://[::1"} {
		t.Run(location, func(t *testing.T) {
			b, rt := cannedStatus(t, http.StatusTemporaryRedirect, http.Header{"Location": {location}}, "")
			_, err := b.Get(t.Context(), "live/a")
			if err == nil || !strings.Contains(err.Error(), "307") {
				t.Errorf("Get() = %v, want an error that names 307", err)
			}
			if rt.calls != 1 {
				t.Errorf("Get() sent %d requests, want 1", rt.calls)
			}
		})
	}
}

func TestS3ErrorHoldsNoSecret(t *testing.T) {
	signatureOf := func(r *http.Request) string {
		_, sig, _ := strings.Cut(r.Header.Get("Authorization"), "Signature=")
		return sig
	}
	var signature string
	cases := []struct {
		name   string
		answer func(r *http.Request, call int) (*http.Response, error)
	}{
		{"a transport error", func(r *http.Request, _ int) (*http.Response, error) {
			signature = signatureOf(r)
			return nil, fmt.Errorf("dial failed with the secret %s and the signature %s", testSecret, signature)
		}},
		{"a server answer", func(r *http.Request, _ int) (*http.Response, error) {
			signature = signatureOf(r)
			body := `<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + escape(testSecret) + `</Code><Message>` +
				"the signature " + signature + `</Message><StringToSign>` + signature + `</StringToSign></Error>`
			return response(r, http.StatusForbidden, nil, body), nil
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, _ := canned(t, c.answer)
			_, err := b.Get(t.Context(), "live/a")
			if err == nil {
				t.Fatal("Get() passed, want an error")
			}
			if signature == "" {
				t.Fatal("the request held no signature")
			}
			text := err.Error()
			if strings.Contains(text, testSecret) || strings.Contains(text, signature) {
				t.Errorf("the error holds the secret key or the signature: %s", text)
			}
			if !strings.Contains(text, "[redacted]") {
				t.Errorf("Get() = %q, want [redacted] in place of the secret", text)
			}
		})
	}

	t.Run("a refused key or prefix", func(t *testing.T) {
		b, rt := cannedStatus(t, http.StatusOK, nil, "")
		ctx := t.Context()
		key := "live/" + testSecret
		var errs []error
		errs = append(errs, b.Put(ctx, key, nil))
		_, err := b.Get(ctx, key)
		errs = append(errs, err, b.Delete(ctx, key))
		_, err = b.List(ctx, testSecret+"/")
		errs = append(errs, err)
		for i, err := range errs {
			if err == nil || strings.Contains(err.Error(), testSecret) {
				t.Errorf("method %d = %v, want an error without the secret key", i, err)
			}
		}
		if rt.calls != 0 {
			t.Errorf("the bucket sent %d requests, want none", rt.calls)
		}
	})

	t.Run("a refused config", func(t *testing.T) {
		good := bucket.Config{
			Endpoint: "https://s3.test", Region: testRegion, Bucket: testBucket,
			AccessKey: testAccess, SecretKey: testSecret,
		}
		for _, change := range []func(*bucket.Config){
			func(c *bucket.Config) { c.Prefix = testSecret + "/" },
			func(c *bucket.Config) { c.Endpoint = "https://" + testSecret },
			func(c *bucket.Config) { c.Bucket = testSecret },
		} {
			cfg := good
			change(&cfg)
			_, err := bucket.NewS3(cfg)
			if err == nil || strings.Contains(err.Error(), testSecret) {
				t.Errorf("NewS3() = %v, want an error without the secret key", err)
			}
		}
	})
}

func TestS3RefusesABadKeyWithoutARequest(t *testing.T) {
	b, rt := cannedStatus(t, http.StatusOK, nil, "")
	ctx := t.Context()
	for _, key := range []string{"", "live", "../a", "live/../a", "live/a/b", "Live/a", "/live/a", "live/a b"} {
		if err := b.Put(ctx, key, []byte("x")); err == nil {
			t.Errorf("Put(%q) passed, want an error", key)
		}
		if _, err := b.Get(ctx, key); err == nil {
			t.Errorf("Get(%q) passed, want an error", key)
		}
		if err := b.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) passed, want an error", key)
		}
	}
	for _, prefix := range []string{"live", "../", "live/a/", "/", "Live/"} {
		if _, err := b.List(ctx, prefix); err == nil {
			t.Errorf("List(%q) passed, want an error", prefix)
		}
	}
	if rt.calls != 0 {
		t.Errorf("the bucket sent %d requests, want none", rt.calls)
	}
}

func TestS3PutsThePrefixBeforeEachKey(t *testing.T) {
	s := newTestServer(t)
	s.objects["other/a"] = []byte("outside the prefix")
	cfg := s.config(false)
	cfg.Prefix = "memcore/check-1/"
	b := newS3(t, cfg)
	ctx := t.Context()
	if err := b.Put(ctx, "live/a", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.objects["memcore/check-1/live/a"]; !ok {
		t.Errorf("the server holds %v, want the key memcore/check-1/live/a", slices.Sorted(maps.Keys(s.objects)))
	}
	if got, err := b.Get(ctx, "live/a"); err != nil || string(got) != "abc" {
		t.Errorf("Get() = %q, %v, want abc", got, err)
	}
	want := []bucket.Object{{Key: "live/a", Size: 3}}
	for _, prefix := range []string{"", "live/"} {
		if got, err := b.List(ctx, prefix); err != nil || !slices.Equal(got, want) {
			t.Errorf("List(%q) = %v, %v, want %v", prefix, got, err, want)
		}
	}
	if err := b.Delete(ctx, "live/a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.objects["memcore/check-1/live/a"]; ok {
		t.Error("Delete() left the object")
	}
	if _, ok := s.objects["other/a"]; !ok {
		t.Error("an object outside the prefix is gone")
	}
}

func TestNewS3RefusesABadPrefix(t *testing.T) {
	cfg := bucket.Config{
		Endpoint:  "https://s3.test",
		Region:    testRegion,
		Bucket:    testBucket,
		AccessKey: testAccess,
		SecretKey: testSecret,
	}
	for _, c := range []struct {
		prefix string
		ok     bool
	}{
		{"", true},
		{"memcore/", true},
		{"a/b/", true},
		{"memcore", false},
		{"/memcore/", false},
		{"Memcore/", false},
		{"a//", false},
		{"../", false},
		{strings.Repeat("a/", 257), false},
	} {
		cfg.Prefix = c.prefix
		_, err := bucket.NewS3(cfg)
		if c.ok && err != nil {
			t.Errorf("NewS3(prefix %q) = %v, want no error", c.prefix, err)
		}
		if !c.ok && err == nil {
			t.Errorf("NewS3(prefix %q) passed, want an error", c.prefix)
		}
	}
}
