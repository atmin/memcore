package sealed

import (
	"errors"
	"fmt"
)

// The format of a row object: the magic text, the version 1, the id of the data key, the salt, and the sealed part.
const (
	rowMagic     = "MCR"
	rowLabel     = "memcore row object 1"
	rowHeaderLen = len(rowMagic) + 1 + 16 + saltLen // 52
	// maxRows is the most plain bytes of a row object, after their compression.
	maxRows = 64 << 20
	// maxRowObject is the most bytes of a row object.
	maxRowObject = maxRows + rowHeaderLen + tagLen
)

// ErrTooLarge is plain bytes of more than 64 MiB, or a row object of more than 64 MiB and 68 bytes.
var ErrTooLarge = errors.New("the rows are too large for one object")

// SealRows returns the row object of plain under the data key k, with a new salt.
func SealRows(k DataKey, plain []byte) ([]byte, error) {
	if k.key == nil {
		return nil, errors.New("seal row object: the data key has no bytes")
	}
	if len(plain) > maxRows {
		return nil, fmt.Errorf("seal row object: %d bytes, more than %d: %w", len(plain), maxRows, ErrTooLarge)
	}
	salt, err := readRandom(saltLen)
	if err != nil {
		return nil, fmt.Errorf("seal row object: %w", err)
	}
	header := make([]byte, 0, rowHeaderLen)
	header = append(header, rowMagic...)
	header = append(header, 1)
	header = append(header, k.ID[:]...)
	header = append(header, salt...)
	object, err := seal(k.key[:], rowLabel, header, plain)
	if err != nil {
		return nil, fmt.Errorf("seal row object: %w", err)
	}
	return object, nil
}

// KeyIDOf returns the id of the data key that a row object names in its header.
func KeyIDOf(object []byte) ([16]byte, error) {
	id, err := keyIDOf(object)
	if err != nil {
		return [16]byte{}, fmt.Errorf("read the key id of a row object: %w", err)
	}
	return id, nil
}

func keyIDOf(object []byte) ([16]byte, error) {
	if err := checkHeader(object, rowMagic); err != nil {
		return [16]byte{}, err
	}
	if len(object) < rowHeaderLen+tagLen {
		return [16]byte{}, fmt.Errorf("the object is too short: %w", ErrFormat)
	}
	return [16]byte(object[len(rowMagic)+1 : len(rowMagic)+1+16]), nil
}

// OpenRows returns the plain bytes of a row object. It opens the object only with the data key that its header names.
func OpenRows(keys []DataKey, object []byte) ([]byte, error) {
	plain, err := openRows(keys, object)
	if err != nil {
		return nil, fmt.Errorf("open row object: %w", err)
	}
	return plain, nil
}

func openRows(keys []DataKey, object []byte) ([]byte, error) {
	if len(object) > maxRowObject {
		return nil, fmt.Errorf("%d bytes, more than %d: %w", len(object), maxRowObject, ErrTooLarge)
	}
	id, err := keyIDOf(object)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.ID != id || k.key == nil {
			continue
		}
		return open(k.key[:], rowLabel, rowHeaderLen, object)
	}
	return nil, fmt.Errorf("data key %x: %w", id, ErrNoKey)
}
