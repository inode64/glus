package etcupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/inode64/glus/internal/atomicfile"
)

// Reasons why an update needs no review, as Automatic gives them.
const (
	ReasonMasked   = "CONFIG_PROTECT_MASK covers it"
	ReasonSameLink = "a link to the same target"
	ReasonTrivial  = "only comments and blank lines change"
)

var (
	// ErrChanged reports a file that changed since it was found or read: what was reviewed is not what would be
	// merged.
	ErrChanged      = errors.New("changed since it was read; review it again")
	errLinkToUpdate = errors.New("the link depends on a file that would be removed or replaced")
	// ErrNotMergeable reports an update whose blocks cannot be taken one by one: a link, a binary file or a file
	// that does not exist yet.
	ErrNotMergeable = errors.New("cannot be merged in part")
	// ErrLinkNotFile reports a current file that links to what is not a regular file, such as /dev/null: an update
	// with a file does not go through it.
	ErrLinkNotFile = errors.New("the current file links to what is not a regular file; discard the update or " +
		"change the link")
)

// Change is an update read for review.
type Change struct {
	// CurrentLink and NewLink are the targets of the files that are symbolic links.
	CurrentLink string
	NewLink     string
	Diff        Diff
	Update      Update
	// Mergeable tells that the blocks of Diff can be taken one by one: both files are text files.
	Mergeable bool
	// Binary tells that a file is not text, so Diff is empty.
	Binary bool
}

// Automatic tells why update can replace the current file without a review, or is empty when it needs one, as
// etc-update merges updates on its own: those that CONFIG_PROTECT_MASK covers, links to the same target, and files
// with the same mode, owner, group and access control list whose lines differ only in comments and blanks (Trivial).
func (u *Updater) Automatic(update Update) (string, error) {
	if update.Masked {
		return ReasonMasked, nil
	}

	if update.LiveInfo == nil {
		return "", nil
	}

	liveMode, newMode := update.LiveInfo.Mode(), update.NewInfo.Mode()

	switch {
	case liveMode.Type() == fs.ModeSymlink && newMode.Type() == fs.ModeSymlink:
		current, err := u.root.Readlink(update.Live)
		if err != nil {
			return "", err
		}

		updated, err := u.root.Readlink(update.New)
		if err != nil || current != updated {
			return "", err
		}

		return ReasonSameLink, nil
	case liveMode.IsRegular() && newMode.IsRegular() && sameOwnership(update.LiveInfo, update.NewInfo):
		return u.trivial(update)
	default:
		return "", nil
	}
}

// trivial is ReasonTrivial when update, a file with the mode, owner and group of the current one, needs no review.
func (u *Updater) trivial(update Update) (string, error) {
	same, err := u.sameAccessList(update)
	if err != nil || !same {
		return "", err
	}

	current, err := u.root.ReadFile(update.Live)
	if err != nil {
		return "", err
	}

	updated, err := u.root.ReadFile(update.New)
	if err != nil || !trivialText(current, updated) {
		return "", err
	}

	return ReasonTrivial, nil
}

// Automerge merges update when it needs no review, and tells why; it does nothing and returns "" when it needs one.
// A link to the same target is dropped, any other update replaces the current file.
func (u *Updater) Automerge(update Update) (string, error) {
	reason, err := u.Automatic(update)

	switch {
	case err != nil || reason == "":
		return "", err
	case reason == ReasonSameLink:
		err = u.Discard(update)
	default:
		err = u.Replace(update)
	}

	if err != nil {
		return "", err
	}

	return reason, nil
}

