package lostfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb"
)

// scan is the state of one Scan call.
type scan struct {
	sink    Sink
	summary *Summary
	open    *openFiles
	// merges are the directories of interrupted merges that the scan reports, as leftMerges tells.
	merges       []vdb.Merge
	reportPruned bool
}

// Scan reports the lost paths below paths, DefaultPaths when empty. It returns an error when it could not run
// or stopped early: a merge in progress without Config.Force, a canceled context or an error from sink. A scan
// that ran to the end but could not read everything, the records of the packages included, lists the reasons in
// Summary.Incomplete.
func (s *Scanner) Scan(ctx context.Context, paths []string, sink Sink) (Summary, error) {
	summary := Summary{
		Lost: make(map[Type]int), Incomplete: nil, Bytes: 0, Visited: 0, Pruned: 0, Skipped: 0, Errors: 0,
	}

	if !s.cfg.Force {
		err := s.notBusy(ctx)
		if err != nil {
			return summary, err
		}
	}

	merges, err := s.leftMerges(ctx)
	if err != nil {
		return summary, err
	}

	top := len(paths) == 0
	if top {
		paths = DefaultPaths()
	}

	run := &scan{
		sink: func(event Event) error {
			sinkErr := sink(event)
			if sinkErr != nil {
				return sinkErr
			}

			// Even the last event of the last directory can cancel the scan.
			return ctx.Err()
		},
		summary: &summary, open: s.open, merges: merges, reportPruned: s.cfg.ReportPruned,
	}
	s.scanned, s.top = s.roots(paths), top

	err = s.failUnreachable(run, paths)
	if err == nil {
		err = s.scanRoots(ctx, run, top)
	}

	if err != nil {
		summary.Incomplete = append(summary.Incomplete, "interrupted")

		return summary, err
	}

	if summary.Errors > 0 {
		summary.Incomplete = append(summary.Incomplete, fmt.Sprintf("%d paths could not be read", summary.Errors))
	}

	summary.Incomplete = append(summary.Incomplete, s.unknown()...)

	fingerprint, err := s.db.Fingerprint()
	if err != nil || fingerprint != s.fingerprint {
		summary.Incomplete = append(summary.Incomplete, "the package database changed during the scan")
	}

	return summary, nil
}

// unknown tells what the scanner could not read and makes paths read as lost: the records of packages, and the
// configuration that makes a scan expect them.
func (s *Scanner) unknown() []string {
	var reasons []string

	if damaged := s.damagedRecords(); damaged != "" {
		reasons = append(reasons, damaged)
	}

	if len(s.unreadable) > 0 {
		names := slices.Compact(slices.Sorted(slices.Values(s.unreadable)))
		reasons = append(reasons, "cannot read "+strings.Join(names, ", ")+": what it expects reads as lost")
	}

	return reasons
}

// damagedRecords names the packages whose CONTENTS has lines that could not be read, as after a crash or on a full
// disk, or is empty: the paths that those lines record read as lost.
func (s *Scanner) damagedRecords() string {
	if len(s.info.Stats.MalformedPackages) == 0 {
		return ""
	}

	return "damaged CONTENTS lines of " + strings.Join(s.info.Stats.MalformedPackages, ", ") +
		": what they record reads as lost"
}

// scanRoots scans the roots, and with top the entries of / too, in the order of their names: what is left in /
// itself is lost as much as what is left in /etc. The directories of / that are not roots, that a package records
// or that a policy or a "dir" rule expects, as /boot or /home, are not entered, nor what is mounted there.
func (s *Scanner) scanRoots(ctx context.Context, run *scan, top bool) error {
	if top {
		return s.scanTop(ctx, run)
	}

	for _, root := range s.scanned {
		err := s.scanRoot(ctx, run, root)
		if err != nil {
			return err
		}
	}

	return nil
}

