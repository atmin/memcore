package wiki

import (
	"fmt"
	"net/url"
	"strings"
)

// Scheme is the scheme of the addresses of memcore. memcore:///<path> names a document or a folder of the store,
// and memcore://app/<path> names a page of memcore itself, under the reserved prefix.
const Scheme = "memcore"

// Address returns the HTTP path of an address, with its query and its fragment, as /dev/memcore/plans. It takes
// three forms of an address: a path as show takes it, a path with a leading slash, and an address of the scheme
// memcore. An empty address, memcore:/// and memcore://app give the root. The empty host of the scheme names the
// store, and app is its only other host: every other host is an error that names the address with three slashes.
func Address(addr string) (string, error) {
	if len(addr) < len(Scheme)+1 || !strings.EqualFold(addr[:len(Scheme)+1], Scheme+":") {
		if strings.Contains(addr, "://") {
			return "", fmt.Errorf("%s is no address of memcore: an address of memcore starts with %s://", addr, Scheme)
		}
		return escapePath(strings.TrimLeft(addr, "/")), nil
	}
	rest := addr[len(Scheme)+1:]
	if !strings.HasPrefix(rest, "//") {
		return "", fmt.Errorf("%s is no address of memcore: a document goes with three slashes, as %s:///%s", addr, Scheme, strings.TrimLeft(rest, "/"))
	}
	rest = rest[2:]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	host, tail := strings.ToLower(rest[:end]), rest[end:]
	if host != "" && host != "app" {
		return "", fmt.Errorf("%s names the host %s, and app is the only host of memcore: a document goes with three slashes, as %s:///%s", addr, rest[:end], Scheme, rest)
	}
	raw, extra := tail, ""
	if i := strings.IndexAny(tail, "?#"); i >= 0 {
		raw, extra = tail[:i], tail[i:]
	}
	p, err := url.PathUnescape(strings.TrimLeft(raw, "/"))
	if err != nil {
		return "", fmt.Errorf("%s holds a broken escape: %w", addr, err)
	}
	if host == "app" && p != "" {
		p = strings.TrimPrefix(Prefix, "/") + p
	}
	return escapePath(p) + extra, nil
}

// escapePath returns the path p of the store as an HTTP path, with a leading slash, and each part escaped.
func escapePath(p string) string {
	return (&url.URL{Path: "/" + p}).EscapedPath()
}
