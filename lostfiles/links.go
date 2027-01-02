package lostfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/pkgdb"
)

// linkDirs are where a scan looks for broken links in the directories that rules and policies hide: the
// configuration, as the links that enable a service that is no longer installed, and the modules of kernels, whose
// build link outlives the kernel sources. Elsewhere such directories, as /var/www or a database, can hold far more
// than a scan reads otherwise.
func linkDirs() []string {
	return []string{etcDir, "/lib/modules", "/usr/lib/modules"}
}

// runtimeDirs are where the running system mounts what it creates at boot.
func runtimeDirs() []string {
	return []string{"/dev", "/proc", "/run", "/sys"}
}

// SearchesLinks reports whether a scan looks for broken links in dir, a directory that a rule or a policy hides.
func SearchesLinks(dir string) bool {
	return fsroot.WithinAny(dir, linkDirs()...)
}

// brokenTarget reads the link name and tells whether its target is missing. A target is unknown, so the link is not
// broken, below a file system that fstab mounts on demand and that is not mounted, as a /usr/portage shared over NFS
// that glus update mounts while it runs, and, in a tree that is not the running system, below runtimeDirs. A target
// that the filters of dpkg leave out is missing by design, as the manual that a link of man1 leads to in a container
// image of Ubuntu, and so is a translation of a language whose pack is not installed: the link is not broken either.
func (s *Scanner) brokenTarget(name string) (string, bool) {
	target, err := s.cfg.Root.Readlink(name)
	if err != nil {
		return "", false
	}

	_, err = s.cfg.Root.Realpath(name)
	if !fsroot.Absent(err) && !errors.Is(err, fsroot.ErrLoop) {
		return target, false
	}

	absolute := target
	if !path.IsAbs(target) {
		absolute = path.Join(path.Dir(name), target)
	}

	// The target may reach the mount point through links, as /var/db/repos/gentoo to /usr/portage does.
	absolute = s.cfg.Root.RealDir(absolute)

	unknown := s.unmounted
	if s.cfg.Root.Dir() != "/" {
		unknown = slices.Concat(unknown, runtimeDirs())
	}

	if fsroot.WithinAny(absolute, unknown...) || s.excluded != nil && s.excluded(absolute) {
		return target, false
	}

	return target, true
}

// inLanguagePack tells whether name is a translation that Ubuntu takes out of its packages when it builds them, to
// ship it in the language packs: the packages keep their links to it, which lead nowhere without the pack. One that a
// package records is missing for another reason.
func (s *Scanner) inLanguagePack(name string) bool {
	if fsroot.WithinAny(name, "/usr/share/help-langpack") {
		return true
	}

	// The index also holds what the links of the packages lead to, with FlagTarget alone.
	owner, _ := s.index.Lookup(name)

	return owner.Flags&pkgdb.FlagObj == 0 && path.Ext(name) == ".mo" && fsroot.WithinAny(name, "/usr/share/locale")
}

// brokenLink tells, for name as info describes it, the target of a link and whether it is broken.
func (s *Scanner) brokenLink(name string, info fs.FileInfo) (string, bool) {
	if info == nil || info.Mode()&fs.ModeSymlink == 0 {
		return "", false
	}

	return s.brokenTarget(name)
}

// linksSearched reports whether a scan looks for broken links at name: it stops at the highest directory above
// name that a rule or a policy hides, and searches that directory for broken links only below linkDirs and outside
// the trees of another root.
func (s *Scanner) linksSearched(name string) bool {
	hiddenAt := ""

	for dir := path.Dir(name); dir != name; name, dir = dir, path.Dir(dir) {
		if s.set.Foreign(dir) {
			return false
		}

		_, pruned := s.pruned[dir]
		if rule, ruleAt, covered := s.set.Explain(dir, true); pruned || (covered && !rule.Known && ruleAt == dir) {
			hiddenAt = dir
		}
	}

	return hiddenAt == "" || SearchesLinks(hiddenAt)
}

// hide prunes name, which a rule or a policy hides with everything below it. A broken link is reported all the
// same, as is the directory of an interrupted merge, and a directory below linkDirs is searched for broken links.
func (s *Scanner) hide(ctx context.Context, run *scan, name string, entry fs.DirEntry, reason string) error {
	if entry.Type()&fs.ModeSymlink != 0 {
		reported, err := s.reportBroken(run, name, entry)
		if reported || err != nil {
			return err
		}
	}

	if entry.IsDir() && run.isLeftMerge(name) {
		return s.reportMerges(ctx, run, name)
	}

	err := run.prune(name, reason)
	if err == nil && entry.IsDir() {
		err = s.reportMerges(ctx, run, name)
	}

	if err != nil || !entry.IsDir() || !SearchesLinks(name) {
		return err
	}

	return s.searchLinks(ctx, run, name)
}

// hideByRule hides name, which rule covers, as hide does, unless the rule marks the tree of another root: its links
// point into that root, so none is checked.
func (s *Scanner) hideByRule(ctx context.Context, run *scan, name string, entry fs.DirEntry, rule rules.Rule) error {
	reason := "rule " + rule.String()
	if rule.Foreign {
		return run.prune(name, reason)
	}

	return s.hide(ctx, run, name, entry, reason)
}

// searchLinks reports the broken links below dir, a directory that a rule or a policy hides. Like a scan, it does
// not enter the mounts that a scan does not enter.
func (s *Scanner) searchLinks(ctx context.Context, run *scan, dir string) error {
	entries, err := s.readDir(ctx, run, dir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("scan %s: %w", dir, err)
		}

		name := path.Join(dir, entry.Name())
		run.summary.Visited++

		if fsType, mounted := s.mounts[name]; mounted && !s.enters(fsType) {
			continue
		}

		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			_, err = s.reportBroken(run, name, entry)
		case entry.IsDir() && !s.otherDevice(name, entry) && !s.set.Foreign(name):
			err = s.searchLinks(ctx, run, name)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// reportBroken reports name, a link that a package records or that a rule or a policy expects, when it is broken.
func (s *Scanner) reportBroken(run *scan, name string, entry fs.DirEntry) (bool, error) {
	target, broken := s.brokenTarget(name)
	if !broken {
		return false, nil
	}

	info, err := entry.Info()
	if err != nil {
		return true, run.fail(name, err)
	}

	hints := s.hints(name, info)
	if _, recorded := s.index.Lookup(name); recorded {
		hints = append(hints, HintRecorded)
	} else {
		hints = append(hints, HintExpected)
	}

	event := lostEvent(name, info, TypeBroken, hints)
	event.Target = target

	return true, run.lost(event)
}
