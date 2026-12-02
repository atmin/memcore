// Package buckettest holds one suite of cases that every implementation of bucket.Bucket must pass.
package buckettest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
)

// A suiteCase is one case of the suite. Its name appears in the error of a failure.
type suiteCase struct {
	name string
	run  func(ctx context.Context, b bucket.Bucket) error
	keys []string // the keys that the case may write, deleted after it
}

var cases = []suiteCase{
	{"list of an empty bucket", listEmpty, nil},
	{"get of a missing key", getMissing, nil},
	{"put then get", putThenGet, []string{"suite/put"}},
	{"a second put of the same key", putTwice, []string{"suite/twice"}},
	{"list of a prefix", listPrefix, []string{"list/c", "list/a", "list/b", "other/a"}},
	{"delete", deleteKey, []string{"suite/delete"}},
	{"delete of a missing key", deleteMissing, nil},
	{"an object of 0 bytes", emptyObject, []string{"suite/empty"}},
	{"an object of 1 MB", largeObject, []string{"suite/large"}},
}

// Check runs every case of the suite against b, and returns the first failure with the name of its case.
// The bucket must hold no object when Check starts. Each case deletes the keys that it wrote.
func Check(ctx context.Context, b bucket.Bucket) error {
	for _, c := range cases {
		err := c.run(ctx, b)
		for _, key := range c.keys {
			if derr := b.Delete(ctx, key); derr != nil && err == nil {
				err = fmt.Errorf("delete %s after the case: %w", key, derr)
			}
		}
		if err != nil {
			return fmt.Errorf("case %q: %w", c.name, err)
		}
	}
	return nil
}

// Run runs Check for a test, and fails the test at the first failed case.
func Run(t *testing.T, b bucket.Bucket) {
	t.Helper()
	if err := Check(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

func listEmpty(ctx context.Context, b bucket.Bucket) error {
	objects, err := b.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if len(objects) != 0 {
		return fmt.Errorf("list = %v, want no object", objects)
	}
	return nil
}

func getMissing(ctx context.Context, b bucket.Bucket) error {
	body, err := b.Get(ctx, "suite/missing")
	if !errors.Is(err, bucket.ErrNotFound) {
		return fmt.Errorf("get = %q, %v, want an error that matches ErrNotFound", body, err)
	}
	return nil
}

func putGet(ctx context.Context, b bucket.Bucket, key string, body []byte) error {
	if err := b.Put(ctx, key, body); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	got, err := b.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("get %s: %w", key, err)
	}
	if !bytes.Equal(got, body) {
		return fmt.Errorf("get %s = %d bytes, want the %d bytes of the put", key, len(got), len(body))
	}
	return nil
}

func putThenGet(ctx context.Context, b bucket.Bucket) error {
	return putGet(ctx, b, "suite/put", []byte("the body of a put"))
}

func putTwice(ctx context.Context, b bucket.Bucket) error {
	if err := putGet(ctx, b, "suite/twice", []byte("the first and longer body")); err != nil {
		return err
	}
	return putGet(ctx, b, "suite/twice", []byte("second"))
}

func listPrefix(ctx context.Context, b bucket.Bucket) error {
	for _, o := range []struct {
		key  string
		size int
	}{{"list/c", 3}, {"list/a", 1}, {"list/b", 2}, {"other/a", 4}} {
		if err := b.Put(ctx, o.key, bytes.Repeat([]byte("x"), o.size)); err != nil {
			return fmt.Errorf("put %s: %w", o.key, err)
		}
	}
	want := []bucket.Object{{Key: "list/a", Size: 1}, {Key: "list/b", Size: 2}, {Key: "list/c", Size: 3}}
	got, err := b.List(ctx, "list/")
	if err != nil {
		return fmt.Errorf("list list/: %w", err)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("list list/ = %v, want %v", got, want)
	}
	want = append(want, bucket.Object{Key: "other/a", Size: 4})
	got, err = b.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list of every key: %w", err)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("list of every key = %v, want %v", got, want)
	}
	return nil
}

func deleteKey(ctx context.Context, b bucket.Bucket) error {
	if err := b.Put(ctx, "suite/delete", []byte("gone soon")); err != nil {
		return fmt.Errorf("put: %w", err)
	}
	if err := b.Delete(ctx, "suite/delete"); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	if body, err := b.Get(ctx, "suite/delete"); !errors.Is(err, bucket.ErrNotFound) {
		return fmt.Errorf("get after the delete = %q, %v, want an error that matches ErrNotFound", body, err)
	}
	objects, err := b.List(ctx, "suite/")
	if err != nil {
		return fmt.Errorf("list after the delete: %w", err)
	}
	if len(objects) != 0 {
		return fmt.Errorf("list after the delete = %v, want no object", objects)
	}
	return nil
}

func deleteMissing(ctx context.Context, b bucket.Bucket) error {
	if err := b.Delete(ctx, "suite/never"); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

func emptyObject(ctx context.Context, b bucket.Bucket) error {
	if err := putGet(ctx, b, "suite/empty", []byte{}); err != nil {
		return err
	}
	return checkSize(ctx, b, "suite/empty", 0)
}

func largeObject(ctx context.Context, b bucket.Bucket) error {
	body := make([]byte, 1<<20)
	for i := range body {
		body[i] = byte(i * 7)
	}
	if err := putGet(ctx, b, "suite/large", body); err != nil {
		return err
	}
	return checkSize(ctx, b, "suite/large", 1<<20)
}

func checkSize(ctx context.Context, b bucket.Bucket, key string, size int64) error {
	objects, err := b.List(ctx, "suite/")
	if err != nil {
		return fmt.Errorf("list suite/: %w", err)
	}
	want := []bucket.Object{{Key: key, Size: size}}
	if !slices.Equal(objects, want) {
		return fmt.Errorf("list suite/ = %v, want %v", objects, want)
	}
	return nil
}
