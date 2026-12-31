// Package migration holds what the commands that convert how a system starts its services or its jobs share: the files
// and the links that they write, and how they word what is in the way.
package migration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/unitfile"
)

// WriteFile writes content to the file name of root, or to the one that its link leads to, such as one into a
// repository of the configuration. A new file gets the default mode, and any file those of the file called like, with
// its owner and its group, unless like is empty.
func WriteFile(root *fsroot.Root, name, content, like string) error {
	host := inTreeHost(root, fileOf(root, name))
	if like == "" {
		return atomicfile.Replace(host, []byte(content))
	}

	model, err := root.Stat(like)
	if err != nil {
		return err
	}

	return atomicfile.Write(host, []byte(content), model)
}

// inTreeHost resolves symbolic links in the parent directories of name within root before converting to a host path.
func inTreeHost(root *fsroot.Root, name string) string {
	name = fsroot.Clean(name)
	if name == "/" {
		return root.Host(name)
	}

	return root.Host(path.Join(root.RealDir(path.Dir(name)), path.Base(name)))
}

// fileOf is the file that name is written to: where a link leads, or name itself when that is no file, as the
// /dev/null that masks a unit.
func fileOf(root *fsroot.Root, name string) string {
	target, err := root.Realpath(name)
	if err != nil {
		return name
	}

	info, err := root.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return name
	}

	return target
}

var errNotDirectory = errors.New("is not a directory")

// MakeDir makes the directory name of root and those above it that are missing, each with the mode of the one that
// holds it, which everyone reads below /etc.
func MakeDir(root *fsroot.Root, name string) error {
	info, err := root.Stat(name)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("make the directory %s: %w", name, errNotDirectory)
		}

		return nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	err = MakeDir(root, path.Dir(name))
	if err != nil {
		return err
	}

	above, err := root.Stat(path.Dir(name))
	if err != nil {
		return err
	}

	err = os.Mkdir(inTreeHost(root, name), above.Mode().Perm())
	if err != nil {
		return fmt.Errorf("make the directory %s: %w", name, err)
	}

	return nil
}

// Enable makes links, with the directories that hold them.
func Enable(root *fsroot.Root, links []unitfile.Link) error {
	for _, link := range links {
		err := MakeDir(root, path.Dir(link.Name))
		if err == nil {
			err = Relink(root, link.Name, link.Target)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// Disable removes links, those that start the unit called name.
func Disable(root *fsroot.Root, name string, links []string) error {
	for _, link := range links {
		err := os.Remove(inTreeHost(root, link))
		if err != nil {
			return fmt.Errorf("disable %s: %w", name, err)
		}
	}

	return nil
}

// Relink makes name a link to target in one step, so that a link that is there never goes missing.
func Relink(root *fsroot.Root, name, target string) error {
	host := inTreeHost(root, name)
	temporary := host + ".glus-new"

	// A run that was cut short may have left it.
	err := os.Remove(temporary)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("link %s: %w", name, err)
	}

	err = os.Symlink(target, temporary)
	if err != nil {
		return fmt.Errorf("link %s: %w", name, err)
	}

	err = os.Rename(temporary, host)
	if err != nil {
		return errors.Join(fmt.Errorf("link %s: %w", name, err), os.Remove(temporary))
	}

	return nil
}
