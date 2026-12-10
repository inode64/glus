package world

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/portagelock"
	"github.com/inode64/glus/portage/config"
)

func lockWorld(root *fsroot.Root, fix bool) (func(), error) {
	locks := []*os.File{}

	unlock := func() {
		for _, lock := range locks {
			lock.Close() //nolint:errcheck,gosec // Closing releases both advisory locks, with no pending writes.
		}
	}
	if !fix {
		return unlock, nil
	}

	dir, err := root.Realpath(path.Dir(config.WorldFile))
	if err != nil {
		return unlock, err
	}

	for _, file := range worldFiles() {
		lock, lockErr := portagelock.Lock(root.Host(path.Join(dir, path.Base(file))))
		if lockErr != nil {
			unlock()

			return unlock, lockErr
		}

		locks = append(locks, lock)
	}

	return unlock, nil
}

func repair(ctx context.Context, root *fsroot.Root, files map[string][]string, report *Report, opts Options) error {
	// Without a check against emerge --depclean, the redundant entries stay.
	if opts.Verify == nil {
		report.keepRedundant()
	}

	for _, name := range worldFiles() {
		remove, redundant := report.verified(ctx, opts, name, files[name])
		if len(remove) == 0 {
			continue
		}

		before := strings.Join(files[name], "")

		if redundant && opts.Backup != "" {
			err := backup(root, name, opts.Backup, before)
			if err != nil {
				return err
			}

			report.Backup = opts.Backup
		}

		err := replaceWorld(ctx, root, name, before, retainedLines(files[name], remove))
		if err != nil {
			return err
		}

		report.markRemoved(name, remove)
	}

	return nil
}

// verified are the lines of the file name that the findings remove once opts.Verify accepts the file without them,
// and whether a redundant entry is among them. When it refuses, the redundant entries stay and the rest goes.
func (r *Report) verified(ctx context.Context, opts Options, name string, lines []string) (map[int]bool, bool) {
	remove, redundant := r.removals(name)
	if !redundant {
		return remove, false
	}

	err := opts.Verify(ctx, retainedLines(lines, remove))
	if err == nil {
		return remove, true
	}

	r.Problems = append(r.Problems, "redundant entries kept: "+err.Error())
	r.keepRedundant()

	return r.removals(name)
}

// removals are the lines of the file name that the findings remove, and whether a redundant entry is among them.
func (r *Report) removals(name string) (map[int]bool, bool) {
	remove := map[int]bool{}
	redundant := false

	for _, finding := range r.Findings {
		if finding.File == name && finding.Removable {
			remove[finding.Line] = true
			redundant = redundant || finding.Redundant
		}
	}

	return remove, redundant
}

// markRemoved marks the findings of the lines removed from the file name: a redundant entry may have another
// finding, such as its ebuild being masked.
func (r *Report) markRemoved(name string, lines map[int]bool) {
	for index := range r.Findings {
		finding := &r.Findings[index]
		if finding.File == name && lines[finding.Line] {
			finding.Removed = true
		}
	}
}

// leave keeps Fix from removing the findings that leave tells.
func (r *Report) leave(leave func(Finding) bool) {
	for index := range r.Findings {
		if r.Findings[index].Removable && leave(r.Findings[index]) {
			r.Findings[index].Removable = false
		}
	}
}

// keepRedundant leaves the redundant entries in world.
func (r *Report) keepRedundant() {
	for index := range r.Findings {
		if r.Findings[index].Redundant {
			r.Findings[index].Removable = false
		}
	}
}

// backup copies the content of the world file name to the file target, with its permissions.
func backup(root *fsroot.Root, name, target, content string) error {
	info, err := root.Stat(name)
	if err != nil {
		return err
	}

	return atomicfile.Write(root.Host(target), []byte(content), info)
}

func retainedLines(lines []string, remove map[int]bool) string {
	kept := make([]string, 0, len(lines))
	for index, line := range lines {
		if !remove[index+1] {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "")
}

var errChanged = errors.New("world file changed or is not a regular file; no replacement written")

func replaceWorld(ctx context.Context, root *fsroot.Root, name, before, after string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}

	current, err := root.ReadFile(name)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() || string(current) != before {
		return fmt.Errorf("%s: %w", name, errChanged)
	}

	resolved, err := root.Realpath(name)
	if err != nil {
		return err
	}

	err = ctx.Err()
	if err != nil {
		return fmt.Errorf("write world: %w", err)
	}

	return atomicfile.Write(root.Host(resolved), []byte(after), info)
}
