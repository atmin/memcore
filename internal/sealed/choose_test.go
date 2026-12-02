package sealed

import (
	"errors"
	"fmt"
	"testing"
)

func TestChoose(t *testing.T) {
	key := func(id byte, number uint32) DataKey {
		return DataKeyOf([16]byte{id}, number, key32(id))
	}
	cases := []struct {
		name        string
		keys        []DataKey
		floor, seen uint32
		want        byte // the first byte of the id of the chosen key, or 0 for an error
	}{
		{"one key", []DataKey{key(5, 1)}, 1, 0, 5},
		{"the highest of three", []DataKey{key(1, 2), key(2, 7), key(3, 4)}, 1, 4, 2},
		{"a tie of numbers", []DataKey{key(9, 3), key(4, 3), key(6, 3), key(8, 1)}, 1, 3, 4},
		{"the highest number at the floor and the seen number", []DataKey{key(1, 3)}, 3, 3, 1},
		{"no key", nil, 1, 0, 0},
		{"a highest number below the floor", []DataKey{key(1, 1), key(2, 2)}, 3, 0, 0},
		{"a highest number below the seen number", []DataKey{key(1, 1), key(2, 2)}, 1, 3, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k, err := Choose(c.keys, c.floor, c.seen)
			if c.want == 0 {
				if !errors.Is(err, ErrHiddenKey) {
					t.Fatalf("Choose gives %v, %v, want ErrHiddenKey", k, err)
				}
				for _, d := range c.keys {
					b := d.Bytes()
					for _, verb := range []string{"%v", "%+v", "%#v", "%q"} {
						checkNoKey(t, "the error with "+verb, fmt.Sprintf(verb, err), b[:])
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Choose: %v", err)
			}
			if k.ID[0] != c.want || k.Bytes() != key32(c.want) {
				t.Fatalf("Choose gives %v, want the key with the id %x", k, c.want)
			}
		})
	}
}
