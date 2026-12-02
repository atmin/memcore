package bucket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	signAlgorithm = "AWS4-HMAC-SHA256"
	signService   = "s3"
)

// sign adds the headers x-amz-date, x-amz-content-sha256 and Authorization of Signature Version 4 to req. It
// signs every header that req holds at this moment, plus host. bodyHash is the SHA-256 of the body in hex. It
// returns the signature.
func sign(req *http.Request, bodyHash string, cfg Config, now time.Time) string {
	now = now.UTC()
	stamp := now.Format("20060102T150405Z")
	day := now.Format("20060102")
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", bodyHash)

	canonical, signed := canonicalRequest(req, bodyHash)
	scope := day + "/" + cfg.Region + "/" + signService + "/aws4_request"
	toSign := signAlgorithm + "\n" + stamp + "\n" + scope + "\n" + hashHex([]byte(canonical))

	key := hmacSHA256([]byte("AWS4"+cfg.SecretKey), day)
	key = hmacSHA256(key, cfg.Region)
	key = hmacSHA256(key, signService)
	key = hmacSHA256(key, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(key, toSign))

	req.Header.Set("Authorization", signAlgorithm+" Credential="+cfg.AccessKey+"/"+scope+
		",SignedHeaders="+signed+",Signature="+signature)
	return signature
}

// canonicalRequest returns the canonical request of req and its list of signed headers. It signs every header
// of req except Authorization, plus host.
func canonicalRequest(req *http.Request, bodyHash string) (canonical, signed string) {
	headers := map[string]string{}
	for name, values := range req.Header {
		name = strings.ToLower(name)
		if name == "authorization" {
			continue
		}
		trimmed := make([]string, len(values))
		for i, v := range values {
			trimmed[i] = strings.Join(strings.Fields(v), " ")
		}
		headers[name] = strings.Join(trimmed, ",")
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers["host"] = host

	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString(req.Method + "\n")
	b.WriteString(encodePath(req.URL.Path) + "\n")
	b.WriteString(canonicalQuery(req.URL.RawQuery) + "\n")
	for _, name := range names {
		b.WriteString(name + ":" + headers[name] + "\n")
	}
	signed = strings.Join(names, ";")
	b.WriteString("\n" + signed + "\n" + bodyHash)
	return b.String(), signed
}

// canonicalQuery parses a sent query, and encodes it again as encodeQuery does. A query that encodeQuery made
// comes back as the same text.
func canonicalQuery(raw string) string {
	v, err := url.ParseQuery(raw)
	if err != nil {
		// The query is not one that encodeQuery made. Sign it as it is, and the server refuses the signature.
		return raw
	}
	return encodeQuery(v)
}

// encodeQuery encodes each name and each value with encodeURI, also a /, and sorts the parameters by their
// encoded names, then by their encoded values. A request sends its query in this encoding.
func encodeQuery(v url.Values) string {
	var params []string
	for name, values := range v {
		for _, value := range values {
			params = append(params, encodeURI(name, true)+"="+encodeURI(value, true))
		}
	}
	slices.SortFunc(params, func(a, b string) int {
		an, av, _ := strings.Cut(a, "=")
		bn, bv, _ := strings.Cut(b, "=")
		if c := strings.Compare(an, bn); c != 0 {
			return c
		}
		return strings.Compare(av, bv)
	})
	return strings.Join(params, "&")
}

// encodePath keeps each / of a path, and encodes every other byte as encodeURI does.
func encodePath(path string) string {
	if path == "" {
		return "/"
	}
	return encodeURI(path, false)
}

// encodeURI encodes every byte outside A-Z, a-z, 0-9, -, _, . and ~ as %XX in upper case. It encodes a / only
// when encodeSlash is true.
func encodeURI(s string, encodeSlash bool) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9',
			c == '-', c == '_', c == '.', c == '~', c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&15])
		}
	}
	return b.String()
}

func hashHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
