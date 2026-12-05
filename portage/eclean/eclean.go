// Package eclean finds the source archives and the binary packages that the installed packages no longer need, as
// eclean of gentoolkit does with --deep, and removes them.
package eclean

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// errNoDir reports a setting, DISTDIR or PKGDIR, that names no directory that the cleaning may empty: with an
// empty one it would clean / instead.
var errNoDir = errors.New("names no directory below /")

// System is what the cleaning reads of a tree: its settings, its repositories and its installed packages.
type System struct {
	root      *fsroot.Root
	vars      map[string]string
	repos     *repo.Set
	db        *vdb.DB
	installed []vdb.Package
}

// File is a file that the cleaning removes, or a directory with all that it holds.
type File struct {
	// Base is the directory that the cleaning removes it from, such as DISTDIR, and Name its path below Base.
	Base string
	Name string
	// Size is what removing it frees: the size of its files that have no other link.
	Size int64
	// Directory is set for a directory.
	Directory bool
}

// Open reads the settings, the repositories and the installed packages of root.
func Open(ctx context.Context, root *fsroot.Root) (*System, error) {
	vars, err := config.Vars(root)
	if err != nil {
		return nil, fmt.Errorf("read the settings: %w", err)
	}

	repos, err := repo.Load(root, vars)
	if err != nil {
		return nil, fmt.Errorf("read the repositories: %w", err)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	return &System{root: root, vars: vars, repos: repos, db: database, installed: installed}, nil
}

// Path is where the file is in the tree.
func (f File) Path() string {
	return path.Join(f.Base, f.Name)
}

// Remove removes file, and then the directory that held a file below its base, if that is left empty, as eclean
// removes the directory of a package with its last binary package.
func (s *System) Remove(file File) error {
	base, err := os.OpenRoot(s.root.Host(file.Base))
	if err != nil {
		return fmt.Errorf("remove %s: %w", file.Path(), err)
	}

	if file.Directory {
		err = base.RemoveAll(file.Name)
	} else {
		err = base.Remove(file.Name)
	}

	if err == nil && !file.Directory && path.Dir(file.Name) != "." {
		err = removeEmpty(base, path.Dir(file.Name))
	}

	closeErr := base.Close()
	if err == nil {
		err = closeErr
	}

	if err != nil {
		return fmt.Errorf("remove %s: %w", file.Path(), err)
	}

	return nil
}

// dir is the directory that the setting name, DISTDIR or PKGDIR, names.
func (s *System) dir(name string) (string, error) {
	dir := path.Clean(s.vars[name])
	if !path.IsAbs(dir) || dir == "/" {
		return "", fmt.Errorf("%s %w", name, errNoDir)
	}

	return dir, nil
}

// removeEmpty removes dir, below base, if it holds nothing.
func removeEmpty(base *os.Root, dir string) error {
	entries, err := fs.ReadDir(base.FS(), dir)
	if err == nil && len(entries) == 0 {
		err = base.Remove(dir)
	}

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err //nolint:wrapcheck // Remove wraps it with the file removed.
}

// freed is what removing a file with info frees: nothing while another link keeps its data.
func freed(info fs.FileInfo) int64 {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && stat.Nlink > 1 {
		return 0
	}

	return info.Size()
}

// treeSize is the size of the files below dir, as eclean counts a checkout.
func (s *System) treeSize(dir string) int64 {
	var size int64

	pending := []string{dir}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		entries, err := s.root.ReadDir(current)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			info, err := entry.Info()

			switch {
			case err != nil:
			case entry.IsDir():
				pending = append(pending, path.Join(current, entry.Name()))
			case info.Mode().IsRegular():
				size += info.Size()
			}
		}
	}

	return size
}
