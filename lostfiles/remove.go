package lostfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/lostfiles/rules"
)

var (
	// ErrChanged reports a path or a package database that changed since the scan: a removal would act on what
	// the scan did not judge.
	ErrChanged = errors.New("changed since the scan")
	// ErrNotLost reports a path that is not lost, or a directory that holds one.
	ErrNotLost = errors.New("not lost")
	// ErrUnchecked reports a path of which nothing tells whether a package records it, or whether the system uses
	// it: what would tell cannot be read.
	ErrUnchecked = errors.New("cannot be checked")
)

// Lost tells whether a scan reports the path: one that nothing records or expects, a broken link where the scan
// looks for them, even one that a package records or a rule or a policy expects, the directory of an interrupted
// merge, or a kernel source tree for its build outputs.
func (e Explanation) Lost() bool {
	if !e.Exists || e.Mount != "" || e.Unscanned != "" {
		return false
	}

	if e.Broken && e.linkSearched || e.Merge != nil || e.BuildOutputs && e.Pruned == "" {
		return true
	}

	// A rule covers the path itself when it is a "dir" one, which makes the directory count as recorded.
	return len(e.Owners) == 0 && e.Pruned == "" && e.Expected == "" && !e.Covered
}

// notBusy fails with ErrBusy, naming the merges, while Portage merges or unmerges a package.
func (s *Scanner) notBusy(ctx context.Context) error {
	busy, err := s.db.Busy(ctx)
	if err != nil {
		return err
	}

	if len(busy) > 0 {
		return fmt.Errorf("%w: %s", ErrBusy, strings.Join(busy, ", "))
	}

	return nil
}

// Remove deletes name, a lost path that a scan reported with info: a file, a link, a special file, or a directory
// with everything below it. It deletes nothing unless every check holds:
//
//   - no merge is in progress (ErrBusy), and the package database is the one New read (ErrChanged);
//   - name is still the file the scan saw, not another one put in its place nor, for a regular file, one written
//     since (ErrChanged);
//   - name is still lost, as Explain tells, and no package records it, as one may record a broken link
//     (ErrNotLost), and the records of every package, and the configuration that makes a scan expect paths, could be
//     read (ErrUnchecked);
//   - nothing uses name, or a path below it, as the system is now (ErrInUse, with a UseError that tells every use):
//     it is no mount point and holds none, nor what a bind mount shows elsewhere; it is no active swap file, the
//     file behind a loop device nor an export of the NFS server; no process of <root>/proc holds it open; fstab does
//     not name it; and no script, setting or link of OpenRC, nor unit of systemd, names it, unless its service neither
//     runs nor starts;
//   - what tells these uses could be read, as the mount table, unless there is none, as in a chroot without /proc
//     (ErrUnchecked);
//   - below a directory, nothing is recorded, expected by a rule, a state directory, tmpfiles.d or a service that
//     holds it open, nor on another file system, as its device tells without a mount table (ErrNotLost): the scan
//     reports a directory without looking inside. A "dir" rule is no reason: it only makes a directory count as
//     recorded where the scan reaches it, which it does not below a lost one. Nor is a "generated" one: what a tool
//     made from the files of a lost directory serves nothing without them.
//
// It never follows a symbolic link, and it deletes only within the directory that holds name. After a deletion, it
// tells what names name in the services that neither run nor start, which starting them again would miss. The
// deletion of the directory of an interrupted merge changes the package database, which counts as the one New
// read from then on.
func (s *Scanner) Remove(ctx context.Context, name string, info fs.FileInfo) ([]string, error) {
	// Without what the scan saw, nothing tells that the path is the one it judged.
	if info == nil {
		return nil, fmt.Errorf("%s: %w: no file information from the scan", name, ErrChanged)
	}

	merge, err := s.stillLost(ctx, name)
	if err != nil {
		return nil, err
	}

	parent, err := os.OpenRoot(s.cfg.Root.Host(path.Dir(name)))
	if err != nil {
		return nil, fmt.Errorf("remove %s: %w", name, err)
	}

	unused, err := s.removeIn(ctx, parent, name, info)

	err = errors.Join(err, closeRoot(parent, name))
	if err != nil {
		return nil, err
	}

	// The removal changed the category directory of the merge, which the fingerprint reads. When it cannot be
	// read again, the next removal asks for a new scan.
	if merge {
		fingerprint, err := s.db.Fingerprint()
		if err == nil {
			s.fingerprint = fingerprint
		}
	}

	return unused, nil
}

