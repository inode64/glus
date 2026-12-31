// Package etcupdate merges the configuration updates that Portage sets aside, as etc-update does. Below a path of
// CONFIG_PROTECT, Portage does not install a new version of a file over it: it puts it next to it, as
// ._cfg0000_NAME, and leaves it there to be reviewed. dpkg and ucf do the same on Debian and Ubuntu, with
// NAME.dpkg-dist and NAME.ucf-dist.
package etcupdate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/config"
)

// nameStart is where the name of the file starts in that of its update, after "._cfg0000_".
const nameStart = len("._cfg0000_")

// dpkgUnpacked ends the name of a file that dpkg unpacked and has not put in place yet.
const dpkgUnpacked = ".dpkg-new"

// ErrNotFile reports an update that is neither a file nor a symbolic link, which Portage never installs.
var ErrNotFile = errors.New("not a file or a symbolic link")

// Update is a file with pending updates. Use the value returned by Find when applying or discarding it.
type Update struct {
	// These files can also be overwritten or removed after the review.
	targetInfo fs.FileInfo
	olderInfo  map[string]fs.FileInfo

	// LiveInfo describes the current file without following a link; nil when there is none yet.
	LiveInfo fs.FileInfo
	// NewInfo describes New without following a link.
	NewInfo fs.FileInfo
	// Live is the current file, within the tree.
	Live string
	// New is the newest update next to Live: the last ._cfgNNNN_NAME, or the latest of those of dpkg and ucf.
	New string
	// Older are the updates that New supersedes, which go with it.
	Older []string
	// Masked tells that CONFIG_PROTECT_MASK covers Live: Portage would have overwritten it.
	Masked bool
}

// Updater finds and merges the updates of a tree.
type Updater struct {
	root    *fsroot.Root
	updates func(name string) (string, bool)
	protect []string
	mask    []string
	// dated tells that the times of the updates of a file order them, and not their names.
	dated bool
}

// New returns an Updater for the tree at root, whose CONFIG_PROTECT and CONFIG_PROTECT_MASK are protect and mask.
func New(root *fsroot.Root, protect, mask []string) *Updater {
	return &Updater{root: root, updates: liveName, protect: protect, mask: mask, dated: false}
}

// NewDpkg returns an Updater for the tree at root of Debian or Ubuntu, whose packages are those that dpkg knows of.
// Below /etc, where Debian keeps every configuration file of a package, it finds NAME.dpkg-dist and NAME.ucf-dist,
// the new version of a file that the administrator changed, which dpkg and ucf leave next to it, and NAME.ucf-new.
// While no package is unfinished, NAME.dpkg-new too: dpkg unpacks a file there and puts it in place as it
// configures the package, so one that it left behind is an update that was never reviewed.
func NewDpkg(root *fsroot.Root, packages []dpkg.Package) *Updater {
	unpacked := !slices.ContainsFunc(packages, dpkg.Package.Unfinished)

	return &Updater{
		root: root, protect: []string{"/etc"}, mask: nil, dated: true,
		updates: func(name string) (string, bool) {
			if !rules.PendingDpkgUpdate(name) || !unpacked && strings.HasSuffix(name, dpkgUnpacked) {
				return "", false
			}

			live, _, _ := strings.CutLast(name, ".")

			return live, true
		},
	}
}

// Find lists the updates below paths, or below CONFIG_PROTECT when paths is empty (/etc for dpkg), sorted by file.
// A path that is not a directory, or does not exist, is a protected file: its updates are next to it. As
// etc-update, Find does not enter hidden directories, such as those of version control, and skips editor backups of
// updates, NAME~ and NAME.bak. It lists what it found even when some directory could not be read, which the error
// tells.
func (u *Updater) Find(ctx context.Context, paths []string) ([]Update, error) {
	if len(paths) == 0 {
		paths = u.protect
	}

	pending := map[string][]string{}

	var problems []error

	for _, start := range paths {
		u.search(ctx, fsroot.Clean(start), pending, &problems)

		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find updates: %w", err)
		}
	}

	updates := make([]Update, 0, len(pending))

	for _, live := range slices.Sorted(maps.Keys(pending)) {
		update, err := u.describe(live, slices.Compact(slices.Sorted(slices.Values(pending[live]))))
		if err != nil {
			problems = append(problems, err)

			continue
		}

		updates = append(updates, update)
	}

	return updates, errors.Join(problems...)
}

