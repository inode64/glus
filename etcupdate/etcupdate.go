// Package etcupdate merges the configuration updates that Portage sets aside, as etc-update does. Below a path of
// CONFIG_PROTECT, Portage does not install a new version of a file over it: it puts it next to it, as
// ._cfg0000_NAME, and leaves it there to be reviewed.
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

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
)

// nameStart is where the name of the file starts in that of its update, after "._cfg0000_".
const nameStart = len("._cfg0000_")

// ErrNotFile reports an update that is neither a file nor a symbolic link, which Portage never installs.
var ErrNotFile = errors.New("not a file or a symbolic link")

// Update is a file with pending updates.
type Update struct {
	// LiveInfo describes the current file without following a link; nil when there is none yet.
	LiveInfo fs.FileInfo
	// NewInfo describes New without following a link.
	NewInfo fs.FileInfo
	// Live is the current file, within the tree.
	Live string
	// New is the newest update, ._cfgNNNN_NAME next to Live.
	New string
	// Older are the updates that New supersedes, which go with it.
	Older []string
	// Masked tells that CONFIG_PROTECT_MASK covers Live: Portage would have overwritten it.
	Masked bool
}

// Updater finds and merges the updates of a tree.
type Updater struct {
	root    *fsroot.Root
	protect []string
	mask    []string
}

// New returns an Updater for the tree at root, whose CONFIG_PROTECT and CONFIG_PROTECT_MASK are protect and mask.
func New(root *fsroot.Root, protect, mask []string) *Updater {
	return &Updater{root: root, protect: protect, mask: mask}
}

// Find lists the updates below paths, or below CONFIG_PROTECT when paths is empty, sorted by file. A path that is
// not a directory, or does not exist, is a protected file: its updates are next to it. As etc-update, Find does not
// enter hidden directories, such as those of version control, and skips editor backups of updates, NAME~ and
// NAME.bak. It lists what it found even when some directory could not be read, which the error tells.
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

	dir := u.root.RealDir(path.Dir(start))

	entries, err := u.root.ReadDir(dir)
	if err != nil {
		// No directory, no file to protect in it.
		if !errors.Is(err, fs.ErrNotExist) {
			*problems = append(*problems, err)
		}

		return
	}

	for _, entry := range entries {
		live, isUpdate := liveName(entry.Name())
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

		if live, isUpdate := liveName(name); isUpdate {
			add(pending, path.Join(dir, live), path.Join(dir, name))
		}
	}
}

// describe makes the Update of live from its updates, sorted from the oldest.
func (u *Updater) describe(live string, updates []string) (Update, error) {
	newest := updates[len(updates)-1]

	newInfo, err := u.root.Lstat(newest)
	if err != nil {
		return Update{}, err
	}

	if !newInfo.Mode().IsRegular() && newInfo.Mode().Type() != fs.ModeSymlink {
		return Update{}, fmt.Errorf("%s: %w", newest, ErrNotFile)
	}

	liveInfo, err := u.root.Lstat(live)
	if errors.Is(err, fs.ErrNotExist) {
		liveInfo, err = nil, nil
	}

	if err != nil {
		return Update{}, err
	}

	return Update{
		LiveInfo: liveInfo, NewInfo: newInfo, Live: live, New: newest, Older: updates[:len(updates)-1],
		Masked: u.masked(live),
	}, nil
}

// masked tells whether CONFIG_PROTECT_MASK covers name at least as closely as CONFIG_PROTECT, as Portage decides.
func (u *Updater) masked(name string) bool {
	mask := longestMatch(u.mask, name)

	return mask > 0 && mask >= longestMatch(u.protect, name)
}

// longestMatch is the length of the longest of paths that is name or a directory above it, 0 for none.
func longestMatch(paths []string, name string) int {
	longest := 0

	for _, protected := range paths {
		protected = fsroot.Clean(protected)
		if name == protected || strings.HasPrefix(name, strings.TrimSuffix(protected, "/")+"/") {
			longest = max(longest, len(protected))
		}
	}

	return longest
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
