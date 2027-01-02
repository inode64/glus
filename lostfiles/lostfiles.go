// Package lostfiles finds the paths of a Gentoo system that no installed package records and no rule expects:
// leftovers of removed packages, files copied by hand and other clutter.
//
// A scan never opens a regular file and never deletes anything; Scanner.Remove deletes one lost path on request,
// after checking that it is still lost. A scan does not enter network, automounted or memory file systems, and
// enters other mounts below its roots only when asked to.
package lostfiles

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/installed"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

const (
	etcDir   = "/etc"
	cacheDir = "/var/cache"
	stateDir = "/var/lib"
	logDir   = "/var/log"
	// initSystemd names systemd as rule headers and Info.Init do, and its package of dpkg.
	initSystemd = "systemd"
)

// ErrBusy reports a merge in progress: its files are on disk but not yet recorded, so they would read as lost.
var ErrBusy = errors.New("a package merge is in progress")

// Type is the kind of a lost path.
type Type uint8

// Kinds of lost paths.
const (
	TypeFile Type = iota + 1
	TypeDir
	TypeSymlink
	// TypeBroken is a symbolic link whose target does not exist.
	TypeBroken
	// TypeSpecial is a FIFO, socket or device node.
	TypeSpecial
)

// EventKind tells what a scan event reports.
type EventKind uint8

// Scan events.
const (
	// EventLost is a path that no package records and no rule expects.
	EventLost EventKind = iota + 1
	// EventPruned is a path the scan did not report or enter because a rule or a database fact covers it. Scans
	// emit it only with Config.ReportPruned.
	EventPruned
	// EventSkippedMount is a mount point the scan did not enter.
	EventSkippedMount
	// EventError is a path the scan could not read.
	EventError
)

// Hints about a lost path.
const (
	// HintConfigPending marks a configuration update that etc-update or dispatch-conf has not merged yet, or on
	// Debian and Ubuntu, one that dpkg or ucf set aside.
	HintConfigPending = "config_protect_pending"
	// HintConfigBackup marks the configuration that dpkg or ucf kept when an update replaced it: "NAME.dpkg-old",
	// "NAME.dpkg-bak" or "NAME.ucf-old", which nothing reads.
	HintConfigBackup = "config_backup"
	// HintOrphanKeepFile marks a ".keep_" file that no installed package records.
	HintOrphanKeepFile = "orphan_keepfile"
	// HintUnknownOwner marks a path whose user or group the system does not define.
	HintUnknownOwner = "unknown_owner"
	// HintInUse marks a lost path that a running process holds open, or a lost directory with such a path below:
	// Event.OpenBy tells which. Only with Config.InUse.
	HintInUse = "in_use"
	// HintRecorded marks a broken link that an installed package records: the package installed it broken, or the
	// target went away.
	HintRecorded = "recorded"
	// HintExpected marks a broken link that a rule or a policy expects, such as the link that enables a service
	// that is no longer installed.
	HintExpected = "expected"
)

// Config sets up a Scanner.
type Config struct {
	Root *fsroot.Root
	// MountInfo is the mount table to read; empty means DefaultMountInfo. When it cannot be read, a directory on
	// another device than its parent counts as a mount of unknown type.
	MountInfo string
	// Init is the init system that boots the tree, as rule headers name it, such as "openrc" or "systemd"; empty
	// detects it.
	Init string
	// Rules are the parsed rule files; the scanner compiles them for the system it reads.
	Rules []*rules.File
	// Strict reports links to recorded paths too, and turns state and keep directories off.
	Strict bool
	// NoStateDirs reports the contents of the state directories that one package records under /var.
	NoStateDirs bool
	// NoKeepDirs reports the contents of the directories that a package keeps with a ".keep_" file.
	NoKeepDirs bool
	// NoKernels reports the modules and build trees of the kernels the system can boot.
	NoKernels bool
	// NoTmpfiles reports what the tmpfiles.d entries of installed packages create.
	NoTmpfiles bool
	// CrossMounts enters mounts of local block file systems below the roots of a scan.
	CrossMounts bool
	// Expand reports the contents of a lost directory instead of the directory alone.
	Expand bool
	// DirSizes summarizes each lost directory: entries, bytes and the newest modification.
	DirSizes bool
	// ReportPruned emits EventPruned events.
	ReportPruned bool
	// Force scans while a merge is in progress.
	Force bool
	// InUse reads <Root>/proc to tell which lost paths running processes hold open. It describes the running
	// system only when Root is "/".
	InUse bool
	// AcceptOpen takes the files that services of installed packages hold open for writing as recorded, and the
	// directories above them: programs that a package records, run without a terminal, and not an interpreter
	// running code copied by hand. It reads <Root>/proc, like InUse, and Strict turns it off.
	AcceptOpen bool
}

