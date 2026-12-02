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
	referenceRowObject = "4d435201101112131415161718191a1b1c1d1e1fc0c1c2c3c4c5c6c7c8c9cacbcccdcecfd0d1d2d3d4d5d6d7d8d9dadbdcdddedf955440ed843df135d9f6a1a1585f2d63842615bcceef"
	referenceRowName   = "ebe6fd6efb6ca8e4601e08f811c377c9097c3e313e86728c5db36ec0cf9a927e"
)

// referenceRowSalt is the salt of the reference row object.
func referenceRowSalt() []byte {
	return seq(0xc0, 32)
}

// sealReferenceRows seals the reference plain bytes under the reference data key, with the reference salt.
func sealReferenceRows(t *testing.T) []byte {
	t.Helper()
	withRandom(t, referenceRowSalt())
	object, err := SealRows(referenceDataKey(), []byte("hello\n"))
	if err != nil {
		t.Fatalf("SealRows: %v", err)
	}
	return object
}

func TestRowObjectReference(t *testing.T) {
	object := sealReferenceRows(t)
	if got := hex.EncodeToString(object); got != referenceRowObject {
		t.Fatalf("row object = %s, want %s", got, referenceRowObject)
	}
	if got := Name(object); got != referenceRowName {
		t.Fatalf("name = %s, want %s", got, referenceRowName)
	}
	id, err := KeyIDOf(object)
	if err != nil || id != referenceDataKey().ID {
		t.Fatalf("KeyIDOf = %x, %v, want %x", id, err, referenceDataKey().ID)
	}
	plain, err := OpenRows([]DataKey{referenceDataKey()}, object)
	if err != nil {
		t.Fatalf("OpenRows: %v", err)
	}
	if string(plain) != "hello\n" {
		t.Fatalf("OpenRows = %q, want %q", plain, "hello\n")
	}
}

func TestRowObjectRoundTrip(t *testing.T) {
	k, err := NewDataKey(2)
	if err != nil {
		t.Fatalf("NewDataKey: %v", err)
	}
	large := make([]byte, 1_000_000)
	for i := range large {
		large[i] = byte(i * 7)
	}
	for _, plain := range [][]byte{{}, []byte("hello\n"), large} {
		object, err := SealRows(k, plain)
		if err != nil {
			t.Fatalf("SealRows of %d bytes: %v", len(plain), err)
		}
		if len(object) != len(plain)+68 {
			t.Fatalf("a row object of %d bytes has %d bytes, want %d", len(plain), len(object), len(plain)+68)
		}
		back, err := OpenRows([]DataKey{k}, object)
		if err != nil {
			t.Fatalf("OpenRows of %d bytes: %v", len(plain), err)
		}
		if !bytes.Equal(back, plain) {
			t.Fatalf("a row object of %d bytes does not round trip", len(plain))
		}
	}
}

func TestRowObjectRefusesAChange(t *testing.T) {
	object := sealReferenceRows(t)
	k := referenceDataKey()
	for i := range object {
		changed := bytes.Clone(object)
		changed[i] ^= 0x01
		// The list also holds the bytes of the data key under the changed id.
		// So a changed id finds a key, and fails the check of AES-GCM.
		keys := []DataKey{k, DataKeyOf([16]byte(changed[4:20]), 1, k.Bytes())}
		_, err := OpenRows(keys, changed)
		want := ErrOpen
		if i < 4 {
			want = ErrFormat
		}
		if !errors.Is(err, want) {
			t.Errorf("a change of byte %d gives %v, want %v", i, err, want)
		}
	}
}

func TestRowObjectNeedsItsDataKey(t *testing.T) {
	object := sealReferenceRows(t)
	k := referenceDataKey()
	other := DataKeyOf([16]byte(seq(0x20, 16)), 1, k.Bytes())
	for _, keys := range [][]DataKey{nil, {other}} {
		_, err := OpenRows(keys, object)
		if !errors.Is(err, ErrNoKey) {
			t.Fatalf("OpenRows without the data key gives %v, want ErrNoKey", err)
		}
		if !strings.Contains(err.Error(), "101112131415161718191a1b1c1d1e1f") {
			t.Fatalf("error %q does not name the id", err)
		}
	}
	sameID := DataKeyOf(k.ID, 1, key32(0x41))
	if _, err := OpenRows([]DataKey{sameID}, object); !errors.Is(err, ErrOpen) {
		t.Fatalf("OpenRows with other bytes under the id gives %v, want ErrOpen", err)
	}
	if _, err := OpenRows([]DataKey{{ID: k.ID, Number: 1}}, object); !errors.Is(err, ErrNoKey) {
		t.Fatalf("OpenRows with a data key without bytes gives %v, want ErrNoKey", err)
	}
}

func TestRowObjectPicksItsDataKeyFromAList(t *testing.T) {
	keys := []DataKey{
		DataKeyOf([16]byte{1}, 1, key32(0x01)),
		DataKeyOf([16]byte{2}, 2, key32(0x02)),
		DataKeyOf([16]byte{3}, 3, key32(0x03)),
	}
	for _, k := range keys {
		object, err := SealRows(k, []byte(fmt.Sprint(k.Number)))
		if err != nil {
			t.Fatalf("SealRows: %v", err)
		}
		for _, list := range [][]DataKey{keys, {keys[2], keys[1], keys[0]}} {
			plain, err := OpenRows(list, object)
			if err != nil {
				t.Fatalf("OpenRows: %v", err)
			}
			if string(plain) != fmt.Sprint(k.Number) {
				t.Fatalf("OpenRows = %q, want %d", plain, k.Number)
			}
		}
	}
}

