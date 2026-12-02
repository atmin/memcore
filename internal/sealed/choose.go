package sealed

import (
	"bytes"
	"errors"
	"fmt"
)

// ErrHiddenKey is a set of data keys whose highest number is below the floor or below the highest number that the machine saw.
// So the bucket may hide the newest data key.
var ErrHiddenKey = errors.New("the newest data key is missing")

// Choose returns the data key that seals a new object: the one of the highest number, and the smaller id for a tie.
// It refuses a choice below floor, the floor of the root key, or below seen, the highest number that the machine saw.
func Choose(keys []DataKey, floor, seen uint32) (DataKey, error) {
	if len(keys) == 0 {
		return DataKey{}, fmt.Errorf("choose data key: no data key: %w", ErrHiddenKey)
	}
	best := keys[0]
	for _, k := range keys[1:] {
		if k.Number > best.Number || k.Number == best.Number && bytes.Compare(k.ID[:], best.ID[:]) < 0 {
			best = k
		}
	}
	if best.Number < floor {
		return DataKey{}, fmt.Errorf("choose data key: the highest number %d is below the floor %d: %w", best.Number, floor, ErrHiddenKey)
	}
	if best.Number < seen {
		return DataKey{}, fmt.Errorf("choose data key: the highest number %d is below the number %d that this machine saw: %w", best.Number, seen, ErrHiddenKey)
	}
	return best, nil
}
