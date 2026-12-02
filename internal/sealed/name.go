package sealed

import (
	"crypto/sha256"
	"encoding/hex"
)

// Name returns the name of an object: the SHA-256 of its bytes, in lower-case hex.
// The name of a key object in the bucket is keys/ and this text.
func Name(object []byte) string {
	sum := sha256.Sum256(object)
	return hex.EncodeToString(sum[:])
}