func TestRowObjectRefusesAKeyObject(t *testing.T) {
	keyObject := sealReferenceKey(t)
	rowObject := sealReferenceRows(t)
	if _, err := OpenRows([]DataKey{referenceDataKey()}, keyObject); !errors.Is(err, ErrFormat) {
		t.Fatalf("OpenRows of a key object gives %v, want ErrFormat", err)
	}
	if _, err := KeyIDOf(keyObject); !errors.Is(err, ErrFormat) {
		t.Fatalf("KeyIDOf of a key object gives %v, want ErrFormat", err)
	}
	if _, err := OpenKey(referenceRootKey(), rowObject); !errors.Is(err, ErrFormat) {
		t.Fatalf("OpenKey of a row object gives %v, want ErrFormat", err)
	}
}

func TestRowObjectRefusesAnUnknownFormat(t *testing.T) {
	object := sealReferenceRows(t)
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
		{"67 bytes", object[:67], "short"},
		{"3 bytes", object[:3], "short"},
		{"no byte", nil, "short"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, err := range []error{second(OpenRows([]DataKey{referenceDataKey()}, c.object)), second(KeyIDOf(c.object))} {
				if !errors.Is(err, ErrFormat) {
					t.Fatalf("error %v, want ErrFormat", err)
				}
				if !strings.Contains(err.Error(), c.want) {
					t.Fatalf("error %q does not say %q", err, c.want)
				}
			}
		})
	}
}

// second returns the error of a call with two results.
func second[T any](_ T, err error) error {
	return err
}

func TestSealRowsTakesANewSalt(t *testing.T) {
	k := referenceDataKey()
	a, err := SealRows(k, []byte("hello\n"))
	if err != nil {
		t.Fatalf("SealRows: %v", err)
	}
	b, err := SealRows(k, []byte("hello\n"))
	if err != nil {
		t.Fatalf("SealRows: %v", err)
	}
	if bytes.Equal(a, b) || bytes.Equal(a[20:52], b[20:52]) {
		t.Fatalf("two seals of the same rows give the same salt")
	}
	for _, object := range [][]byte{a, b} {
		if plain, err := OpenRows([]DataKey{k}, object); err != nil || string(plain) != "hello\n" {
			t.Fatalf("OpenRows: %q, %v", plain, err)
		}
	}
}

func TestRowObjectErrorsHoldNoKey(t *testing.T) {
	object := sealReferenceRows(t)
	k := referenceDataKey()
	kb := k.Bytes()
	keys := [][]byte{kb[:], derivedKey(t, kb, referenceRowSalt(), rowLabel)}
	var errs []error
	add := func(err error) {
		if err == nil {
			t.Fatalf("a refused case gives no error")
		}
		errs = append(errs, err)
	}
	add(second(SealRows(DataKey{ID: k.ID, Number: 1}, nil)))
	add(second(SealRows(k, make([]byte, maxRows+1))))
	withRandom(t)
	add(second(SealRows(k, nil)))
	for i := range object {
		changed := bytes.Clone(object)
		changed[i] ^= 0x01
		add(second(OpenRows([]DataKey{k}, changed)))
	}
	add(second(OpenRows(nil, object)))
	add(second(OpenRows([]DataKey{DataKeyOf(k.ID, 1, key32(0x41))}, object)))
	add(second(OpenRows([]DataKey{k}, object[:67])))
	add(second(OpenRows([]DataKey{k}, make([]byte, maxRowObject+1))))
	add(second(KeyIDOf(object[:3])))
	add(second(KeyIDOf(sealReferenceKey(t))))
	for _, err := range errs {
		for _, verb := range []string{"%v", "%+v", "%#v", "%q", "%x"} {
			checkNoKey(t, "the error with "+verb, fmt.Sprintf(verb, err), keys...)
		}
	}
}

func TestSealRowsRefusesMoreThanTheLimit(t *testing.T) {
	k := referenceDataKey()
	plain := make([]byte, 64<<20)
	object, err := SealRows(k, plain)
	if err != nil {
		t.Fatalf("SealRows of 64 MiB: %v", err)
	}
	if len(object) != 64<<20+68 {
		t.Fatalf("a row object of 64 MiB has %d bytes", len(object))
	}
	back, err := OpenRows([]DataKey{k}, object)
	if err != nil {
		t.Fatalf("OpenRows of 64 MiB: %v", err)
	}
	if sha256.Sum256(back) != sha256.Sum256(plain) {
		t.Fatalf("a row object of 64 MiB does not round trip")
	}
	if _, err := SealRows(k, append(plain, 0)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("SealRows of 64 MiB and 1 byte gives %v, want ErrTooLarge", err)
	}
	if _, err := OpenRows([]DataKey{k}, append(object, 0)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("OpenRows of an object of 64 MiB and 69 bytes gives %v, want ErrTooLarge", err)
	}
}
