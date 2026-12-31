// Package conffile lists the files of a configuration path of Portage, such as /etc/portage/package.use or
// repos.conf, which may be a file or a directory of them.
package conffile

import (
	"fmt"
	"iter"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// Files yields name when it is a file, or else the files below the directory name, in its subdirectories too, in
// name order and without hidden files, editor backups and the directories of CVS, RCS and SCCS, as Portage's
// _recursive_file_list does; nothing when name is missing. As Portage stats each path, a link to a directory is a
// directory. A path or directory that cannot be read, or a link that loops back to an ancestor directory, yields its
// error, and the walk goes on.
func Files(root *fsroot.Root, name string) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		info, err := root.Stat(name)

		switch {
		case fsroot.Absent(err):
		case err != nil:
			yield("", fmt.Errorf("read %s: %w", name, err))
		case info.IsDir():
			ancestors := map[string]bool{}

			resolved, realErr := root.Realpath(name)
			if realErr == nil {
				ancestors[resolved] = true
			}

			walk(root, name, ancestors, yield)
		default:
			yield(name, nil)
		}
	}
}

// walk yields the files below dir, and tells whether yield wants more.
func walk(root *fsroot.Root, dir string, ancestors map[string]bool, yield func(string, error) bool) bool {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return yield("", err)
	}

	for _, item := range entries {
		name := item.Name()
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
			continue
		}

		entry := path.Join(dir, name)
		if !walkEntry(root, name, entry, ancestors, yield) {
			return false
		}
	}

	return true
}

func walkEntry(
	root *fsroot.Root, name, entry string, ancestors map[string]bool, yield func(string, error) bool,
) bool {
	info, err := root.Stat(entry)

	switch {
	case err != nil:
		return yield("", fmt.Errorf("read %s: %w", entry, err))
	case !info.IsDir():
		return yield(entry, nil)
	case name == "CVS" || name == "RCS" || name == "SCCS":
		// The other version control systems that Portage leaves out keep theirs hidden.
		return true
	}

	resolved, err := root.Realpath(entry)
	if err != nil {
		return yield("", fmt.Errorf("read %s: %w", entry, err))
	}

	if ancestors[resolved] {
		return yield("", fmt.Errorf("read %s: %w", entry, fsroot.ErrLoop))
	}

	ancestors[resolved] = true
	ok := walk(root, entry, ancestors, yield)
	delete(ancestors, resolved)

	return ok
}
