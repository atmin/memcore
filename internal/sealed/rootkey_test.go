package sealed

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// seq returns n bytes that count up from first.
func seq(first byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = first + byte(i)
	}
	return b
}

// key32 returns the 32 bytes that count up from first.
func key32(first byte) [32]byte {
	return [32]byte(seq(first, 32))
}

// withRandom makes the random source give the bytes of parts, in order, until the test ends.
func withRandom(t *testing.T, parts ...[]byte) {
	t.Helper()
	old := random
	random = bytes.NewReader(bytes.Join(parts, nil))
	t.Cleanup(func() { random = old })
}

// referenceRootKey is the root key of § Reference values of the plan.
func referenceRootKey() RootKey {
	return RootKeyOf(1, key32(0x00))
}

// referenceText builds the reference text of the root key from its parts.
func referenceText() string {
	k := key32(0x00)
	return "memcore-key-1-" + "1" + "-" + base64.RawURLEncoding.EncodeToString(k[:]) + "-" + "QJJ5WR"
}

// textOf builds a root key text with a correct check from its prefix, floor and key part.
func textOf(prefix, floor, key string) string {
	body := prefix + floor + "-" + key
	sum := sha256.Sum256([]byte(body))
	return body + "-" + base64.RawURLEncoding.EncodeToString(sum[:])[:6]
}

// keyForms returns the texts in which a formatter could show 4 bytes in a row of key.
func keyForms(key []byte) []string {
	var forms []string
	for i := 0; i+4 <= len(key); i++ {
		w := key[i : i+4]
		forms = append(forms, hex.EncodeToString(w), strings.ToUpper(hex.EncodeToString(w)))
		var dec, hx, hxUpper []string
		for _, b := range w {
			dec = append(dec, strconv.Itoa(int(b)))
			hx = append(hx, fmt.Sprintf("0x%x", b))
			hxUpper = append(hxUpper, fmt.Sprintf("0x%X", b))
		}
		for _, sep := range []string{" ", ", ", ","} {
			forms = append(forms, strings.Join(dec, sep), strings.Join(hx, sep), strings.Join(hxUpper, sep))
		}
		forms = append(forms, base64.RawStdEncoding.EncodeToString(w), base64.RawURLEncoding.EncodeToString(w))
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		s := enc.EncodeToString(key)
		for i := 0; i+6 <= len(s); i++ {
			forms = append(forms, s[i:i+6])
		}
	}
	return forms
}

// checkNoKey fails the test when text holds 4 bytes in a row of any key, in hex, in decimal or in base 64.
func checkNoKey(t *testing.T, what, text string, keys ...[]byte) {
	t.Helper()
	for _, key := range keys {
		for _, form := range keyForms(key) {
			if strings.Contains(text, form) {
				t.Errorf("%s holds %q of a key: %q", what, form, text)
				return
			}
		}
	}
}

// checkNoInput fails the test when text holds 8 characters in a row of input.
func checkNoInput(t *testing.T, what, text, input string) {
	t.Helper()
	for i := 0; i+8 <= len(input); i++ {
		if strings.Contains(text, input[i:i+8]) {
			t.Errorf("%s holds %q of its input: %q", what, input[i:i+8], text)
			return
		}
	}
}

// printVerbs are the verbs that print a key value and a pointer to it.
var printVerbs = []string{"%v", "%+v", "%s", "%#v", "%p", "%x", "%w"}