// scanTop scans the entries of /, the roots among them, and then the roots elsewhere.
func (s *Scanner) scanTop(ctx context.Context, run *scan) error {
	entries, err := s.cfg.Root.ReadDir("/")
	if err != nil {
		return run.fail("/", err)
	}

	cursor := s.set.Root()

	for _, entry := range entries {
		name := "/" + entry.Name()

		switch {
		case slices.Contains(s.scanned, name):
			err = s.scanRoot(ctx, run, name)
		case s.judgedAtTop(name, entry, cursor):
			err = s.visit(ctx, run, name, entry, cursor)
		}

		if err != nil {
			return err
		}
	}

	// A root elsewhere, as when /etc is a link to another directory.
	for _, root := range s.scanned {
		if path.Dir(root) != "/" {
			err = s.scanRoot(ctx, run, root)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// judgedAtTop reports whether a scan of the entries of / judges name, which is not a root: a file or a link, or a
// directory that nothing expects, which is reported as lost without being entered. What is mounted there is not
// lost, nor the directories where the running system mounts what it creates, which a tree that is not running
// holds as well.
func (s *Scanner) judgedAtTop(name string, entry fs.DirEntry, cursor rules.Cursor) bool {
	if _, mounted := s.mounts[name]; mounted || slices.Contains(runtimeDirs(), name) {
		return false
	}

	if !entry.IsDir() {
		return true
	}

	_, owned := s.index.Lookup(name)
	_, known := s.known[name]
	_, rule, matched := cursor.Child(entry.Name(), true)

	return !owned && !known && (!matched || !rule.Known)
}

// roots resolves paths within the tree and drops the missing ones and those inside another, so a merged-usr
// system scans /usr/bin once.
func (s *Scanner) roots(paths []string) []string {
	resolved := make([]string, 0, len(paths))

	for _, name := range paths {
		root, err := s.cfg.Root.Realpath(name)
		if err == nil {
			resolved = append(resolved, root)
		}
	}

	slices.Sort(resolved)
	resolved = slices.Compact(resolved)

	// Sorted, a path comes after the one that holds it, but not always right after: /usr-old sorts between /usr
	// and /usr/bin.
	kept := resolved[:0]
	for _, root := range resolved {
		if !fsroot.WithinAny(root, kept...) {
			kept = append(kept, root)
		}
	}

	return kept
}

// failUnreachable reports the paths that roots drops although they may exist, as below a directory without permission.
func (s *Scanner) failUnreachable(run *scan, paths []string) error {
	for _, name := range paths {
		_, err := s.cfg.Root.Realpath(name)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			continue
		}

		err = run.fail(name, err)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *Scanner) scanRoot(ctx context.Context, run *scan, root string) error {
	// A root on a file system that a scan never enters is skipped, however it was named.
	for dir := range fsroot.Up(root) {
		fsType, mounted := s.mounts[dir]
		if mounted && !localFS(fsType) {
			return run.skip(root, fsType)
		}
	}

	cursor := s.set.Root()

	for name := range strings.SplitSeq(strings.Trim(root, "/"), "/") {
		if name == "" {
			break
		}

		var (
			rule    rules.Rule
			matched bool
		)

		cursor, rule, matched = cursor.Child(name, true)
		if matched && !rule.Known {
			return s.hideRoot(ctx, run, root, "rule "+rule.String())
		}
	}

	// A scan from above would not enter a pruned directory: neither does one of a path at or below it.
	if reason, pruned := s.prunedAt(root); pruned {
		return s.hideRoot(ctx, run, root, reason)
	}

	return s.walkDir(ctx, run, root, cursor)
}

// hideRoot prunes root, a path that a scan is given, for reason.
func (s *Scanner) hideRoot(ctx context.Context, run *scan, root, reason string) error {
	info, err := s.cfg.Root.Lstat(root)
	if err != nil {
		return run.fail(root, err)
	}

	return s.hide(ctx, run, root, fs.FileInfoToDirEntry(info), reason)
}

// prunedAt tells why name, or a directory above it, is pruned.
func (s *Scanner) prunedAt(name string) (string, bool) {
	for dir := range fsroot.Up(name) {
		if reason, pruned := s.pruned[dir]; pruned {
			return reason, true
		}
	}

	return "", false
}

// readDir discards partial listings. A read error marks the scan incomplete even when the sink lets it continue.
func (s *Scanner) readDir(ctx context.Context, run *scan, dir string) ([]fs.DirEntry, error) {
	err := ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("scan %s: %w", dir, err)
	}

	entries, err := s.cfg.Root.ReadDir(dir)
	if err != nil {
		return nil, run.fail(dir, err)
	}

	return entries, nil
}

func (s *Scanner) walkDir(ctx context.Context, run *scan, dir string, cursor rules.Cursor) error {
	entries, err := s.readDir(ctx, run, dir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		err = s.visit(ctx, run, path.Join(dir, entry.Name()), entry, cursor)
		if err != nil {
			return err
		}
	}

	return nil
}

// visit decides about one directory entry. Mount points are checked before anything touches the entry: an
// automount point mounts on access and a dead network mount blocks.
func (s *Scanner) visit(ctx context.Context, run *scan, name string, entry fs.DirEntry, cursor rules.Cursor) error {
	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("scan %s: %w", name, err)
	}

	run.summary.Visited++

	if fsType, mounted := s.mounts[name]; mounted && !s.enters(fsType) {
		return run.skip(name, fsType)
	}

	isDir := entry.IsDir()

	child, rule, matched := cursor.Child(entry.Name(), isDir)
	if matched && !rule.Known {
		return s.hideByRule(ctx, run, name, entry, rule)
	}

	if reason, pruned := s.pruned[name]; pruned && isDir {
		return s.hide(ctx, run, name, entry, reason)
	}

	_, owned := s.index.Lookup(name)
	_, known := s.known[name]
	owned = owned || known || matched

	switch {
	case !owned:
		return s.lost(ctx, run, name, entry, child)
	case !isDir:
		// A link that a package records, or that tmpfiles.d or a service vouches for, is still reported broken.
		if entry.Type()&fs.ModeSymlink != 0 {
			_, err = s.reportBroken(run, name, entry)

			return err
		}

		return nil
	case s.isUnusedSource(name):
		return s.lostBuild(ctx, run, name, entry)
	default:
		return s.descend(ctx, run, name, entry, child)
	}
}

func (s *Scanner) isUnusedSource(dir string) bool {
	_, unused := s.unusedSources[dir]

	return unused
}

// lostBuild reports the build outputs inside a kernel source tree that no installed kernel uses as one path.
func (s *Scanner) lostBuild(ctx context.Context, run *scan, tree string, entry fs.DirEntry) error {
	summary := s.summarizeBuild(ctx, tree)
	if summary.Entries == 0 {
		return nil
	}

	info, err := entry.Info()
	if err != nil {
		return run.fail(tree, err)
	}

	event := lostEvent(tree, info, TypeDir, []string{HintKernelBuild})
	event.Dir = summary

	return run.lost(event)
}

// descend enters a directory, unless the mount table is unknown and the directory is on another device.
func (s *Scanner) descend(ctx context.Context, run *scan, name string, entry fs.DirEntry, cursor rules.Cursor) error {
	if s.otherDevice(name, entry) {
		return run.skip(name, "unknown")
	}

	return s.walkDir(ctx, run, name, cursor)
}

// otherDevice reports a directory that a scan does not enter, when the mount table is unknown, because it is on
// another device than its parent.
func (s *Scanner) otherDevice(name string, entry fs.DirEntry) bool {
	if s.info.MountsKnown || s.cfg.CrossMounts {
		return false
	}

	parent, err := s.cfg.Root.Lstat(path.Dir(name))
	if err != nil {
		return false
	}

	info, err := entry.Info()
	if err != nil {
		return false
	}

	return device(info) != device(parent)
}

func (s *Scanner) lost(ctx context.Context, run *scan, name string, entry fs.DirEntry, cursor rules.Cursor) error {
	// A mount point that the mount table would have told: what is mounted there is not lost.
	if entry.IsDir() && s.otherDevice(name, entry) {
		return run.skip(name, "unknown")
	}

	info, err := entry.Info()
	if err != nil {
		return run.fail(name, err)
	}

	event := lostEvent(name, info, TypeFile, s.hints(name, info))

	switch mode := info.Mode(); {
	case mode.IsDir():
		event.Type = TypeDir
		if s.cfg.Expand {
			err = run.lost(event)
			if err != nil {
				return err
			}

			return s.descend(ctx, run, name, entry, cursor)
		}

		if s.cfg.DirSizes {
			event.Dir = s.summarize(ctx, name)
		}
	case mode&fs.ModeSymlink != 0:
		return s.lostLink(run, event)
	case !mode.IsRegular():
		event.Type = TypeSpecial
	}

	return run.lost(event)
}

// lostLink reports a link that no package records: one that leads nowhere always, one to a recorded path only when
// strict, since eselect and similar tools make such links.
func (s *Scanner) lostLink(run *scan, event Event) error {
	target, err := s.cfg.Root.Readlink(event.Path)
	if err != nil {
		return run.fail(event.Path, err)
	}

	event.Target = target
	event.Type = TypeSymlink

	resolved, err := s.cfg.Root.Realpath(event.Path)
	if err != nil {
		// A target that cannot be told, as one in a file system that is not mounted, does not make the link broken.
		if _, broken := s.brokenTarget(event.Path); broken {
			event.Type = TypeBroken
		}

		return run.lost(event)
	}

	if _, owned := s.index.Lookup(resolved); owned && !s.cfg.Strict {
		return run.prune(event.Path, "link to "+resolved)
	}

	return run.lost(event)
}

// summarize counts what a lost directory holds, without entering mounts.
func (s *Scanner) summarize(ctx context.Context, dir string) *DirSummary {
	summary := &DirSummary{Newest: time.Time{}, Bytes: 0, Entries: 0, Partial: false}
	pending := []string{dir}

	for len(pending) > 0 && ctx.Err() == nil {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		entries, err := s.cfg.Root.ReadDir(current)
		if err != nil {
			summary.Partial = true

			continue
		}

		for _, entry := range entries {
			name := path.Join(current, entry.Name())
			if _, mounted := s.mounts[name]; mounted {
				summary.Partial = true

				continue
			}

			info, err := entry.Info()
			if err != nil {
				summary.Partial = true

				continue
			}

			summary.add(info)

			if info.IsDir() {
				pending = append(pending, name)
			}
		}
	}

	return summary
}

func (d *DirSummary) add(info fs.FileInfo) {
	d.Entries++

	if info.Mode().IsRegular() {
		d.Bytes += info.Size()
	}

	if info.ModTime().After(d.Newest) {
		d.Newest = info.ModTime()
	}
}

func (r *scan) lost(event Event) error {
	r.summary.Lost[event.Type]++

	event.OpenBy = r.open.held(event.Path, event.Type == TypeDir)
	if len(event.OpenBy) > 0 {
		event.Hints = append(event.Hints, HintInUse)
	}

	bytes, _ := event.Size()
	r.summary.Bytes += bytes

	return r.sink(event)
}

// lostEvent is the event of name, a lost path of type typ that info describes.
func lostEvent(name string, info fs.FileInfo, typ Type, hints []string) Event {
	return Event{
		Info: info, Err: nil, Dir: nil, Path: name, Target: "", Reason: "", Hints: hints, OpenBy: nil, Kind: EventLost,
		Type: typ,
	}
}

func (r *scan) prune(name, reason string) error {
	r.summary.Pruned++

	return r.emit(Event{
		Info: nil, Err: nil, Dir: nil, Path: name, Target: "", Reason: reason, Hints: nil, OpenBy: nil,
		Kind: EventPruned, Type: 0,
	})
}

func (r *scan) skip(name, fsType string) error {
	r.summary.Skipped++

	return r.sink(Event{
		Info: nil, Err: nil, Dir: nil, Path: name, Target: "", Reason: fsType, Hints: nil, OpenBy: nil,
		Kind: EventSkippedMount, Type: 0,
	})
}

// fail reports a path that could not be read; the scan goes on.
func (r *scan) fail(name string, err error) error {
	r.summary.Errors++

	return r.sink(Event{
		Info: nil, Err: err, Dir: nil, Path: name, Target: "", Reason: "", Hints: nil, OpenBy: nil,
		Kind: EventError, Type: 0,
	})
}

// emit passes pruned events on only when they were asked for.
func (r *scan) emit(event Event) error {
	if event.Kind == EventPruned && !r.reportPruned {
		return nil
	}

	return r.sink(event)
}

func device(info fs.FileInfo) uint64 {
	stat, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0
	}

	return stat.Dev
}