// stillLost checks the package database and that name is still lost, and tells whether it is the directory of an
// interrupted merge.
func (s *Scanner) stillLost(ctx context.Context, name string) (bool, error) {
	err := s.unchanged(ctx)
	if err != nil {
		return false, err
	}

	if name == "/" || path.Clean(name) != name || !path.IsAbs(name) {
		return false, fmt.Errorf("%w: %q is not a path below /", ErrNotLost, name)
	}

	explanation, err := s.Explain(ctx, name)

	switch {
	case err != nil:
		return false, err
	case !explanation.Exists || explanation.Path != name:
		return false, fmt.Errorf("%s: %w", name, ErrChanged)
	// A broken link that a package records is the package's to fix: reinstalling it puts the link back.
	case !explanation.Lost() || len(explanation.Owners) > 0:
		return false, fmt.Errorf("%s: %w: %s", name, ErrNotLost, explanation.why())
	// The damaged lines may record the path, or one below it. No package records the directory of a merge.
	case explanation.Merge == nil && len(s.unknown()) > 0:
		return false, fmt.Errorf("%s: %w: %s", name, ErrUnchecked, strings.Join(s.unknown(), "; "))
	default:
		return explanation.Merge != nil, nil
	}
}

// removeIn removes name from parent, the directory that holds it, and tells what names it in services that do not
// run.
func (s *Scanner) removeIn(ctx context.Context, parent *os.Root, name string, info fs.FileInfo) ([]string, error) {
	base := path.Base(name)

	// The directory opened above may be another one if a link replaced a directory on the way; then the entry
	// in it is not the file the scan saw.
	current, err := parent.Lstat(base)
	if err != nil || !os.SameFile(current, info) || current.Mode().Type() != info.Mode().Type() {
		return nil, fmt.Errorf("%s: %w", name, ErrChanged)
	}

	// A file system may give a new file the inode of one removed a moment before, and SameFile compares only
	// inodes: the size and the time of the last write tell a replaced or rewritten file apart.
	if current.Mode().IsRegular() && (current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime())) {
		return nil, fmt.Errorf("%s: %w: written since the scan", name, ErrChanged)
	}

	reasons, unused, err := s.uses(ctx, name, current.IsDir())
	if err != nil {
		return nil, err
	}

	if len(reasons) > 0 {
		return nil, &UseError{Path: name, Reasons: reasons}
	}

	if current.IsDir() {
		err = s.checkBelow(ctx, parent, name, current)
		if err != nil {
			return nil, err
		}

		err = parent.RemoveAll(base)
	} else {
		err = parent.Remove(base)
	}

	if err != nil {
		return nil, fmt.Errorf("remove %s: %w", name, err)
	}

	return unused, nil
}

func closeRoot(root *os.Root, name string) error {
	err := root.Close()
	if err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}

	return nil
}

// unchanged checks that the package database is still the one the scanner read, with no merge in progress.
func (s *Scanner) unchanged(ctx context.Context) error {
	err := s.notBusy(ctx)
	if err != nil {
		return err
	}

	fingerprint, err := s.db.Fingerprint()
	if err != nil {
		return err
	}

	if fingerprint != s.fingerprint {
		return fmt.Errorf("the package database %w; scan again", ErrChanged)
	}

	return nil
}

