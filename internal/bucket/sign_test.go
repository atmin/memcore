package bucket

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The examples of the page "Authenticating Requests: Using the Authorization Header (AWS Signature Version 4)",
// part "Examples: Signature Calculations":
// https://docs.aws.amazon.com/AmazonS3/latest/developerguide/sig-v4-header-based-auth.html
//
// The access key and the secret key are the published example pair of that page. No other file uses them.
var exampleConfig = Config{
	Region:    "us-east-1",
	Bucket:    "examplebucket",
	AccessKey: "AKIAIOSFODNN7EXAMPLE",
	SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
}

var exampleTime = time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestSignMatchesThePublishedExamples(t *testing.T) {
	cases := []struct {
		name          string
		method        string
		url           string
		headers       [][2]string
		body          string
		bodyHash      string // the published hash of the body
		path          string // the published canonical path
		query         string // the published canonical query
		signedHeaders string
		requestHash   string // the published hash of the canonical request
		signature     string
	}{
		{
			name:          "GET object",
			method:        "GET",
			url:           "https://examplebucket.s3.amazonaws.com/test.txt",
			headers:       [][2]string{{"Range", "bytes=0-9"}},
			bodyHash:      emptyHash,
			path:          "/test.txt",
			query:         "",
			signedHeaders: "host;range;x-amz-content-sha256;x-amz-date",
			requestHash:   "7344ae5b7ee6c3e7e6b0fe0640412a37625d1fbfff95c48bbb2dc43964946972",
			signature:     "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			name:   "PUT object",
			method: "PUT",
			url:    "https://examplebucket.s3.amazonaws.com/test$file.text",
			headers: [][2]string{
				{"Date", "Fri, 24 May 2013 00:00:00 GMT"},
				{"X-Amz-Storage-Class", "REDUCED_REDUNDANCY"},
			},
			body:          "Welcome to Amazon S3.",
			bodyHash:      "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
			path:          "/test%24file.text",
			query:         "",
			signedHeaders: "date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class",
			requestHash:   "9e0e90d9c76de8fa5b200d8c849cd5b8dc7a3be3951ddb7f6a76b4158342019d",
			signature:     "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
		},
		{
			name:          "GET lifecycle",
			method:        "GET",
			url:           "https://examplebucket.s3.amazonaws.com/?lifecycle",
			bodyHash:      emptyHash,
			path:          "/",
			query:         "lifecycle=",
			signedHeaders: "host;x-amz-content-sha256;x-amz-date",
			requestHash:   "9766c798316ff2757b517bc739a67f6213b4ab36dd5da2f94eaebf79c77395ca",
			signature:     "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543",
		},
		{
			name:          "GET list",
			method:        "GET",
			url:           "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J",
			bodyHash:      emptyHash,
			path:          "/",
			query:         "max-keys=2&prefix=J",
			signedHeaders: "host;x-amz-content-sha256;x-amz-date",
			requestHash:   "df57d21db20da04d7fa30298dd4488ba3a2b47ca3a489c74750e0f1e7df1b9b7",
			signature:     "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sha256Hex([]byte(c.body)); got != c.bodyHash {
				t.Fatalf("the hash of the body is %s, want %s", got, c.bodyHash)
			}
			req, err := http.NewRequest(c.method, c.url, strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range c.headers {
				req.Header.Set(h[0], h[1])
			}
			signature := sign(req, c.bodyHash, exampleConfig, exampleTime)

			canonical, signed := canonicalRequest(req, c.bodyHash)
			lines := strings.Split(canonical, "\n")
			if lines[1] != c.path || lines[2] != c.query {
				t.Errorf("the canonical path and query are %q and %q, want %q and %q", lines[1], lines[2], c.path, c.query)
			}
			if signed != c.signedHeaders {
				t.Errorf("the signed headers are %q, want %q", signed, c.signedHeaders)
			}
			if got := sha256Hex([]byte(canonical)); got != c.requestHash {
				t.Errorf("the hash of the canonical request is %s, want %s; the canonical request:\n%s", got, c.requestHash, canonical)
			}
			if signature != c.signature {
				t.Errorf("the signature is %s, want %s", signature, c.signature)
			}
			want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
				"SignedHeaders=" + c.signedHeaders + ",Signature=" + c.signature
			if got := req.Header.Get("Authorization"); got != want {
				t.Errorf("Authorization = %q, want %q", got, want)
			}
			if got := req.Header.Get("X-Amz-Date"); got != "20130524T000000Z" {
				t.Errorf("x-amz-date = %q, want 20130524T000000Z", got)
			}
			if got := req.Header.Get("X-Amz-Content-Sha256"); got != c.bodyHash {
				t.Errorf("x-amz-content-sha256 = %q, want %q", got, c.bodyHash)
			}
		})
	}
}

func TestSignKeepsTheSecretOutOfTheRequest(t *testing.T) {
	req, err := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/live/a", nil)
	if err != nil {
		t.Fatal(err)
	}
	sign(req, emptyHash, exampleConfig, exampleTime)
	if strings.Contains(req.URL.String(), exampleConfig.SecretKey) {
		t.Errorf("the URL %s holds the secret key", req.URL)
	}
	for name, values := range req.Header {
		for _, v := range values {
			if strings.Contains(v, exampleConfig.SecretKey) {
				t.Errorf("the header %s holds the secret key", name)
			}
		}
	}
}

func TestSignSortsTheEncodedNames(t *testing.T) {
	// The name { sorts after z, and its encoding %7B sorts before z.
	v := url.Values{"z": {"1"}, "{": {"2"}}
	if got, want := encodeQuery(v), "%7B=2&z=1"; got != want {
		t.Errorf("encodeQuery() = %q, want %q", got, want)
	}
}

func TestSignEncodesTheQuery(t *testing.T) {
	v := url.Values{
		"list-type":          {"2"},
		"prefix":             {"live/"},
		"continuation-token": {"1a+b/c=="},
	}
	want := "continuation-token=1a%2Bb%2Fc%3D%3D&list-type=2&prefix=live%2F"
	req, err := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.RawQuery = encodeQuery(v)
	sign(req, emptyHash, exampleConfig, exampleTime)
	canonical, _ := canonicalRequest(req, emptyHash)
	query := strings.Split(canonical, "\n")[2]
	if query != want {
		t.Errorf("the canonical query is %q, want %q", query, want)
	}
	if req.URL.RawQuery != want {
		t.Errorf("the sent query is %q, want %q", req.URL.RawQuery, want)
	}
}