func TestRootKeyText(t *testing.T) {
	k := referenceRootKey()
	if got, want := k.Text(), referenceText(); got != want {
		t.Fatalf("Text = %q, want %q", got, want)
	}
	if !strings.HasSuffix(k.Text(), "-QJJ5WR") {
		t.Fatalf("Text %q does not end with the check QJJ5WR", k.Text())
	}
	back, err := ParseRootKey(referenceText())
	if err != nil {
		t.Fatalf("ParseRootKey of the reference text: %v", err)
	}
	if back.Floor != 1 || back.Bytes() != key32(0x00) {
		t.Fatalf("ParseRootKey of the reference text gives the floor %d and other bytes", back.Floor)
	}
	back, err = ParseRootKey("  \n" + referenceText() + "\n")
	if err != nil || back.Bytes() != key32(0x00) {
		t.Fatalf("ParseRootKey does not trim white space: %v", err)
	}

	r, err := NewRootKey(4294967295)
	if err != nil {
		t.Fatalf("NewRootKey: %v", err)
	}
	if r.Bytes() == ([32]byte{}) {
		t.Fatalf("NewRootKey gives 32 zero bytes")
	}
	back, err = ParseRootKey(r.Text())
	if err != nil {
		t.Fatalf("ParseRootKey of a random key: %v", err)
	}
	if back.Floor != r.Floor || back.Bytes() != r.Bytes() {
		t.Fatalf("a random key does not round trip")
	}
}

func TestNewRootKeyTakesItsBytesFromTheRandomSource(t *testing.T) {
	withRandom(t, seq(0x00, 32))
	k, err := NewRootKey(1)
	if err != nil {
		t.Fatalf("NewRootKey: %v", err)
	}
	if k.Text() != referenceText() {
		t.Fatalf("NewRootKey does not use the random source")
	}
	if _, err := NewRootKey(1); err == nil {
		t.Fatalf("NewRootKey with an empty random source gives no error")
	}
}

// refusedTexts are the texts that ParseRootKey refuses, with a part of the error that names the wrong part.
func refusedTexts() []struct{ name, text, want string } {
	ref := referenceText()
	k := key32(0x00)
	key := base64.RawURLEncoding.EncodeToString(k[:])
	check := ref[len(ref)-6:]
	other := func(c byte) byte {
		if c == 'A' {
			return 'B'
		}
		return 'A'
	}
	changedKey := []byte(ref)
	changedKey[len("memcore-key-1-1-")+10] = other(changedKey[len("memcore-key-1-1-")+10])
	changedCheck := []byte(ref)
	changedCheck[len(ref)-3] = other(changedCheck[len(ref)-3])
	// The last character of the key holds 4 bits of the key and 2 bits that must be 0.
	// The next character of the alphabet sets one of these 2 bits, and decodes to the same bytes.
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	trailing := key[:42] + string(alphabet[strings.IndexByte(alphabet, key[42])+1])
	return []struct{ name, text, want string }{
		{"another prefix", textOf("memcore-key-2-", "1", key), "prefix"},
		{"another word", textOf("memkore-key-1-", "1", key), "prefix"},
		{"the floor 0", textOf("memcore-key-1-", "0", key), "floor"},
		{"a floor with a leading zero", textOf("memcore-key-1-", "01", key), "floor"},
		{"a floor above 32 bits", textOf("memcore-key-1-", "4294967296", key), "floor"},
		{"a floor far above 32 bits", textOf("memcore-key-1-", "99999999999999999999", key), "floor"},
		{"no floor", textOf("memcore-key-1-", "", key), "floor"},
		{"a floor that is no number", textOf("memcore-key-1-", "x1", key), "floor"},
		{"a key of 42 characters", textOf("memcore-key-1-", "1", key[:42]), "length"},
		{"a key of 44 characters", textOf("memcore-key-1-", "1", key+"A"), "length"},
		{"a key with +", textOf("memcore-key-1-", "1", "+"+key[1:]), "key"},
		{"a key with /", textOf("memcore-key-1-", "1", "/"+key[1:]), "key"},
		{"one changed character of the key", string(changedKey), "check"},
		{"one changed character of the check", string(changedCheck), "check"},
		{"a missing check", strings.TrimSuffix(ref, "-"+check), "length"},
		{"a missing key", "memcore-key-1-1-" + check, "length"},
		{"no hyphen before the check", strings.TrimSuffix(ref, "-"+check) + "X" + check, "check"},
		{"only the prefix", "memcore-key-1-", "floor"},
		{"the empty text", "", "prefix"},
		{"a line break inside the key", ref[:30] + "\n" + ref[31:], "white space"},
		{"a space inside the key", ref[:30] + " " + ref[31:], "white space"},
		{"a last character of the key with other trailing bits", textOf("memcore-key-1-", "1", trailing), "canonical"},
	}
}