// checkBelow checks that everything below the lost directory dir, with info, is lost too.
func (s *Scanner) checkBelow(ctx context.Context, parent *os.Root, dir string, info fs.FileInfo) error {
	// Without a mount table, or with one that misses it, a mount point is on another device than its parent.
	above, err := parent.Lstat(".")
	if err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}

	if device(above) != device(info) {
		return fmt.Errorf("%s: %w: it is on another file system than %s", dir, ErrNotLost, path.Dir(dir))
	}

	tree, err := parent.OpenRoot(path.Base(dir))
	if err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}

	top, err := tree.Lstat(".")
	if err != nil || !os.SameFile(top, info) {
		return errors.Join(fmt.Errorf("%s: %w", dir, ErrChanged), closeRoot(tree, dir))
	}

	cursor := s.set.Root()
	for component := range strings.SplitSeq(strings.Trim(dir, "/"), "/") {
		cursor, _, _ = cursor.Child(component, true)
	}

	err = s.checkDir(ctx, tree, ".", dir, cursor, device(info))

	return errors.Join(err, closeRoot(tree, dir))
}

// checkDir checks the entries of the directory rel of a lost directory, at name within the tree.
func (s *Scanner) checkDir(ctx context.Context, tree *os.Root, rel, name string, cursor rules.Cursor, dev uint64,
) error {
	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("check %s: %w", name, err)
	}

	entries, err := readDirIn(tree, rel)
	if err != nil {
		return fmt.Errorf("check %s: %w", name, err)
	}

	for _, entry := range entries {
		child := path.Join(name, entry.Name())

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("check %s: %w", child, err)
		}

		next, reason := s.childReason(cursor, child, info, dev)
		if reason != "" {
			return fmt.Errorf("%s: %w: %s below it %s", path.Dir(child), ErrNotLost, child, reason)
		}

		if info.IsDir() {
			err = s.checkDir(ctx, tree, path.Join(rel, entry.Name()), child, next, dev)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// readDirIn lists the directory rel of tree, sorted by name, as fs.ReadDir would tree.FS(), which takes no name that is
// not UTF-8.
func readDirIn(tree *os.Root, rel string) ([]fs.DirEntry, error) {
	dir, err := tree.Open(rel)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	entries, err := dir.ReadDir(-1)

	err = errors.Join(err, dir.Close())
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })

	return entries, nil
}

// childReason tells why a scan would not take child, below a lost directory, as lost, or is empty when it would.
func (s *Scanner) childReason(cursor rules.Cursor, child string, info fs.FileInfo, dev uint64) (rules.Cursor, string) {
	next, rule, matched := cursor.Child(path.Base(child), info.IsDir())
	_, mounted := s.mounts[child]
	_, owned := s.index.Lookup(child)
	expected, known := s.known[child]
	pruned, isPruned := s.pruned[child]

	switch {
	case mounted || device(info) != dev:
		return next, "is on another file system"
	// "dir /usr/**/__pycache__" of dev-lang/python would otherwise keep the site-packages that a removed Python
	// left, and "generated /usr/share/fonts/**/fonts.dir" of x11-apps/mkfontscale a font directory that no package
	// records any more, both of which the scan reports whole.
	case matched && !rule.Known && !rule.Generated:
		return next, "is expected by rule " + rule.String()
	case owned:
		return next, "is recorded by a package"
	case known:
		return next, "is expected: " + expected
	case isPruned && info.IsDir():
		return next, "is covered: " + pruned
	default:
		return next, ""
	}
}

// why tells what makes a scan not report the path of a non-lost explanation.
func (e Explanation) why() string {
	switch {
	case len(e.Owners) > 0:
		return "recorded by " + e.Owners[0].Package.String()
	case e.Covered:
		return "rule " + e.Rule.String()
	case e.Pruned != "":
		return e.Pruned + " at " + e.PrunedAt
	case e.Expected != "":
		return e.Expected
	case e.Unscanned != "":
		return "outside the paths of the scan, at " + e.Unscanned
	default:
		return e.MountType + " mount at " + e.Mount
	}
}
