package sealed

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The reference values of the plan.
const (
	referenceKeyObject = "4d434b01a0a1a2a3a4a5a6a7a8a9aaabacadaeafb0b1b2b3b4b5b6b7b8b9babbbcbdbebf84e6306f9c744f3f34827eeae5770b9cd1051639ed4ee2c3734bbc92d1a1704a5c3921beaffe3be59ecb4ce25eccc8c9937064c294e2dfabe86d8bb3f9fa6a2dbfb68f78"
	referenceKeyName   = "keys/3b65c5112e34162275c0cc0bfcb8604c6ae13a56f2aed3e83a3ff2ca700c8d5d"
)

// referenceDataKey is the data key of § Reference values of the plan.
func referenceDataKey() DataKey {
	return DataKeyOf([16]byte(seq(0x10, 16)), 1, key32(0x40))
}

// referenceKeySalt is the salt of the reference key object.
func referenceKeySalt() []byte {
	return seq(0xa0, 32)
}

// sealReferenceKey seals the reference data key under the reference root key, with the reference salt.
func sealReferenceKey(t *testing.T) []byte {
	t.Helper()
	withRandom(t, referenceKeySalt())
	object, err := SealKey(referenceRootKey(), referenceDataKey())
	if err != nil {
		t.Fatalf("SealKey: %v", err)
	}
	return object
}

// sameDataKey reports whether a and b have the same id, number and bytes.
func sameDataKey(a, b DataKey) bool {
	return a.ID == b.ID && a.Number == b.Number && a.Bytes() == b.Bytes()
}

func TestKeyObjectReference(t *testing.T) {
	object := sealReferenceKey(t)
	if got := hex.EncodeToString(object); got != referenceKeyObject {
		t.Fatalf("key object = %s, want %s", got, referenceKeyObject)
	}
	if len(object) != 104 {
		t.Fatalf("key object has %d bytes, want 104", len(object))
	}
	if got := "keys/" + Name(object); got != referenceKeyName {
		t.Fatalf("name = %s, want %s", got, referenceKeyName)
	}
	k, err := OpenKey(referenceRootKey(), object)
	if err != nil {
		t.Fatalf("OpenKey: %v", err)
	}
	if !sameDataKey(k, referenceDataKey()) {
		t.Fatalf("OpenKey gives %v, want %v", k, referenceDataKey())
	}
}

func TestKeyObjectRoundTrip(t *testing.T) {
	root, err := NewRootKey(3)
	if err != nil {
		t.Fatalf("NewRootKey: %v", err)
	}
	k, err := NewDataKey(3)
	if err != nil {
		t.Fatalf("NewDataKey: %v", err)
	}
	if k.Number != 3 || k.ID == ([16]byte{}) || k.Bytes() == ([32]byte{}) {
		t.Fatalf("NewDataKey gives %v", k)
	}
	object, err := SealKey(root, k)
	if err != nil {
		t.Fatalf("SealKey: %v", err)
	}
	back, err := OpenKey(root, object)
	if err != nil {
		t.Fatalf("OpenKey: %v", err)
	}
	if !sameDataKey(back, k) {
		t.Fatalf("OpenKey gives %v, want %v", back, k)
	}
}

func TestNewDataKeyTakesItsBytesFromTheRandomSource(t *testing.T) {
	withRandom(t, seq(0x10, 16), seq(0x40, 32))
	k, err := NewDataKey(1)
	if err != nil {
		t.Fatalf("NewDataKey: %v", err)
	}
	if !sameDataKey(k, referenceDataKey()) {
		t.Fatalf("NewDataKey gives %v, want %v", k, referenceDataKey())
	}
}

func TestNewDataKeyRefusesTheNumberZero(t *testing.T) {
	if _, err := NewDataKey(0); err == nil {
		t.Fatalf("NewDataKey(0) gives no error")
	}
	if _, err := SealKey(referenceRootKey(), DataKeyOf([16]byte{1}, 0, key32(0x40))); err == nil {
		t.Fatalf("SealKey of a data key with the number 0 gives no error")
	}
}

func TestKeyObjectRefusesAChange(t *testing.T) {
	object := sealReferenceKey(t)
	for i := range object {
		changed := bytes.Clone(object)
		changed[i] ^= 0x01
		_, err := OpenKey(referenceRootKey(), changed)
		want := ErrOpen
		if i < 4 {
			want = ErrFormat
		}
		if !errors.Is(err, want) {
			t.Errorf("a change of byte %d gives %v, want %v", i, err, want)
		}
	}
}

