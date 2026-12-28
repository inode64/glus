package depclean

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/stale"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// Local collects the evidence for a removal without running the client script.
func Local(dir string, packages []string) (System, error) {
	root, err := fsroot.New(dir)
	if err != nil {
		return System{}, fmt.Errorf("open system: %w", err)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return System{}, fmt.Errorf("open package database: %w", err)
	}

	system := newSystem()
	for _, cpv := range packages {
		err = inventory(&system, root, database, cpv)
		if err != nil {
			return System{}, err
		}
	}

	if len(system.Missing) > 0 {
		return system, nil
	}

	err = system.boot(root)
	if err != nil {
		return System{}, err
	}

	entries, err := root.ReadDir("/proc")
	if err != nil {
		return System{}, fmt.Errorf("list processes: %w", err)
	}

	for _, entry := range entries {
		_, err = strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		err = system.process(root, entry.Name())
		if err != nil && !gone(err) {
			return System{}, fmt.Errorf("read process %s: %w", entry.Name(), err)
		}
	}

	return system, nil
}

// gone tells whether err, from reading the files of a process in /proc, means that the process ended: before they
// were opened, or, with ESRCH, between the open and the read.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

func inventory(system *System, root *fsroot.Root, database *vdb.DB, name string) error {
	var (
		pkg vdb.Package
		err error
	)

	pkg.CPV, err = atom.ParseCPV(name)
	if err != nil {
		return fmt.Errorf("selected package: %w", err)
	}

	_, err = root.Stat(path.Join(vdb.DatabaseDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		system.Missing = append(system.Missing, name)

		return nil
	}

	if err != nil {
		return fmt.Errorf("inspect package: %w", err)
	}

	skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
		if entry.Type == pkgdb.Obj {
			dir := path.Dir(entry.Path)
			system.dirs[dir] = root.RealDir(dir)
			system.files[name] = append(system.files[name], entry.Path)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("inspect CONTENTS: %w", err)
	}

	if skipped > 0 {
		return fmt.Errorf("%s CONTENTS: %d invalid lines: %w", name, skipped, vdb.ErrMalformed)
	}

	return nil
}

func (s System) process(root *fsroot.Root, pid string) error {
	dir := "/proc/" + pid

	comm, err := root.ReadFile(dir + "/comm")
	if err != nil {
		return fmt.Errorf("comm: %w", err)
	}

	who := pid + " (" + strings.TrimSuffix(string(comm), "\n") + ")"

	exe, err := root.Readlink(dir + "/exe")
	if err == nil {
		setDefault(s.used, strings.TrimSuffix(exe, stale.Deleted), who)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("exe: %w", err)
	}

	file, err := root.Open(dir + "/maps")
	if err != nil {
		return fmt.Errorf("maps: %w", err)
	}

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if start := strings.IndexByte(line, '/'); start >= 0 {
			setDefault(s.used, strings.TrimSuffix(line[start:], stale.Deleted), who)
		}
	}

	err = errors.Join(scanner.Err(), file.Close())
	if err != nil {
		return fmt.Errorf("read maps: %w", err)
	}

	return nil
}

func (s System) boot(root *fsroot.Root) error {
	release := kernels.Running(root)
	if release == "" {
		return fmt.Errorf("%s: %w", kernels.RunningFile, fs.ErrInvalid)
	}

	modules := "/lib/modules/" + release
	for _, dir := range []string{modules, "/usr" + modules, modules + "/build", modules + "/source"} {
		resolved, err := root.Realpath(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return fmt.Errorf("kernel directory: %w", err)
		}

		s.kernel[resolved] = release
	}

	for _, base := range []string{initsys.Runlevels, initsys.Units} {
		err := s.services(root, base)
		if err != nil {
			return err
		}
	}

	return nil
}

// holdsLinks tells whether the entry of base is a directory with a link for each thing that starts: a runlevel, or the
// units that another one wants.
func holdsLinks(base string, entry fs.DirEntry) bool {
	if base == initsys.Runlevels {
		return entry.IsDir()
	}

	return slices.Contains([]string{".wants", ".requires", ".upholds"}, path.Ext(entry.Name()))
}

func (s System) services(root *fsroot.Root, base string) error {
	dirs, err := root.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("list services: %w", err)
	}

	for _, dir := range dirs {
		level := path.Join(base, dir.Name())

		if !holdsLinks(base, dir) {
			// The Alias= of a unit is a link beside them, and all that enables a display manager.
			if base != initsys.Runlevels && dir.Type() == fs.ModeSymlink {
				s.enable(level, root.RealDir(level))
			}

			continue
		}

		entries, err := root.ReadDir(level)
		if err != nil {
			return fmt.Errorf("list enabled services: %w", err)
		}

		for _, entry := range entries {
			link := path.Join(level, entry.Name())
			s.enable(link, root.RealDir(link))
		}
	}

	return nil
}
