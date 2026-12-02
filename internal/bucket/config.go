package bucket

import "net/http"

// A Config names an S3 bucket and the keys that sign its requests.
type Config struct {
	Endpoint  string // such as https://s3.eu-central-1.amazonaws.com
	Region    string
	Bucket    string
	Prefix    string // put before every key; empty, or ends in /
	AccessKey string
	SecretKey string
	PathStyle bool              // true: <endpoint>/<bucket>/<key>; false: <bucket>.<endpoint host>/<key>
	Transport http.RoundTripper // nil for http.DefaultTransport
}