// Read reads the current file and the update for review.
func (u *Updater) Read(update Update) (*Change, error) {
	change := &Change{
		CurrentLink: "", NewLink: "", Diff: Diff{Old: nil, New: nil, Blocks: nil}, Update: update, Mergeable: false,
		Binary: false,
	}

	current, currentLink, err := u.content(update.Live, update.LiveInfo)
	if err != nil {
		return nil, err
	}

	updated, newLink, err := u.content(update.New, update.NewInfo)
	if err != nil {
		return nil, err
	}

	change.CurrentLink, change.NewLink = currentLink, newLink
	change.Binary = Binary(current) || Binary(updated)
	text := currentLink == "" && newLink == "" && !change.Binary

	if text {
		change.Diff = Compare(current, updated)
	}

	change.Mergeable = text && update.LiveInfo != nil && update.LiveInfo.Mode().IsRegular()

	return change, nil
}

// content reads name, a regular file or a symbolic link as info describes it; anything else reads as empty.
func (u *Updater) content(name string, info fs.FileInfo) ([]byte, string, error) {
	switch {
	case info == nil:
		return nil, "", nil
	case info.Mode().Type() == fs.ModeSymlink:
		target, err := u.root.Readlink(name)

		return nil, target, err
	case info.Mode().IsRegular():
		content, err := u.root.ReadFile(name)

		return content, "", err
	default:
		return nil, "", nil
	}
}

// Replace puts the update in place of the current file, and removes the older updates. As etc-update, a link
// that an update with a regular file replaces stays: the file it points to gets the update.
func (u *Updater) Replace(update Update) error {
	err := u.unchanged(update, true)
	if err != nil {
		return err
	}

	live := update.LiveInfo

	switch {
	case live != nil && os.SameFile(live, update.NewInfo):
		// Renaming one hard link over another succeeds without removing either name.
		err = os.Remove(u.root.Host(update.New))
	case live != nil && live.Mode().Type() == fs.ModeSymlink && update.NewInfo.Mode().IsRegular():
		err = u.replaceTarget(update)
	default:
		err = os.Rename(u.root.Host(update.New), u.root.Host(update.Live))
	}

	if err != nil {
		return fmt.Errorf("replace %s: %w", update.Live, err)
	}

	return u.removeOlder(update)
}

// replaceTarget writes the update into the file that the current link points to, and removes the update. A link
// to what is not a regular file, such as /dev/null to keep the file out, is refused: the write would put a file
// in place of the device.
func (u *Updater) replaceTarget(update Update) error {
	target, err := u.destination(update.Live)
	if err != nil {
		return err
	}

	err = u.checkFile(target, update.targetInfo)
	if err != nil {
		return err
	}

	if update.targetInfo != nil && !update.targetInfo.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrLinkNotFile, target)
	}

	content, err := u.root.ReadFile(update.New)
	if err != nil {
		return err
	}

	err = atomicfile.Write(u.root.Host(target), content, update.NewInfo)
	if err != nil {
		return err
	}

	err = os.Remove(u.root.Host(update.New))
	if err != nil {
		return fmt.Errorf("remove the update: %w", err)
	}

	return nil
}

// destination is the file that the link name leads to. One that is gone is where the link tells, in a directory that
// is there.
func (u *Updater) destination(name string) (string, error) {
	target, err := u.root.Realpath(name)
	if !errors.Is(err, fs.ErrNotExist) {
		return target, err
	}

	target, err = u.root.Readlink(name)
	if err != nil {
		return "", err
	}

	if !path.IsAbs(target) {
		target = path.Join(u.root.RealDir(path.Dir(name)), target)
	}

	dir, err := u.root.Realpath(path.Dir(target))

	return path.Join(dir, path.Base(target)), err
}

// Discard removes the update and the older ones, keeping the current file as it is.
func (u *Updater) Discard(update Update) error {
	err := u.unchanged(update, false)
	if err != nil {
		return err
	}

	err = os.Remove(u.root.Host(update.New))
	if err != nil {
		return fmt.Errorf("discard %s: %w", update.New, err)
	}

	return u.removeOlder(update)
}

