package bucket

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// An S3 is a bucket of Amazon S3, or of a store that speaks its API. It sends each request once with RoundTrip
// of its transport: it follows no redirect, and it retries nothing. The context of a call carries its time limit.
type S3 struct {
	cfg       Config
	endpoint  *url.URL
	transport http.RoundTripper
}

// NewS3 returns a bucket for cfg. It refuses a config whose Prefix breaks the form of a prefix.
func NewS3(cfg Config) (*S3, error) {
	refuse := func(err error) (*S3, error) {
		return nil, (&S3{cfg: cfg}).fail(nil, 0, nil, fmt.Errorf("new S3 bucket: %w", err), nil)
	}
	if err := checkConfigPrefix(cfg.Prefix); err != nil {
		return refuse(err)
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return refuse(fmt.Errorf("the endpoint %q is not of the form https://<host>", cfg.Endpoint))
	}
	if err := checkBucketName(cfg.Bucket); err != nil {
		return refuse(err)
	}
	for _, f := range []struct{ name, value string }{
		{"region", cfg.Region}, {"access key", cfg.AccessKey}, {"secret key", cfg.SecretKey},
	} {
		if f.value == "" {
			return refuse(fmt.Errorf("the %s is empty", f.name))
		}
	}
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &S3{cfg: cfg, endpoint: &url.URL{Scheme: u.Scheme, Host: u.Host}, transport: transport}, nil
}

// checkBucketName checks a name of 3 to 63 characters of a-z, 0-9, . and -, so that it fits a host and a path.
func checkBucketName(name string) error {
	if len(name) < 3 || len(name) > 63 {
		return fmt.Errorf("the bucket name %q does not have 3 to 63 characters", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '-') {
			return fmt.Errorf("the bucket name %q holds a character outside a-z, 0-9, . and -", name)
		}
	}
	return nil
}

// A request is one request of S3, as its errors name it.
type request struct {
	op        string // such as "S3 GET live/a"
	method    string
	url       *url.URL
	body      []byte
	signature string // set by send
}

// newRequest makes a request for the object key, or for the bucket when key is empty. The Prefix of the config
// goes before key.
func (s *S3) newRequest(op, method, key string, query url.Values, body []byte) *request {
	path := "/"
	if key != "" {
		path += s.cfg.Prefix + key
	}
	u := &url.URL{Scheme: s.endpoint.Scheme, Host: s.endpoint.Host, Path: path}
	if s.cfg.PathStyle {
		u.Path = "/" + s.cfg.Bucket + path
	} else {
		u.Host = s.cfg.Bucket + "." + s.endpoint.Host
	}
	// A key, a prefix and a bucket name hold no byte that a path encodes, so the sent path is the canonical one.
	u.RawPath = encodePath(u.Path)
	if query != nil {
		u.RawQuery = encodeQuery(query)
	}
	return &request{op: "S3 " + op, method: method, url: u, body: body}
}

// send signs and sends r, and returns the status and the body of the answer. Every error comes from fail.
func (s *S3) send(ctx context.Context, r *request) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, r.method, r.url.String(), bytes.NewReader(r.body))
	if err != nil {
		return 0, nil, s.fail(r, 0, nil, err, nil)
	}
	if len(r.body) == 0 {
		req.Body = http.NoBody
		req.ContentLength = 0
	}
	r.signature = sign(req, hashHex(r.body), s.cfg, time.Now())
	resp, err := s.transport.RoundTrip(req)
	if err != nil {
		return 0, nil, s.fail(r, 0, nil, err, nil)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, s.fail(r, resp.StatusCode, nil, fmt.Errorf("read the answer: %w", err), nil)
	}
	return resp.StatusCode, body, nil
}

func ok(status int) bool { return status >= 200 && status <= 299 }

// errorAnswer is the XML of an error of S3.
type errorAnswer struct {
	XMLName xml.Name
	Code    string
	Message string
}

// errorCode returns the code of an error answer, or "" for a body that is no error of S3.
func errorCode(body []byte) (code, message string) {
	var e errorAnswer
	if xml.Unmarshal(body, &e) != nil || e.XMLName.Local != "Error" {
		return "", ""
	}
	return e.Code, e.Message
}

