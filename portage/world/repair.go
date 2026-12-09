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

	for _, file := range []string{config.WorldFile, config.WorldSetsFile} {
		lock, lockErr := portagelock.Lock(root.Host(path.Join(dir, path.Base(file))))
		if lockErr != nil {
			unlock()

			return unlock, lockErr
		}

		locks = append(locks, lock)
	}

	return unlock, nil
}

func repair(ctx context.Context, root *fsroot.Root, files map[string][]string, report *Report) error {
	for _, name := range []string{config.WorldFile, config.WorldSetsFile} {
		remove := map[int]bool{}

		for _, finding := range report.Findings {
			if finding.File == name && finding.Removable {
				remove[finding.Line] = true
			}
		}

		if len(remove) == 0 {
			continue
		}

		err := replaceWorld(ctx, root, name, strings.Join(files[name], ""), retainedLines(files[name], remove))
		if err != nil {
			return err
		}

		report.markRemoved(name)
	}

	return nil
}

func (r *Report) markRemoved(name string) {
	for index := range r.Findings {
		finding := &r.Findings[index]
		if finding.File == name && finding.Removable {
			finding.Removed = true
		}
	}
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