// Event is something a scan reports.
type Event struct {
	// Info describes a lost path, or is nil.
	Info fs.FileInfo
	// Err is why the path of an EventError could not be read.
	Err error
	// Dir summarizes a lost directory when Config.DirSizes is set.
	Dir *DirSummary
	// Path is the path within the tree, with every directory resolved.
	Path string
	// Target is the target of a lost symbolic link as written.
	Target string
	// Reason tells what covers a pruned path, or the file system type of a skipped mount.
	Reason string
	Hints  []string
	// OpenBy are the processes that hold a lost path open, or a path below a lost directory, with Config.InUse.
	OpenBy []Process
	Kind   EventKind
	Type   Type
}

// Size is how many bytes a lost path takes: the contents of a summarized directory or the size of a file. It is
// false for a path whose size a scan does not tell.
func (e Event) Size() (int64, bool) {
	switch {
	case e.Dir != nil:
		return e.Dir.Bytes, true
	case e.Type == TypeFile:
		return e.Info.Size(), true
	default:
		return 0, false
	}
}

// DirSummary describes the contents of a lost directory.
type DirSummary struct {
	Newest  time.Time
	Bytes   int64
	Entries int
	// Partial is set when part of the directory could not be read or lies on another mount.
	Partial bool
}

// Sink receives the events of a scan in path order. An error from it stops the scan.
type Sink func(Event) error

// Summary counts what a scan found.
type Summary struct {
	Lost map[Type]int
	// Incomplete tells why the result may miss lost paths, or hold paths that are not, or is empty.
	Incomplete []string
	Bytes      int64
	Visited    int
	Pruned     int
	Skipped    int
	Errors     int
}

// Info describes the system a scanner reads.
type Info struct {
	// Init is the init system, as rule headers name it, or empty when unknown.
	Init string
	// Installed are the installed packages as category/name, sorted.
	Installed []string
	// RulesDigest identifies the rule files.
	RulesDigest string
	Stats       pkgdb.Stats
	MergedUsr   bool
	// MountsKnown tells whether the mount table could be read.
	MountsKnown bool
}

// Explanation tells why a scan reports a path or not.
type Explanation struct {
	// Path is the path with every directory resolved, as the scan sees it.
	Path   string
	RuleAt string
	// Pruned is the state or keep directory fact that covers the path, at PrunedAt, or empty.
	Pruned   string
	PrunedAt string
	// Expected tells what makes a scan take the path as recorded, such as a tmpfiles.d entry, or is empty.
	Expected string
	// Mount is the mount point that a scan would not enter, of file system type MountType, or empty.
	Mount     string
	MountType string
	// Unscanned is the entry of / that holds the path, outside the roots of the scan, when the scan does not judge
	// it, as /home, or empty.
	Unscanned string
	// Target is the target of a link as written.
	Target string
	// Owners are the packages that record the path or a link to it, or that record paths below it.
	Owners []pkgdb.Ownership
	// OpenBy are the processes that hold the path open, or a path below it, with Config.InUse.
	OpenBy []Process
	// Merge is the interrupted merge whose directory the path is, when a scan reports it, or nil.
	Merge *vdb.Merge
	// Rule is the rule that covers Path, at RuleAt, when Covered.
	Rule    rules.Rule
	Exists  bool
	Covered bool
	// Broken tells that the path is a link whose target does not exist.
	Broken bool
	// BuildOutputs tells a recorded kernel source tree that no installed kernel uses, which a scan reports for the
	// build outputs that it holds.
	BuildOutputs bool
	// linkSearched tells that a scan looks for broken links where the path is: no rule or policy hides a directory
	// above it, or the one that does is below LinkDirs.
	linkSearched bool
}