// search adds the updates of start to pending: those below it when it is a directory, else its own.
func (u *Updater) search(ctx context.Context, start string, pending map[string][]string, problems *[]error) {
	resolved, err := u.root.Realpath(start)
	if err == nil {
		info, statErr := u.root.Lstat(resolved)
		if statErr == nil && info.IsDir() {
			u.walk(ctx, resolved, pending, problems)

			return
		}
	}

	// Resolved in the root: a link that is missing there may lead to a directory of the host when read as it is.
	dir, err := u.root.Realpath(path.Dir(start))

	var entries []fs.DirEntry
	if err == nil {
		entries, err = u.root.ReadDir(dir)
	}

	if err != nil {
		// No directory, no file to protect in it.
		if !errors.Is(err, fs.ErrNotExist) {
			*problems = append(*problems, err)
		}

		return
	}

	for _, entry := range entries {
		live, isUpdate := u.updates(entry.Name())
		if isUpdate && live == path.Base(start) && !entry.IsDir() {
			add(pending, path.Join(dir, live), path.Join(dir, entry.Name()))
		}
	}
}

// walk adds the updates below dir to pending. It does not follow links to directories, as find does not.
func (u *Updater) walk(ctx context.Context, dir string, pending map[string][]string, problems *[]error) {
	if ctx.Err() != nil {
		return
	}

	entries, err := u.root.ReadDir(dir)
	if err != nil {
		*problems = append(*problems, err)

		return
	}

	for _, entry := range entries {
		name := entry.Name()

		if entry.IsDir() {
			if !strings.HasPrefix(name, ".") {
				u.walk(ctx, path.Join(dir, name), pending, problems)
			}

			continue
		}

		if live, isUpdate := u.updates(name); isUpdate {
			add(pending, path.Join(dir, live), path.Join(dir, name))
		}
	}
}

// describe makes the Update of live from its updates, sorted by name.
func (u *Updater) describe(live string, updates []string) (Update, error) {
	files, err := u.updateFiles(updates)
	if err != nil {
		return Update{}, err
	}

	newest := updates[len(updates)-1]

	newInfo := files[newest]
	if newInfo == nil {
		return Update{}, fmt.Errorf("%s: %w", newest, ErrChanged)
	}

	delete(files, newest)

	liveInfo, err := u.root.Lstat(live)
	if errors.Is(err, fs.ErrNotExist) {
		liveInfo, err = nil, nil
	}

	if err != nil {
		return Update{}, err
	}

	var target fs.FileInfo

	if liveInfo != nil && liveInfo.Mode().Type() == fs.ModeSymlink && newInfo.Mode().IsRegular() {
		target, err = u.root.Stat(live)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Update{}, err
		}
	}

	return Update{
		LiveInfo: liveInfo, NewInfo: newInfo, Live: live, New: newest, Older: updates[:len(updates)-1],
		Masked: u.masked(live), targetInfo: target, olderInfo: files,
	}, nil
}

// dpkg and ucf order updates by time. Use the same observations to order and later recheck them.
func (u *Updater) updateFiles(updates []string) (map[string]fs.FileInfo, error) {
	files := make(map[string]fs.FileInfo, len(updates))

	for _, name := range updates {
		info, err := u.root.Lstat(name)
		if err != nil {
			return nil, err
		}

		if !info.Mode().IsRegular() && info.Mode().Type() != fs.ModeSymlink {
			return nil, fmt.Errorf("%s: %w", name, ErrNotFile)
		}

		files[name] = info
	}

	if u.dated {
		slices.SortStableFunc(updates, func(left, right string) int {
			return files[left].ModTime().Compare(files[right].ModTime())
		})
	}

	return files, nil
}

// masked tells whether CONFIG_PROTECT_MASK covers name at least as closely as CONFIG_PROTECT, as Portage decides.
func (u *Updater) masked(name string) bool {
	mask := config.Covers(u.mask, name)

	return mask > 0 && mask >= config.Covers(u.protect, name)
}

// liveName is the name of the file that name updates, when name is that of an update but not of a backup of one.
func liveName(name string) (string, bool) {
	lower := strings.ToLower(name)
	if !rules.PendingUpdate(name) || strings.HasSuffix(name, "~") || strings.HasSuffix(lower, ".bak") {
		return "", false
	}

	return name[nameStart:], len(name) > nameStart
}

func add(pending map[string][]string, live, update string) {
	pending[live] = append(pending[live], update)
}
