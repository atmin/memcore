package sealed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
)

// The errors of the sealed objects. None holds key bytes.
var (
	// ErrFormat is an unknown magic text or format version, or an object of the wrong length.
	ErrFormat = errors.New("unknown format of a sealed object")
	// ErrNoKey is a row object whose data key is not in the list.
	ErrNoKey = errors.New("no data key for the object")
	// ErrOpen is a failed check of AES-GCM: a changed object, or another key.
	ErrOpen = errors.New("the object does not open")
)

const (
	saltLen  = 32
	tagLen   = 16
	nonceLen = 12
)

// derive returns the key of 32 bytes that HKDF-SHA-256 derives from parent, salt and label.
func derive(parent, salt []byte, label string) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, parent, salt, label, 32)
	if err != nil {
		return nil, fmt.Errorf("derive a key: %w", err)
	}
	return k, nil
}

// aead returns AES-256-GCM with the key that parent, salt and label derive.
func aead(parent, salt []byte, label string) (cipher.AEAD, error) {
	k, err := derive(parent, salt, label)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, fmt.Errorf("make the cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("make the cipher: %w", err)
	}
	return gcm, nil
}

// seal returns the header and then AES-256-GCM of plain. The last 32 bytes of the header are the salt.
// The nonce is 12 zero bytes, and the whole header is the authenticated data.
// Each derived key seals once, because each header holds a new salt.
func seal(parent []byte, label string, header, plain []byte) ([]byte, error) {
	gcm, err := aead(parent, header[len(header)-saltLen:], label)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(header), len(header)+len(plain)+tagLen)
	copy(out, header)
	return gcm.Seal(out, make([]byte, nonceLen), plain, header), nil
}

// open is the reverse of seal, for an object whose header has headerLen bytes.
func open(parent []byte, label string, headerLen int, object []byte) ([]byte, error) {
	if len(object) < headerLen+tagLen {
		return nil, fmt.Errorf("the object is too short: %w", ErrFormat)
	}
	header := object[:headerLen]
	gcm, err := aead(parent, header[headerLen-saltLen:], label)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, make([]byte, nonceLen), object[headerLen:], header)
	if err != nil {
		// The error of AES-GCM says only that the check failed.
		return nil, ErrOpen
	}
	return plain, nil
}

// checkHeader refuses an object that does not start with magic and the version 1.
func checkHeader(object []byte, magic string) error {
	if len(object) < len(magic)+1 {
		return fmt.Errorf("the object is too short: %w", ErrFormat)
	}
	if string(object[:len(magic)]) != magic {
		return fmt.Errorf("unknown magic text: %w", ErrFormat)
	}
	if v := object[len(magic)]; v != 1 {
		return fmt.Errorf("unknown format version %d: %w", v, ErrFormat)
	}
	return nil
}
