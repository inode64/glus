// Package portagelock shares Portage's advisory locks when modifying its state files.
package portagelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrBusy reports a file locked by another maintenance process, or a lock that was replaced.
var ErrBusy = errors.New("portage state is locked or its lock changed; retry when maintenance has finished")

const lockMode = 0o660

// Lock takes both lockf and flock locks: Portage prefers lockf and falls back to flock on some systems.
// Open-file-description locks also serialize callers in the same process, without close releasing another lock.
// It fails immediately rather than waiting while an emerge may need the caller to finish.
// name must be a path in a resolved, trusted directory.
func Lock(name string) (*os.File, error) {
	lockName := filepath.Join(filepath.Dir(name), "."+filepath.Base(name)+".portage_lockfile")

	flags := os.O_CREATE | os.O_RDWR | unix.O_NOFOLLOW

	file, err := os.OpenFile(lockName, flags, lockMode) //nolint:gosec // Trusted Portage state directory.
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", name, err)
	}

	err = acquire(file, lockName)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}

	return file, nil
}

func acquire(file *os.File, name string) error {
	fd := int(file.Fd())

	err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBusy, name, err)
	}

	var lock unix.Flock_t

	lock.Type, lock.Whence = unix.F_WRLCK, 0

	err = unix.FcntlFlock(file.Fd(), unix.F_OFD_SETLK, &lock)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBusy, name, err)
	}

	held, heldErr := file.Stat()

	current, statErr := os.Stat(name)
	if heldErr != nil || statErr != nil {
		return errors.Join(heldErr, statErr)
	}

	// Portage unlinks its lock on release; an open descriptor can refer to an obsolete inode.
	if !os.SameFile(held, current) {
		return fmt.Errorf("%w: %s", ErrBusy, name)
	}

	return nil
}