// Merge writes the current file with the blocks of the change that take marks, and removes the updates. As
// etc-update, the merged file keeps the mode, the owner and the group of the current one.
func (u *Updater) Merge(change *Change, take []bool) error {
	update := change.Update
	if !change.Mergeable || len(take) != len(change.Diff.Blocks) {
		return fmt.Errorf("%s: %w", update.Live, ErrNotMergeable)
	}

	err := u.unchanged(update, true)
	if err != nil {
		return err
	}

	// Either side of the reviewed diff can change within a single clock tick.
	err = u.checkContent(update.Live, change.Diff.Old)
	if err != nil {
		return err
	}

	err = u.checkContent(update.New, change.Diff.New)
	if err != nil {
		return err
	}

	err = atomicfile.Write(u.root.Host(update.Live), change.Diff.Merge(take), update.LiveInfo)
	if err == nil {
		err = os.Remove(u.root.Host(update.New))
	}

	if err != nil {
		return fmt.Errorf("merge %s: %w", update.Live, err)
	}

	return u.removeOlder(update)
}

func (u *Updater) checkContent(name string, lines []string) error {
	content, err := u.root.ReadFile(name)
	if err != nil || string(content) != strings.Join(lines, "") {
		return fmt.Errorf("%s: %w", name, ErrChanged)
	}

	return nil
}

// unchanged checks every file the operation would overwrite or remove before changing any of them.
func (u *Updater) unchanged(update Update, live bool) error {
	err := u.checkFile(update.New, update.NewInfo)
	if err != nil {
		return err
	}

	for _, older := range update.Older {
		err = u.checkFile(older, update.olderInfo[older])
		if err != nil {
			return err
		}
	}

	if live {
		err = u.checkFile(update.Live, update.LiveInfo)
		if err != nil {
			return err
		}
	}

	switch {
	case live && update.NewInfo.Mode().Type() == fs.ModeSymlink:
		// Renaming a link keeps its relative target but replaces the old link itself.
		return u.checkLink(update, update.New, update.Live)
	case !live || update.LiveInfo != nil && update.LiveInfo.Mode().Type() == fs.ModeSymlink:
		// Even a discard can leave a newly created link dangling.
		return u.checkLink(update, update.Live, update.New)
	default:
		return nil
	}
}

func (u *Updater) checkLink(update Update, link, removed string) error {
	err := u.root.WalkPath(link, func(name string) error {
		if name == removed || update.olderInfo[name] != nil {
			return fmt.Errorf("%s: %w", name, errLinkToUpdate)
		}

		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}

func (u *Updater) checkFile(name string, seen fs.FileInfo) error {
	info, err := u.root.Lstat(name)
	if seen == nil && errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if seen == nil || err != nil || !same(info, seen) {
		return fmt.Errorf("%s: %w", name, ErrChanged)
	}

	return nil
}

func (u *Updater) removeOlder(update Update) error {
	var problems []error

	for _, older := range update.Older {
		err := u.checkFile(older, update.olderInfo[older])
		if err == nil {
			err = os.Remove(u.root.Host(older))
		}

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Errorf("remove the older update %s: %w", older, err))
		}
	}

	return errors.Join(problems...)
}

// same tells whether two descriptions are of the same file, unchanged.
func same(info, seen fs.FileInfo) bool {
	return os.SameFile(info, seen) && info.Mode() == seen.Mode() && info.Size() == seen.Size() &&
		info.ModTime().Equal(seen.ModTime())
}

// sameAccessList tells whether the current file and the update have the same access control list, which their modes do
// not tell.
func (u *Updater) sameAccessList(update Update) (bool, error) {
	current, err := atomicfile.AccessList(u.root.Host(update.Live))
	if err != nil {
		return false, err
	}

	updated, err := atomicfile.AccessList(u.root.Host(update.New))

	return current == updated, err
}

// sameOwnership tells whether two files have the same mode, owner and group.
func sameOwnership(current, updated fs.FileInfo) bool {
	currentStat, isStat := current.Sys().(*syscall.Stat_t)
	updatedStat, isUpdatedStat := updated.Sys().(*syscall.Stat_t)

	return isStat && isUpdatedStat && current.Mode() == updated.Mode() && currentStat.Uid == updatedStat.Uid &&
		currentStat.Gid == updatedStat.Gid
}
