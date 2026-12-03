package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/atmin/memcore/internal/bucket"
)

// bucketFile is the file of the bucket in the folder of the store. It holds the secret key of an S3 bucket, so it
// has the mode 0600.
const bucketFile = "bucket.json"

// maxBucketFile is the most bytes that readBucketFile reads.
const maxBucketFile = 64 << 10

// bucketConfig is the content of the file of the bucket: either Folder, the absolute path of a folder, or the
// fields of an S3 bucket, as bucket.Config names them.
type bucketConfig struct {
	Folder    string `json:"folder,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// check refuses a config that names no bucket, or a folder and an S3 bucket at once. Its errors hold no value of
// a field.
func (c bucketConfig) check() error {
	s3 := c.Endpoint != "" || c.Region != "" || c.Bucket != "" || c.Prefix != "" || c.AccessKey != "" || c.SecretKey != "" || c.PathStyle
	switch {
	case c.Folder != "" && s3:
		return errors.New("it names a folder and an S3 bucket")
	case c.Folder != "" && !filepath.IsAbs(c.Folder):
		return errors.New("its folder is not an absolute path")
	case c.Folder == "" && c.Endpoint == "":
		return errors.New("it names no folder and no endpoint")
	}
	return nil
}

// writeBucketFile writes c to the file of the bucket in dir, with the mode 0600. It writes a temporary file first,
// syncs it, renames it, and syncs the folder.
func writeBucketFile(dir string, c bucketConfig) error {
	if err := c.check(); err != nil {
		return fmt.Errorf("write the file of the bucket: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("write the file of the bucket: %w", err)
	}
	if err := writePrivateFile(dir, bucketFile, append(b, '\n')); err != nil {
		return fmt.Errorf("write the file of the bucket: %w", err)
	}
	return nil
}

// writePrivateFile writes data to the file name in dir, with the mode 0600, through a temporary file that it syncs
// and renames. Then it syncs the folder.
func writePrivateFile(dir, name string, data []byte) (err error) {
	// CreateTemp creates the file with the mode 0600.
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	tmp, done := f.Name(), false
	defer func() {
		if !done {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	done = true
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync the folder: %w", err)
	}
	return nil
}

// readBucketFile reads the file of the bucket in dir. A missing file is an error that matches fs.ErrNotExist. It
// refuses a file that another user can read or write, and its errors never hold a part of the content.
func readBucketFile(dir string) (bucketConfig, error) {
	path := filepath.Join(dir, bucketFile)
	c, err := readBucketConfig(path)
	if err != nil {
		return bucketConfig{}, fmt.Errorf("read the file of the bucket %s: %w", path, err)
	}
	return c, nil
}

func readBucketConfig(path string) (bucketConfig, error) {
	// The mode and the content come from one open file, so a file that changes between them cannot pass.
	f, err := os.Open(path)
	if err != nil {
		return bucketConfig{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return bucketConfig{}, err
	}
	if !info.Mode().IsRegular() {
		return bucketConfig{}, errors.New("the file is no regular file")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return bucketConfig{}, fmt.Errorf("another user can use the file of the mode %04o; set the mode 0600", perm)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBucketFile+1))
	if err != nil {
		return bucketConfig{}, err
	}
	defer clear(b)
	if len(b) > maxBucketFile {
		return bucketConfig{}, fmt.Errorf("the file has more than %d bytes", maxBucketFile)
	}
	var c bucketConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		// The error of the decoder can quote the content, so it is left out.
		return bucketConfig{}, errors.New("the file is no JSON object of a bucket")
	}
	if err := c.check(); err != nil {
		return bucketConfig{}, err
	}
	return c, nil
}

// s3Transport sends the requests of an S3 bucket; nil means http.DefaultTransport. Tests replace it.
var s3Transport http.RoundTripper

// openBucket returns the bucket that c names. It refuses a folder that does not exist, and creates none. Tests
// replace it.
var openBucket = func(c bucketConfig) (bucket.Bucket, error) {
	if c.Folder != "" {
		info, err := os.Stat(c.Folder)
		if err != nil {
			return nil, fmt.Errorf("open the bucket folder: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("open the bucket folder %s: it is no folder", c.Folder)
		}
		return bucket.NewFolder(c.Folder)
	}
	return bucket.NewS3(bucket.Config{
		Endpoint:  c.Endpoint,
		Region:    c.Region,
		Bucket:    c.Bucket,
		Prefix:    c.Prefix,
		AccessKey: c.AccessKey,
		SecretKey: c.SecretKey,
		PathStyle: c.PathStyle,
		Transport: s3Transport,
	})
}