// Scanner finds lost paths in one tree. It reads the package database once, when it is created.
type Scanner struct {
	// open is nil without Config.InUse.
	open *openFiles
	// showUnit reads the properties of a unit from the systemd that runs the system; it is nil when the tree is
	// another one, of which systemctl tells nothing.
	showUnit func(ctx context.Context, unit string) (map[string]string, error)
	cfg      Config
	db       pkgdb.Source
	// portage is the database of Portage, whose interrupted merges a scan reports, or nil for another one.
	portage *vdb.DB
	// excluded tells the paths that the filters of dpkg leave out, which packages record but do not install, and the
	// translations that Ubuntu leaves to the language packs; nil for Portage.
	excluded func(name string) bool
	index    *pkgdb.Index
	set      *rules.Set
	mounts   map[string]string
	// unmounted are the mount points of fstab that the system mounts on demand and that are not mounted, below
	// which a scan cannot tell what a link leads to.
	unmounted []string
	// absent are the mount points of fstab that are not mounted, on demand or not.
	absent []string
	pruned map[string]string
	// unusedSources are recorded kernel source trees that no installed kernel builds from.
	unusedSources map[string]struct{}
	// unreadable are the files and the directories of the system's configuration that exist but could not be read:
	// what they make a scan expect reads as lost.
	unreadable []string
	// known are paths a scan takes as recorded, with the reason.
	known map[string]string
	// scanned are the roots of the last scan, by which Explain and Remove judge the mounts below them; before a
	// scan, those of a default one. top tells that the last scan judged the entries of / too, as a default one does.
	scanned     []string
	users       map[uint32]struct{}
	groups      map[uint32]struct{}
	fingerprint string
	info        Info
	top         bool
}

// New reads the package database, the mount table and the accounts of cfg.Root, and compiles the rules.
func New(ctx context.Context, cfg Config) (*Scanner, error) {
	database, err := installed.Open(cfg.Root)
	if err != nil {
		return nil, err
	}

	fingerprint, err := database.Source.Fingerprint()
	if err != nil {
		return nil, err
	}

	index, err := pkgdb.BuildIndex(ctx, database.Source, pkgdb.IndexOptions{StatePrefixes: StatePrefixes()})
	if err != nil {
		return nil, err
	}

	scanner := &Scanner{
		cfg: cfg,
		db:  database.Source, portage: database.Portage, excluded: nil,
		index:         index,
		set:           nil,
		mounts:        nil,
		unmounted:     nil,
		absent:        nil,
		pruned:        map[string]string{},
		unusedSources: map[string]struct{}{},
		unreadable:    nil,
		known:         map[string]string{},
		scanned:       nil, top: true,
		users:       readIDs(cfg.Root, "/etc/passwd"),
		groups:      readIDs(cfg.Root, "/etc/group"),
		fingerprint: fingerprint,
		open:        nil,
		showUnit:    unitsOf(cfg.Root),
		info: Info{
			Installed:   installedNames(index),
			Init:        cmp.Or(cfg.Init, DetectInit(cfg.Root, index.Installed)),
			RulesDigest: rules.Digest(cfg.Rules),
			Stats:       index.Stats(),
			MergedUsr:   mergedUsr(cfg.Root),
			MountsKnown: false,
		},
	}

	err = scanner.compile(database)
	if err != nil {
		return nil, err
	}

	scanner.mounts, scanner.info.MountsKnown = readMounts(cfg.Root, cmp.Or(cfg.MountInfo, DefaultMountInfo))
	scanner.noteUnmounted()
	scanner.notePrunedDirs()

	scanner.noteOpenFiles()

	return scanner, nil
}