func TestKeyObjectRefusesAnotherRootKey(t *testing.T) {
	object := sealReferenceKey(t)
	for _, root := range []RootKey{RootKeyOf(1, key32(0x01)), RootKeyOf(2, key32(0x01))} {
		if _, err := OpenKey(root, object); !errors.Is(err, ErrOpen) {
			t.Fatalf("OpenKey with another root key gives %v, want ErrOpen", err)
		}
	}
	if _, err := OpenKey(RootKey{}, object); err == nil {
		t.Fatalf("OpenKey with a root key without bytes gives no error")
	}
}

func TestKeyObjectRefusesAnUnknownFormat(t *testing.T) {
	object := sealReferenceKey(t)
	magic := bytes.Clone(object)
	copy(magic, "MCX")
	version := bytes.Clone(object)
	version[3] = 2
	cases := []struct {
		name   string
		object []byte
		want   string
	}{
		{"another magic text", magic, "magic text"},
		{"the version 2", version, "version 2"},
		{"35 bytes", object[:35], "short"},
		{"103 bytes", object[:103], "length"},
		{"105 bytes", append(bytes.Clone(object), 0), "length"},
		{"3 bytes", object[:3], "short"},
		{"no byte", nil, "short"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := OpenKey(referenceRootKey(), c.object)
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("OpenKey gives %v, want ErrFormat", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not say %q", err, c.want)
			}
		})
	}
}

func TestSealKeyTakesANewSalt(t *testing.T) {
	root := referenceRootKey()
	a, err := SealKey(root, referenceDataKey())
	if err != nil {
		t.Fatalf("SealKey: %v", err)
	}
	b, err := SealKey(root, referenceDataKey())
	if err != nil {
		t.Fatalf("SealKey: %v", err)
	}
	if bytes.Equal(a, b) || bytes.Equal(a[4:36], b[4:36]) {
		t.Fatalf("two seals of the same data key give the same salt")
	}
	for _, object := range [][]byte{a, b} {
		if k, err := OpenKey(root, object); err != nil || !sameDataKey(k, referenceDataKey()) {
			t.Fatalf("OpenKey: %v", err)
		}
	}
}

// derivedKey returns the key that seals an object with the given parent, salt and label.
func derivedKey(t *testing.T, parent [32]byte, salt []byte, label string) []byte {
	t.Helper()
	k, err := derive(parent[:], salt, label)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	return k
}

func TestKeyObjectErrorsHoldNoKey(t *testing.T) {
	object := sealReferenceKey(t)
	root, data := referenceRootKey(), referenceDataKey()
	rootBytes, dataBytes := root.Bytes(), data.Bytes()
	keys := [][]byte{rootBytes[:], dataBytes[:], derivedKey(t, rootBytes, referenceKeySalt(), keyLabel)}
	var errs []error
	add := func(_ any, err error) {
		if err == nil {
			t.Fatalf("a refused case gives no error")
		}
		errs = append(errs, err)
	}
	add(NewDataKey(0))
	add(SealKey(root, DataKeyOf(data.ID, 0, dataBytes)))
	add(SealKey(root, DataKey{ID: data.ID, Number: 1}))
	add(SealKey(RootKey{Floor: 1}, data))
	withRandom(t)
	add(SealKey(root, data))
	add(NewDataKey(1))
	for i := range object {
		changed := bytes.Clone(object)
		changed[i] ^= 0x01
		add(OpenKey(root, changed))
	}
	add(OpenKey(RootKeyOf(1, key32(0x01)), object))
	add(OpenKey(RootKey{}, object))
	add(OpenKey(root, object[:35]))
	add(OpenKey(root, nil))
	for _, err := range errs {
		for _, verb := range []string{"%v", "%+v", "%#v", "%q", "%x"} {
			checkNoKey(t, "the error with "+verb, fmt.Sprintf(verb, err), keys...)
		}
	}
}

func TestDataKeyPrintsNoKey(t *testing.T) {
	key := sha256.Sum256([]byte("a data key to print"))
	k := DataKeyOf([16]byte(seq(0x10, 16)), 9, key)
	for _, verb := range printVerbs {
		for _, arg := range []any{k, &k} {
			checkNoKey(t, fmt.Sprintf("%s of %T", verb, arg), fmt.Sprintf(verb, arg), key[:])
		}
	}
	if got, want := fmt.Sprint(k), "DataKey(101112131415161718191a1b1c1d1e1f, number 9)"; got != want {
		t.Fatalf("Sprint = %q, want %q", got, want)
	}
}

func TestName(t *testing.T) {
	cases := []struct {
		object []byte
		want   string
	}{
		{nil, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{[]byte("hello\n"), "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"},
	}
	for _, c := range cases {
		if got := Name(c.object); got != c.want {
			t.Errorf("Name(%q) = %s, want %s", c.object, got, c.want)
		}
	}
}
