// Command bucket-check runs the suite of the package bucket against a real S3 bucket. It is the check of the
// bucket client with a real store, which no test can make.
//
// The check reads the config of the bucket from these environment variables:
//
//	MEMCORE_CHECK_ENDPOINT    the endpoint, such as https://s3.<region>.amazonaws.com
//	MEMCORE_CHECK_REGION      the region of the bucket
//	MEMCORE_CHECK_BUCKET      the name of the bucket
//	MEMCORE_CHECK_ACCESS_KEY  the access key
//	MEMCORE_CHECK_SECRET_KEY  the secret key
//	MEMCORE_CHECK_PATH_STYLE  optional: true for <endpoint>/<bucket>/<key>; the default is <bucket>.<host>/<key>
//	MEMCORE_CHECK_PREFIX      optional: a prefix that ends in /, before the prefix of the check
//
// First it reads the versioning state, and stops for a bucket that keeps versions, because a delete would leave
// the test objects there. Then it writes, reads, lists and deletes test objects under a new random prefix,
// bucket-check-<random>/, deletes every object under that prefix, and prints the versioning state. It touches no
// object outside that prefix. Use a bucket that holds nothing of value, with a key that may write only there:
//
//	MEMCORE_CHECK_ENDPOINT=... MEMCORE_CHECK_REGION=... MEMCORE_CHECK_BUCKET=... \
//	MEMCORE_CHECK_ACCESS_KEY=... MEMCORE_CHECK_SECRET_KEY=... go run ./scripts/bucket-check
//
// No test runs this command, and memcore never calls it.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/atmin/memcore/internal/bucket"
	"github.com/atmin/memcore/internal/bucket/buckettest"
)

func main() {
	cfg, missing := readConfig(os.Getenv)
	if len(missing) > 0 {
		for _, name := range missing {
			fmt.Fprintf(os.Stderr, "bucket-check: the variable %s is not set\n", name)
		}
		os.Exit(2)
	}
	if err := run(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "bucket-check:", err)
		os.Exit(1)
	}
}

// readConfig reads the config from the environment, and returns the names of the required variables that are
// not set.
func readConfig(getenv func(string) string) (bucket.Config, []string) {
	var missing []string
	required := func(name string) string {
		v := getenv(name)
		if v == "" {
			missing = append(missing, name)
		}
		return v
	}
	cfg := bucket.Config{
		Endpoint:  required("MEMCORE_CHECK_ENDPOINT"),
		Region:    required("MEMCORE_CHECK_REGION"),
		Bucket:    required("MEMCORE_CHECK_BUCKET"),
		AccessKey: required("MEMCORE_CHECK_ACCESS_KEY"),
		SecretKey: required("MEMCORE_CHECK_SECRET_KEY"),
		PathStyle: getenv("MEMCORE_CHECK_PATH_STYLE") == "true",
		Prefix:    getenv("MEMCORE_CHECK_PREFIX"),
	}
	return cfg, missing
}

func run(cfg bucket.Config) error {
	// NewS3 checks the prefix of the variable before the random part goes after it.
	if _, err := bucket.NewS3(cfg); err != nil {
		return err
	}
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return fmt.Errorf("make a random prefix: %w", err)
	}
	cfg.Prefix += "bucket-check-" + hex.EncodeToString(random) + "/"
	b, err := bucket.NewS3(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	keeps, err := b.KeepsVersions(ctx)
	if err != nil {
		return err
	}
	if keeps {
		return errors.New("the bucket keeps versions, so a delete would leave the test objects; use a bucket without versioning")
	}
	fmt.Printf("the prefix of the check: %s\n", cfg.Prefix)

	checkErr := buckettest.Check(ctx, b)
	// The cleanup has its own time limit, so it runs also after the suite used up its own.
	cleanCtx, cancelClean := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelClean()
	cleanErr := deleteAll(cleanCtx, b)
	if checkErr != nil {
		if cleanErr != nil {
			return fmt.Errorf("%w; and %w", checkErr, cleanErr)
		}
		return checkErr
	}
	if cleanErr != nil {
		return cleanErr
	}
	fmt.Println("the suite passed")
	fmt.Printf("KeepsVersions: %t\n", keeps)
	return nil
}

// deleteAll deletes every object under the prefix of the check.
func deleteAll(ctx context.Context, b bucket.Bucket) error {
	objects, err := b.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list the objects of the check: %w", err)
	}
	for _, o := range objects {
		if err := b.Delete(ctx, o.Key); err != nil {
			return fmt.Errorf("delete an object of the check: %w", err)
		}
	}
	return nil
}