func installedNames(index *pkgdb.Index) []string {
	names := make([]string, 0, len(index.Packages()))
	for _, pkg := range index.Packages() {
		names = append(names, pkg.Name)
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// InstalledVersions gives the upstream versions of each of pkgs, the installed packages, by name, to the rules that
// use version macros.
func InstalledVersions(pkgs []pkgdb.Package) func(name string) []string {
	versions := map[string][]string{}
	for _, pkg := range pkgs {
		versions[pkg.Name] = append(versions[pkg.Name], pkg.Upstream)
	}

	return func(name string) []string { return versions[name] }
}

// StatePrefixes are the directories whose subdirectories, recorded by a single package, hold that program's
// state: their contents are created at run time, so a scan does not report them.
func StatePrefixes() []string {
	return []string{cacheDir, "/var/db", "/var/dcc", stateDir, logDir, "/var/spool"}
}

// DefaultPaths are the roots of a scan when none are given.
func DefaultPaths() []string {
	return []string{"/bin", etcDir, "/lib", "/lib32", "/lib64", "/opt", "/sbin", "/usr", "/var"}
}

// Info describes the system the scanner reads.
func (s *Scanner) Info() Info {
	return s.info
}

// Rules are the compiled rules.
func (s *Scanner) Rules() *rules.Set {
	return s.set
}

// Explain tells why the last scan, or a default one before any, reports name or not.
func (s *Scanner) Explain(ctx context.Context, name string) (Explanation, error) {
	canonical := pkgdb.Canonical(s.cfg.Root, name)

	exists, isDir := false, false

	info, err := s.cfg.Root.Lstat(canonical)
	if err == nil {
		exists, isDir = true, info.IsDir()
	}

	target, broken := s.brokenLink(canonical, info)

	owners, err := pkgdb.FindOwners(ctx, s.db, canonical)
	if err != nil {
		return Explanation{}, err
	}

	merge, err := s.leftMerge(ctx, canonical)
	if err != nil {
		return Explanation{}, err
	}

	rule, ruleAt, covered := s.set.Explain(canonical, isDir)
	explanation := Explanation{
		Path: canonical, RuleAt: ruleAt, Pruned: "", PrunedAt: "", Expected: s.known[canonical], Mount: "",
		Unscanned: s.unscanned(canonical),
		MountType: "", Target: target, Owners: owners, OpenBy: s.open.held(canonical, isDir), Merge: merge,
		Rule: rule, Exists: exists, Covered: covered, Broken: broken, linkSearched: s.linksSearched(canonical),
		// As in a scan, which reports such a tree unless a rule that is not "dir" hides it, or it holds no output.
		BuildOutputs: isDir && s.isUnusedSource(canonical) && (!covered || rule.Known) &&
			s.summarizeBuild(ctx, canonical).Entries > 0,
	}

	s.explainAbove(&explanation, isDir)

	if explanation.Pruned == "" && !broken && info != nil && info.Mode()&fs.ModeSymlink != 0 {
		s.explainLink(&explanation)
	}

	return explanation, nil
}

// unscanned is the entry of / that holds name when the last scan, or a default one before any, does not judge name:
// outside its roots, a scan judges only the entries of / that judgedAtTop takes, and when it is a default one.
func (s *Scanner) unscanned(name string) string {
	roots := s.lastRoots()
	if name == "/" || fsroot.WithinAny(name, roots...) {
		return ""
	}

	first, _, _ := strings.Cut(name[1:], "/")
	entry := "/" + first

	info, err := s.cfg.Root.Lstat(entry)
	if s.top && err == nil && s.judgedAtTop(entry, fs.FileInfoToDirEntry(info), s.set.Root()) {
		return ""
	}

	return entry
}

// explainLink notes in explanation a link to a recorded path, which a scan reports only when strict: eselect and
// similar tools make such links.
func (s *Scanner) explainLink(explanation *Explanation) {
	if s.cfg.Strict {
		return
	}

	resolved, err := s.cfg.Root.Realpath(explanation.Path)
	if err != nil {
		return
	}

	if _, owned := s.index.Lookup(resolved); owned {
		explanation.Pruned, explanation.PrunedAt = "link to "+resolved, explanation.Path
	}
}

// explainAbove notes in explanation the closest pruned directory and mount that hide its path from a scan: the
// path itself or one of the directories above it.
func (s *Scanner) explainAbove(explanation *Explanation, isDir bool) {
	canonical := explanation.Path
	scanRoot := s.scanRootOf(canonical)

	for dir := range fsroot.Up(canonical) {
		// As in a scan, which hides a pruned directory and what is below it, but not a file of the same name.
		reason, pruned := s.pruned[dir]
		if pruned && (dir != canonical || isDir) && explanation.Pruned == "" {
			explanation.Pruned, explanation.PrunedAt = reason, dir
		}

		// As in a scan: never a file system of a kind it does not enter, and below its root only when allowed.
		fsType, mounted := s.mounts[dir]
		below := dir != scanRoot && fsroot.Within(dir, scanRoot)

		if mounted && (!localFS(fsType) || (below && !s.enters(fsType))) && explanation.Mount == "" {
			explanation.Mount, explanation.MountType = dir, fsType
		}
	}
}

// lastRoots are the roots of the last scan, or of a default one before any.
func (s *Scanner) lastRoots() []string {
	if s.scanned == nil {
		return s.roots(DefaultPaths())
	}

	return s.scanned
}

// scanRootOf is the root of the last scan, or of a default one before any, that holds name, or "/" when none does.
func (s *Scanner) scanRootOf(name string) string {
	best := "/"

	for _, root := range s.lastRoots() {
		if fsroot.Within(name, root) && len(root) > len(best) {
			best = root
		}
	}

	return best
}

// notePrunedDirs collects the directories whose contents a scan does not report: state and keep directories that
// a single package other than baselayout records under StatePrefixes, those of systemd only when it is the init
// system, the trees of installed kernels and what tmpfiles.d entries create.
func (s *Scanner) notePrunedDirs() {
	if s.cfg.Strict {
		return
	}

	if !s.cfg.NoStateDirs {
		s.notePruned(s.index.StateDirs(), "state directory of ")
	}

	if !s.cfg.NoKeepDirs {
		s.notePruned(s.index.KeepDirs(), "kept directory of ")
	}

	if !s.cfg.NoKernels {
		s.noteKernels()
	}

	if !s.cfg.NoTmpfiles {
		s.noteTmpfiles()
	}
}

func (s *Scanner) notePruned(facts []pkgdb.DirFact, reason string) {
	packages := s.index.Packages()

	for _, fact := range facts {
		if len(fact.Packages) != 1 || !underStatePrefix(fact.Path) {
			continue
		}

		owner := packages[fact.Packages[0]]
		if isBaselayout(owner.Name) {
			continue
		}

		// systemd fills its state directories while it runs: under another init system they are left over.
		if isSystemd(owner.Name) && s.info.Init != initSystemd {
			continue
		}

		s.notePrunedDir(fact.Path, reason+owner.String())
	}
}

// noteAccepted takes the files that services hold open as recorded, in path order, so that the directories above
// them always name the same file. Those that packages record need no other reason.
func (s *Scanner) noteAccepted(accepted map[string]string) {
	names := make([]string, 0, len(accepted))

	for name := range accepted {
		if _, owned := s.index.Lookup(name); !owned {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	for _, name := range names {
		s.noteExpected(name, accepted[name])
	}
}

// enters reports whether a scan enters a mount of type fsType below its roots.
func (s *Scanner) enters(fsType string) bool {
	return s.cfg.CrossMounts && localFS(fsType)
}

func underStatePrefix(dir string) bool {
	for _, prefix := range StatePrefixes() {
		if strings.HasPrefix(dir, prefix+"/") {
			return true
		}
	}

	return false
}

// DetectInit names the init system of the tree at root, for the conditions of rules: the one that booted it or
// /sbin/init runs, else the only one installed, else none. installed tells whether a package "category/name" is.
func DetectInit(root *fsroot.Root, isInstalled func(cp string) bool) string {
	// A system that systemd booted has /run/systemd/system, as sd_booted(3) checks, even when the kernel command
	// line names systemd and /sbin/init is another program; a tree that is not running has nothing in /run.
	if initsys.Systemd(root) {
		return initSystemd
	}

	target, err := root.Realpath("/sbin/init")
	if err == nil && strings.Contains(path.Base(target), initSystemd) {
		return initSystemd
	}

	switch {
	case isInstalled("sys-apps/openrc") || isInstalled("openrc"):
		return "openrc"
	case isInstalled("sys-apps/systemd") || isInstalled(initSystemd):
		return initSystemd
	default:
		return ""
	}
}

// isBaselayout tells whether name is the package that lays out the hierarchy of the system: baselayout on Gentoo,
// base-files on Debian and Ubuntu.
func isBaselayout(name string) bool {
	return name == "sys-apps/baselayout" || name == "base-files"
}

// isSystemd tells whether name is the package of systemd, on Gentoo or on Debian and Ubuntu.
func isSystemd(name string) bool {
	return name == "sys-apps/systemd" || name == initSystemd
}

func mergedUsr(root *fsroot.Root) bool {
	target, err := root.Realpath("/bin")

	return err == nil && target == "/usr/bin"
}

// readMounts maps the mount points within root to their file system types.
func readMounts(root *fsroot.Root, table string) (map[string]string, bool) {
	mounts, known := ReadMountTable(table)

	return mountPoints(root, mounts), known
}

// noteUnmounted notes the file systems of fstab that are not mounted, and those that the system mounts on demand among
// them. Their mount points are expected: removing the empty directory of one would make its next mount fail.
func (s *Scanner) noteUnmounted() {
	_, err := readFstab(s.cfg.Root, false)
	s.noteUnreadable(FstabFile, err)

	s.unmounted = notMounted(s.cfg.Root, s.mounts, OnDemand(s.cfg.Root))
	s.absent = notMounted(s.cfg.Root, s.mounts, fstabPoints(s.cfg.Root, func(FstabEntry) bool { return true }))

	for _, point := range s.absent {
		s.noteExpected(point, "mount point of /etc/fstab, not mounted")
	}
}

// noteUnreadable notes name, a file or a directory of the configuration, when err tells that it is there but could not
// be read.
func (s *Scanner) noteUnreadable(name string, err error) {
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.unreadable = append(s.unreadable, name)
	}
}

// notMounted are the points, mount points of the fstab of root, that mounts, the mount table within the tree, lacks;
// without a mount table, none of them counts as mounted. They are told with their links resolved, as the mount table
// tells them: mount follows a point written through a link.
func notMounted(root *fsroot.Root, mounts map[string]string, points []string) []string {
	var absent []string

	for _, point := range points {
		point = root.RealDir(point)
		if _, mounted := mounts[point]; !mounted {
			absent = append(absent, point)
		}
	}

	return absent
}

// mountPoints are the file system types of the mounts within the tree, by where they are mounted in it.
func mountPoints(root *fsroot.Root, mounts []Mount) map[string]string {
	points := make(map[string]string, len(mounts))

	for _, mount := range mounts {
		inside, within := root.Inside(mount.Point)
		if within {
			// A later mount on the same point hides the earlier one.
			points[inside] = mount.FSType
		}
	}

	return points
}

// String is the name of an event kind, as JSON reports write it.
func (k EventKind) String() string {
	switch k {
	case EventLost:
		return "lost"
	case EventPruned:
		return "pruned"
	case EventSkippedMount:
		return "skipped_mount"
	case EventError:
		return "error"
	default:
		return fmt.Sprintf("event(%d)", k)
	}
}

// String is the name of a lost path type, as reports print it.
func (t Type) String() string {
	switch t {
	case TypeFile:
		return "file"
	case TypeDir:
		return "dir"
	case TypeSymlink:
		return "symlink"
	case TypeBroken:
		return "broken"
	case TypeSpecial:
		return "special"
	default:
		return fmt.Sprintf("type(%d)", t)
	}
}

// compile reads the path filters of dpkg where dpkg keeps the packages, and compiles the rules for the system.
func (s *Scanner) compile(database installed.Database) error {
	if database.Portage == nil {
		excluded, err := dpkg.Excluded(s.cfg.Root)
		if err != nil {
			return err
		}

		s.excluded = excluded

		if database.Release.Is("ubuntu") {
			s.excluded = func(name string) bool { return excluded(name) || s.inLanguagePack(name) }
		}
	}

	s.set = rules.Compile(s.cfg.Rules, rules.Env{
		Installed: s.index.Installed, RealDir: s.cfg.Root.RealDir, Versions: InstalledVersions(s.index.Packages()),
		OS: database.Release.Matches, Init: s.info.Init,
	})

	return nil
}

// noteOpenFiles reads what processes hold open, for Config.InUse, and takes what services hold as recorded, for
// Config.AcceptOpen.
func (s *Scanner) noteOpenFiles() {
	accept := s.cfg.AcceptOpen && !s.cfg.Strict
	if !s.cfg.InUse && !accept {
		return
	}

	open := readOpenFiles(s.cfg.Root, s.index, accept, false)
	if s.cfg.InUse {
		s.open = open
	}

	s.noteAccepted(open.accepted)
}