func TestParseRootKeyRefuses(t *testing.T) {
	for _, c := range refusedTexts() {
		t.Run(c.name, func(t *testing.T) {
			k, err := ParseRootKey(c.text)
			if err == nil {
				t.Fatalf("ParseRootKey accepts %q", c.text)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not name the %s", err, c.want)
			}
			if k.Floor != 0 || k.Bytes() != ([32]byte{}) {
				t.Fatalf("ParseRootKey returns a key with an error")
			}
		})
	}
}

func TestRootKeyTextWithAHyphen(t *testing.T) {
	type found struct{ keyStart, keyInside, checkStart, checkInside bool }
	var got found
	for i := 0; i < 100000 && got != (found{true, true, true, true}); i++ {
		b := sha256.Sum256([]byte("a root key with a hyphen " + strconv.Itoa(i)))
		floor := uint32(i%1000 + 1)
		k := RootKeyOf(floor, b)
		text := k.Text()
		prefix := "memcore-key-1-" + strconv.Itoa(int(floor)) + "-"
		key := text[len(prefix) : len(prefix)+43]
		check := text[len(text)-6:]
		cases := []struct {
			done *bool
			hit  bool
		}{
			{&got.keyStart, key[0] == '-'},
			{&got.keyInside, strings.Contains(key[1:], "-")},
			{&got.checkStart, check[0] == '-'},
			{&got.checkInside, strings.Contains(check[1:], "-")},
		}
		for _, c := range cases {
			if !c.hit || *c.done {
				continue
			}
			*c.done = true
			back, err := ParseRootKey(text)
			if err != nil {
				t.Fatalf("ParseRootKey of a text with a hyphen: %v", err)
			}
			if back.Floor != floor || back.Bytes() != b {
				t.Fatalf("a text with a hyphen does not round trip")
			}
		}
	}
	if got != (found{true, true, true, true}) {
		t.Fatalf("the search found only %+v", got)
	}
}

func TestParseRootKeyErrorsHoldNoInput(t *testing.T) {
	for _, c := range refusedTexts() {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseRootKey(c.text)
			if err == nil {
				t.Fatalf("ParseRootKey accepts %q", c.text)
			}
			checkNoInput(t, "the error", err.Error(), strings.TrimSpace(c.text))
			for _, verb := range []string{"%v", "%+v", "%#v", "%q"} {
				checkNoInput(t, "the error with "+verb, fmt.Sprintf(verb, err), strings.TrimSpace(c.text))
			}
		})
	}
}

func TestNewRootKeyRefusesTheFloorZero(t *testing.T) {
	if _, err := NewRootKey(0); err == nil {
		t.Fatalf("NewRootKey(0) gives no error")
	}
	if text := RootKeyOf(0, key32(0x00)).Text(); text != "" {
		t.Fatalf("Text of a root key with the floor 0 = %q, want the empty text", text)
	}
	if text := (RootKey{}).Text(); text != "" {
		t.Fatalf("Text of the zero root key = %q, want the empty text", text)
	}
	if text := (RootKey{Floor: 1}).Text(); text != "" {
		t.Fatalf("Text of a root key without bytes = %q, want the empty text", text)
	}
}

func TestRootKeyPrintsNoKey(t *testing.T) {
	key := sha256.Sum256([]byte("a root key to print"))
	k := RootKeyOf(7, key)
	text := k.Text()
	for _, verb := range printVerbs {
		for _, arg := range []any{k, &k} {
			out := fmt.Sprintf(verb, arg)
			checkNoKey(t, fmt.Sprintf("%s of %T", verb, arg), out, key[:])
			checkNoInput(t, fmt.Sprintf("%s of %T", verb, arg), out, text)
		}
	}
	if got := fmt.Sprint(k); got != "RootKey(floor 7)" {
		t.Fatalf("Sprint = %q, want RootKey(floor 7)", got)
	}
}
