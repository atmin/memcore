package sealed

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The format of a key object: the magic text, the version 1, the salt, and the sealed part.
const (
	keyMagic     = "MCK"
	keyLabel     = "memcore key object 1"
	keyHeaderLen = len(keyMagic) + 1 + saltLen // 36
	keyPlainLen  = 16 + 4 + 32                 // the id, the number and the key
	keyObjectLen = keyHeaderLen + keyPlainLen + tagLen
)

// DataKey is a data key: it seals the row objects. Only key objects hold its bytes.
type DataKey struct {
	ID     [16]byte
	Number uint32
	key    *[32]byte // behind a pointer, so a verb that passes by Format prints an address
}

// NewDataKey returns a data key with a random id and 32 random bytes.
func NewDataKey(number uint32) (DataKey, error) {
	if number == 0 {
		return DataKey{}, errors.New("new data key: the number is 0")
	}
	id, err := readRandom(16)
	if err != nil {
		return DataKey{}, fmt.Errorf("new data key: %w", err)
	}
	key, err := readRandom(32)
	if err != nil {
		return DataKey{}, fmt.Errorf("new data key: %w", err)
	}
	return DataKeyOf([16]byte(id), number, [32]byte(key)), nil
}

// DataKeyOf returns the data key with the given id, number and bytes.
func DataKeyOf(id [16]byte, number uint32, key [32]byte) DataKey {
	return DataKey{ID: id, Number: number, key: &key}
}

// Bytes returns the 32 bytes of the key, or 32 zero bytes for a data key without bytes.
func (k DataKey) Bytes() [32]byte {
	if k.key == nil {
		return [32]byte{}
	}
	return *k.key
}

// Format prints the id and the number of the key, and never its bytes.
func (k DataKey) Format(f fmt.State, verb rune) {
	fmt.Fprintf(f, "DataKey(%x, number %d)", k.ID, k.Number)
}

// SealKey returns the key object of k under the root key, with a new salt.
func SealKey(root RootKey, k DataKey) ([]byte, error) {
	if root.key == nil {
		return nil, errors.New("seal key object: the root key has no bytes")
	}
	if k.key == nil {
		return nil, errors.New("seal key object: the data key has no bytes")
	}
	if k.Number == 0 {
		return nil, errors.New("seal key object: the number of the data key is 0")
	}
	salt, err := readRandom(saltLen)
	if err != nil {
		return nil, fmt.Errorf("seal key object: %w", err)
	}
	header := append([]byte(keyMagic), 1)
	header = append(header, salt...)
	plain := make([]byte, 0, keyPlainLen)
	plain = append(plain, k.ID[:]...)
	plain = binary.BigEndian.AppendUint32(plain, k.Number)
	plain = append(plain, k.key[:]...)
	object, err := seal(root.key[:], keyLabel, header, plain)
	clear(plain)
	if err != nil {
		return nil, fmt.Errorf("seal key object: %w", err)
	}
	return object, nil
}

// OpenKey returns the data key of a key object that the root key sealed.
func OpenKey(root RootKey, object []byte) (DataKey, error) {
	k, err := openKey(root, object)
	if err != nil {
		return DataKey{}, fmt.Errorf("open key object: %w", err)
	}
	return k, nil
}

func openKey(root RootKey, object []byte) (DataKey, error) {
	if root.key == nil {
		return DataKey{}, errors.New("the root key has no bytes")
	}
	if err := checkHeader(object, keyMagic); err != nil {
		return DataKey{}, err
	}
	if len(object) < keyHeaderLen+tagLen {
		return DataKey{}, fmt.Errorf("the object is too short: %w", ErrFormat)
	}
	if len(object) != keyObjectLen {
		return DataKey{}, fmt.Errorf("a key object has the length %d, not %d: %w", len(object), keyObjectLen, ErrFormat)
	}
	plain, err := open(root.key[:], keyLabel, keyHeaderLen, object)
	if err != nil {
		return DataKey{}, err
	}
	defer clear(plain)
	number := binary.BigEndian.Uint32(plain[16:20])
	if number == 0 {
		return DataKey{}, fmt.Errorf("the number of the data key is 0: %w", ErrFormat)
	}
	return DataKeyOf([16]byte(plain[:16]), number, [32]byte(plain[20:])), nil
}
