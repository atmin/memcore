package commands

import (
	"path/filepath"
)

// binDir returns the folder that memcore links scripts into, ~/.local/bin.
func binDir() (string, error) {
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "bin"), nil
}