// fail makes every error of S3. It names the request, the status when an answer came, and the code and the
// message of the server when the answer holds them. A nil request is a refused input, such as a key, and cause
// says why. Before it formats, it replaces each occurrence of the secret key and of the signature of the request
// by [redacted]. The result wraps no error that holds the original text: it wraps only sentinel, or the error of
// the context.
func (s *S3) fail(r *request, status int, body []byte, cause, sentinel error) error {
	secrets := []string{s.cfg.SecretKey}
	text := ""
	if r != nil {
		secrets = append(secrets, r.signature)
		text = r.op
	}
	redact := func(text string) string {
		for _, secret := range secrets {
			if secret != "" {
				text = strings.ReplaceAll(text, secret, "[redacted]")
			}
		}
		return text
	}
	if status != 0 {
		text += fmt.Sprintf(": status %d %s", status, http.StatusText(status))
		if code, message := errorCode(body); code != "" {
			text += ", code " + redact(code)
			if message != "" {
				text += ": " + redact(message)
			}
		}
	}
	if cause != nil && text != "" {
		text += ": "
	}
	if cause != nil {
		text += redact(cause.Error())
	}
	text = redact(text)
	switch {
	case sentinel != nil:
		return fmt.Errorf("%s: %w", text, sentinel)
	case errors.Is(cause, context.Canceled):
		return fmt.Errorf("%s: %w", text, context.Canceled)
	case errors.Is(cause, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", text, context.DeadlineExceeded)
	}
	return errors.New(text)
}

// Put sends PUT of the object.
func (s *S3) Put(ctx context.Context, key string, body []byte) error {
	if err := checkKey(key); err != nil {
		return s.fail(nil, 0, nil, err, nil)
	}
	r := s.newRequest("PUT "+key, http.MethodPut, key, nil, body)
	status, answer, err := s.send(ctx, r)
	if err != nil {
		return err
	}
	if !ok(status) {
		return s.fail(r, status, answer, nil, nil)
	}
	return nil
}

// Get sends GET of the object. A 404 with the code NoSuchKey is ErrNotFound.
func (s *S3) Get(ctx context.Context, key string) ([]byte, error) {
	if err := checkKey(key); err != nil {
		return nil, s.fail(nil, 0, nil, err, nil)
	}
	r := s.newRequest("GET "+key, http.MethodGet, key, nil, nil)
	status, body, err := s.send(ctx, r)
	if err != nil {
		return nil, err
	}
	if ok(status) {
		return body, nil
	}
	if code, _ := errorCode(body); status == http.StatusNotFound && code == "NoSuchKey" {
		return nil, s.fail(r, status, body, nil, ErrNotFound)
	}
	return nil, s.fail(r, status, body, nil, nil)
}

// Delete sends DELETE of the object. A 404 is no error only with the code NoSuchKey.
func (s *S3) Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return s.fail(nil, 0, nil, err, nil)
	}
	r := s.newRequest("DELETE "+key, http.MethodDelete, key, nil, nil)
	status, body, err := s.send(ctx, r)
	if err != nil {
		return err
	}
	if ok(status) {
		return nil
	}
	if code, _ := errorCode(body); status == http.StatusNotFound && code == "NoSuchKey" {
		return nil
	}
	return s.fail(r, status, body, nil, nil)
}

// listPage is the XML of one page of a list.
type listPage struct {
	XMLName     xml.Name
	IsTruncated *bool
	Contents    []struct {
		Key  string
		Size int64
	}
	NextContinuationToken string
}

// List sends GET ?list-type=2 for prefix, and asks again with the continuation token while a page is truncated.
// It returns the keys without the Prefix of the config.
func (s *S3) List(ctx context.Context, prefix string) ([]Object, error) {
	if err := checkPrefix(prefix); err != nil {
		return nil, s.fail(nil, 0, nil, err, nil)
	}
	full := s.cfg.Prefix + prefix
	var objects []Object
	used := map[string]bool{}
	token := ""
	for page := 1; ; page++ {
		query := url.Values{"list-type": {"2"}}
		if full != "" {
			query.Set("prefix", full)
		}
		if token != "" {
			query.Set("continuation-token", token)
		}
		r := s.newRequest(fmt.Sprintf("GET the list of %q, page %d", prefix, page), http.MethodGet, "", query, nil)
		status, body, err := s.send(ctx, r)
		if err != nil {
			return nil, err
		}
		if !ok(status) {
			return nil, s.fail(r, status, body, nil, nil)
		}
		var p listPage
		if err := xml.Unmarshal(body, &p); err != nil {
			return nil, s.fail(r, 0, nil, fmt.Errorf("parse the answer: %w", err), nil)
		}
		if p.XMLName.Local != "ListBucketResult" {
			return nil, s.fail(r, 0, nil, fmt.Errorf("the answer has the root %s, not ListBucketResult", p.XMLName.Local), nil)
		}
		if p.IsTruncated == nil {
			return nil, s.fail(r, 0, nil, errors.New("the answer holds no IsTruncated"), nil)
		}
		for _, c := range p.Contents {
			key, found := strings.CutPrefix(c.Key, full)
			if found {
				key = prefix + key
			}
			if !found || checkKey(key) != nil {
				return nil, s.fail(r, 0, nil, fmt.Errorf("the answer holds the key %q, not of the form <folder>/<name> under the prefix", c.Key), nil)
			}
			objects = append(objects, Object{Key: key, Size: c.Size})
		}
		if !*p.IsTruncated {
			break
		}
		token = p.NextContinuationToken
		if token == "" {
			return nil, s.fail(r, 0, nil, errors.New("a truncated page holds no continuation token"), nil)
		}
		if used[token] {
			return nil, s.fail(r, 0, nil, errors.New("a truncated page repeats a continuation token"), nil)
		}
		used[token] = true
	}
	slices.SortFunc(objects, func(a, b Object) int { return strings.Compare(a.Key, b.Key) })
	return objects, nil
}

// KeepsVersions sends GET ?versioning. Without Status or with an empty one it returns false, with Enabled or
// Suspended true. Scaleway answers an empty Status for a bucket that never kept versions.
func (s *S3) KeepsVersions(ctx context.Context) (bool, error) {
	r := s.newRequest("GET the versioning state", http.MethodGet, "", url.Values{"versioning": {""}}, nil)
	status, body, err := s.send(ctx, r)
	if err != nil {
		return false, err
	}
	if !ok(status) {
		return false, s.fail(r, status, body, nil, nil)
	}
	var v struct {
		XMLName xml.Name
		Status  *string
	}
	if err := xml.Unmarshal(body, &v); err != nil {
		return false, s.fail(r, 0, nil, fmt.Errorf("parse the answer: %w", err), nil)
	}
	if v.XMLName.Local != "VersioningConfiguration" {
		return false, s.fail(r, 0, nil, fmt.Errorf("the answer has the root %s, not VersioningConfiguration", v.XMLName.Local), nil)
	}
	switch {
	case v.Status == nil, *v.Status == "":
		return false, nil
	case *v.Status == "Enabled", *v.Status == "Suspended":
		return true, nil
	}
	return false, s.fail(r, 0, nil, fmt.Errorf("the unknown versioning state %q", *v.Status), nil)
}
