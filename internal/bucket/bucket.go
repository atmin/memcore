// Package bucket gives the five requests of the sync on a bucket: put, get, list, delete, and one read of the
// versioning state. Folder keeps the objects in a local folder, and S3 in a bucket of Amazon S3 or a store that
// speaks its API.
package bucket

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// An Object is one entry of a list: a key and the size of its body in bytes.
type Object struct {
	Key  string
	Size int64
}

// A Bucket holds objects under keys. A key has two parts, a folder and a name, as live/<name>. Each part holds 1
// to 128 characters of a-z, 0-9, - and _. A prefix of List is empty, or one folder and a /.
type Bucket interface {
	// Put stores body under key, and replaces any object under it.
	Put(ctx context.Context, key string, body []byte) error
	// Get returns the body under key, or an error that matches ErrNotFound when no object has that key.
	Get(ctx context.Context, key string) ([]byte, error)
	// List returns every object whose key starts with prefix, sorted by key.
	List(ctx context.Context, prefix string) ([]Object, error)
	// Delete removes the object under key. A key without an object is no error.
	Delete(ctx context.Context, key string) error
	// KeepsVersions reports whether the bucket keeps the old bytes of a replaced or deleted object.
	KeepsVersions(ctx context.Context) (bool, error)
}

// ErrNotFound is the error of Get for a key without an object.
var ErrNotFound = errors.New("not found")

const (
	maxPart         = 128
	maxConfigPrefix = 512
)

// checkPart checks one part of a key: 1 to 128 characters of a-z, 0-9, - and _.
func checkPart(part string) error {
	if part == "" {
		return errors.New("an empty part")
	}
	if len(part) > maxPart {
		return fmt.Errorf("a part of %d characters, more than %d", len(part), maxPart)
	}
	return checkChars(part)
}

// checkChars checks that s holds only a-z, 0-9, - and _.
func checkChars(s string) error {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return fmt.Errorf("the character %q, outside a-z, 0-9, - and _", c)
		}
	}
	return nil
}

// checkKey checks that key has two parts, a folder and a name, joined by one /.
func checkKey(key string) error {
	folder, name, ok := strings.Cut(key, "/")
	if !ok {
		return fmt.Errorf("refuse the key %q: it has no /", key)
	}
	for _, part := range []string{folder, name} {
		if err := checkPart(part); err != nil {
			return fmt.Errorf("refuse the key %q: %w", key, err)
		}
	}
	return nil
}

// checkPrefix checks a prefix of List: empty, or one folder part and a /.
func checkPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	folder, ok := strings.CutSuffix(prefix, "/")
	if !ok {
		return fmt.Errorf("refuse the prefix %q: it does not end in /", prefix)
	}
	if err := checkPart(folder); err != nil {
		return fmt.Errorf("refuse the prefix %q: %w", prefix, err)
	}
	return nil
}

// checkConfigPrefix checks the prefix that a bucket puts before every key: empty, or parts that each end in /,
// with at most 512 bytes. So a key with its prefix stays within the 1,024 bytes of a key of S3.
func checkConfigPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	if len(prefix) > maxConfigPrefix {
		return fmt.Errorf("refuse the prefix of %d bytes: more than %d", len(prefix), maxConfigPrefix)
	}
	rest, ok := strings.CutSuffix(prefix, "/")
	if !ok {
		return fmt.Errorf("refuse the prefix %q: it does not end in /", prefix)
	}
	for part := range strings.SplitSeq(rest, "/") {
		if part == "" {
			return fmt.Errorf("refuse the prefix %q: an empty part", prefix)
		}
		if err := checkChars(part); err != nil {
			return fmt.Errorf("refuse the prefix %q: %w", prefix, err)
		}
	}
	return nil
}
