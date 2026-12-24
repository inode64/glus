// Package atomicfile replaces files whole, so that a reader sees the old content or the new one, never a part.
package atomicfile

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// DefaultMode is the mode of a file written without a model, as Portage's own configuration files have.
const DefaultMode = 0o644

// modeBits are the bits of a mode that chmod sets.
const modeBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// Write writes content to name through a new file of its directory renamed over it. The file gets the mode, owner
// and group of like, or DefaultMode and those of the caller when like is nil.
func Write(name string, content []byte, like fs.FileInfo) error {
	mode, owner := fs.FileMode(DefaultMode), (*syscall.Stat_t)(nil)

	if like != nil {
		mode = like.Mode() & modeBits

		if stat, isStat := like.Sys().(*syscall.Stat_t); isStat {
			owner = stat
		}
	}

	temp, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}

	defer os.Remove(temp.Name()) //nolint:errcheck // Gone after the rename; only a failed write leaves it.

	_, err = temp.Write(content)
	if err == nil && owner != nil {
		// Before the mode: chown clears the set-id bits.
		err = temp.Chown(int(owner.Uid), int(owner.Gid))
	}

	if err == nil {
		err = temp.Chmod(mode)
	}

	if err == nil {
		err = temp.Sync()
	}

	err = cmp.Or(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), name)
	}

	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}

	return nil
}

// Replace writes content over name keeping its mode, owner and group; a missing name gets DefaultMode, and so does a
// link to what is no file, as to /dev/null, whose mode lets everyone write.
func Replace(name string, content []byte) error {
	info, err := os.Stat(name)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		info = nil
	case err != nil:
		return fmt.Errorf("write %s: %w", name, err)
	case !info.Mode().IsRegular():
		info = nil
	}

	return Write(name, content, info)
}
