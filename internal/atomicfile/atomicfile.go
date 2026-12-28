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

	"golang.org/x/sys/unix"
)

// DefaultMode is the mode of a file written without a model, as Portage's own configuration files have.
const DefaultMode = 0o644

// modeBits are the bits of a mode that chmod sets.
const modeBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// accessList is the extended attribute where Linux keeps the access control list of a file.
const accessList = "system.posix_acl_access"

// AccessList is the access control list of the file name, as the kernel keeps it, or empty when it has none beyond its
// mode. The mode of a file with a list shows, as the permissions of its group, the most that the list gives to anyone
// but the owner and the others.
func AccessList(name string) (string, error) {
	size, err := unix.Lgetxattr(name, accessList, nil)

	list := make([]byte, max(size, 0))
	if err == nil && size > 0 {
		size, err = unix.Lgetxattr(name, accessList, list)
	}

	switch {
	case errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read the access control list of %s: %w", name, err)
	default:
		return string(list[:size]), nil
	}
}

// Write writes content to name through a new file of its directory renamed over it. The file gets the mode, owner
// and group of like, or DefaultMode and those of the caller when like is nil. When like is the file that it replaces,
// it keeps the access control list too, without which the mode would give the group what the list gives to others.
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
		err = keepAccessList(temp, name, like)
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

// keepAccessList gives temp the access control list of name, when like describes that file.
func keepAccessList(temp *os.File, name string, like fs.FileInfo) error {
	info, err := os.Lstat(name)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("keep the access control list: %w", err)
	case !os.SameFile(info, like):
		return nil
	}

	list, err := AccessList(name)
	if err != nil {
		return err
	}

	if list == "" {
		// The default list of the directory gave temp one that name does not have.
		err = unix.Fremovexattr(int(temp.Fd()), accessList)
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
			return nil
		}
	} else {
		err = unix.Fsetxattr(int(temp.Fd()), accessList, []byte(list), 0)
	}

	if err != nil {
		return fmt.Errorf("keep the access control list: %w", err)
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
