// Package sealed gives the keys and the sealed objects of the sync: the root key as text,
// the key objects, the row objects and the choice of the data key.
package sealed

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// random is the source of every key and every salt. A test sets it to fixed bytes.
var random io.Reader = rand.Reader

// readRandom returns n bytes of the random source.
func readRandom(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(random, b); err != nil {
		return nil, fmt.Errorf("read random bytes: %w", err)
	}
	return b, nil
}

// The parts of the text of a root key.
const (
	rootKeyPrefix = "memcore-key-1-"
	keyTextLen    = 43 // base64.RawURLEncoding of 32 bytes
	checkLen      = 6
	maxFloorLen   = 10 // the digits of 4294967295
)

// The errors of ParseRootKey. Each names the wrong part, and none repeats the input.
var (
	errSpace     = errors.New("the text holds white space")
	errPrefix    = errors.New("the text has the wrong prefix")
	errFloor     = errors.New("the floor is no number from 1 to the largest of 32 bits")
	errLeading   = errors.New("the floor has a leading zero")
	errLength    = errors.New("the key and the check have the wrong length")
	errHyphen    = errors.New("no hyphen stands before the check")
	errKey       = errors.New("the key is no base 64 for URLs")
	errCanonical = errors.New("the key is not in its canonical form")
	errCheck     = errors.New("the check does not fit the text")
)

// RootKey is the root key of a memory. It wraps the data keys, and never goes to the bucket.
type RootKey struct {
	Floor uint32    // the lowest number of a data key that may seal
	key   *[32]byte // behind a pointer, so a verb that passes by Format prints an address
}

// NewRootKey returns a root key of 32 bytes from the random source.
func NewRootKey(floor uint32) (RootKey, error) {
	if floor == 0 {
		return RootKey{}, errors.New("new root key: the floor is 0")
	}
	b, err := readRandom(32)
	if err != nil {
		return RootKey{}, fmt.Errorf("new root key: %w", err)
	}
	return RootKeyOf(floor, [32]byte(b)), nil
}

// RootKeyOf returns the root key with the given floor and bytes.
func RootKeyOf(floor uint32, key [32]byte) RootKey {
	return RootKey{Floor: floor, key: &key}
}

// Bytes returns the 32 bytes of the key, or 32 zero bytes for a root key without bytes.
func (k RootKey) Bytes() [32]byte {
	if k.key == nil {
		return [32]byte{}
	}
	return *k.key
}

// Format prints the floor of the key, and never its bytes.
func (k RootKey) Format(f fmt.State, verb rune) {
	fmt.Fprintf(f, "RootKey(floor %d)", k.Floor)
}

// Text returns the text of the key: memcore-key-1-<floor>-<key>-<check>.
// It returns the empty text for a root key with the floor 0 or without bytes.
func (k RootKey) Text() string {
	if k.Floor == 0 || k.key == nil {
		return ""
	}
	body := rootKeyPrefix + strconv.FormatUint(uint64(k.Floor), 10) + "-" + base64.RawURLEncoding.EncodeToString(k.key[:])
	return body + "-" + checkOf(body)
}

// checkOf returns the check of the text from its start through the key.
func checkOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return base64.RawURLEncoding.EncodeToString(sum[:])[:checkLen]
}

// ParseRootKey reads the text of a root key. It trims white space around the text,
// and refuses a text that is not the one text of a root key.
func ParseRootKey(text string) (RootKey, error) {
	k, err := parseRootKey(strings.TrimSpace(text))
	if err != nil {
		return RootKey{}, fmt.Errorf("parse root key: %w", err)
	}
	return k, nil
}

func parseRootKey(text string) (RootKey, error) {
	if strings.IndexFunc(text, unicode.IsSpace) >= 0 {
		return RootKey{}, errSpace
	}
	rest, ok := strings.CutPrefix(text, rootKeyPrefix)
	if !ok {
		return RootKey{}, errPrefix
	}
	digits, _, ok := strings.Cut(rest, "-")
	if !ok {
		return RootKey{}, errFloor
	}
	floor, err := parseFloor(digits)
	if err != nil {
		return RootKey{}, err
	}
	rest = rest[len(digits)+1:]
	if len(rest) != keyTextLen+1+checkLen {
		return RootKey{}, errLength
	}
	keyText, check := rest[:keyTextLen], rest[keyTextLen+1:]
	if rest[keyTextLen] != '-' {
		return RootKey{}, errHyphen
	}
	key, err := base64.RawURLEncoding.DecodeString(keyText)
	if err != nil || len(key) != 32 {
		// The error of the decoder holds no input, but it is left out to be sure.
		return RootKey{}, errKey
	}
	if base64.RawURLEncoding.EncodeToString(key) != keyText {
		return RootKey{}, errCanonical
	}
	body := text[:len(text)-checkLen-1]
	if subtle.ConstantTimeCompare([]byte(checkOf(body)), []byte(check)) != 1 {
		return RootKey{}, errCheck
	}
	return RootKeyOf(floor, [32]byte(key)), nil
}

// parseFloor reads the floor, a decimal from 1 to 4294967295 without a leading zero.
// It returns no error of strconv, because such an error holds its input.
func parseFloor(digits string) (uint32, error) {
	if digits == "" || len(digits) > maxFloorLen {
		return 0, errFloor
	}
	var n uint64
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c < '0' || c > '9' {
			return 0, errFloor
		}
		n = n*10 + uint64(c-'0')
	}
	if digits[0] == '0' && len(digits) > 1 {
		return 0, errLeading
	}
	if n == 0 || n > 1<<32-1 {
		return 0, errFloor
	}
	return uint32(n), nil
}
