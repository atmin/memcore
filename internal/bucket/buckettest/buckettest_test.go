package buckettest

import (
	"context"
	"strings"
	"testing"

	"github.com/atmin/memcore/internal/bucket"
)

// lossy loses every put, and reports success.
type lossy struct {
	bucket.Bucket
}

func (lossy) Put(context.Context, string, []byte) error { return nil }

func TestCheckNamesAFailedCase(t *testing.T) {
	f, err := bucket.NewFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = Check(context.Background(), lossy{f})
	if err == nil {
		t.Fatal("Check of a bucket that loses a put passed")
	}
	if !strings.Contains(err.Error(), "put then get") {
		t.Errorf("Check() = %q, want the name of the case %q", err, "put then get")
	}
}
