package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"iter"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/pkgdb"
)

// walk is what the walk of the file systems found.
type walk struct {
	// err tells why the walk stopped, such as a cancellation.
	err error
	// owned counts the files of each UID, which tells what a removed account still owns.
	owned map[uint32]int
	// closed is the directory that holds the path being walked and that others cannot enter, or empty: what it
	// holds is no one else's to write.
	closed string
	// unowned are the paths whose user or group has no account.
	unowned pathGroups
	// writable are the regular files that everyone can write, and the directories without the sticky bit, that
	// others can reach.
	writable pathGroups
	// setuid are the regular files with the setuid or setgid bit, and capable those that someone can run with file
	// capabilities.
	setuid  []privilegedFile
	capable []privilegedFile
	// inert are the mount points of the file systems walked, and whether they are mounted nosuid or noexec.
	inert map[string]bool
	// mounts are the mount points that hold the path being walked, the innermost last.
	mounts []string
	// inertSetuid counts the setuid and setgid files on a file system mounted nosuid or noexec: the kernel ignores
	// the bit, or runs nothing there. inertCapable counts so the files with capabilities, which it ignores as well.
	inertSetuid  int
	inertCapable int
	files        int
	unreadable   int
}

// pathGroups are the paths of a problem that the walk found, depth first, as few as tell them: a directory stands
// for the paths below it with the same problem, and a file for those that follow it in its directory.
type pathGroups struct {
	list []pathGroup
	// open are the indexes in list of the directories that hold the path being walked.
	open []int
}

// pathGroup is a path with a problem, and the paths with the same kind of problem, by key, that it stands for.
type pathGroup struct {
	name, key, problem string
	below, siblings    int
	dir                bool
}

// privilegedFile is a file that runs with rights that its user does not have: setuid, setgid, or with the
// capabilities that caps words.
type privilegedFile struct {
	info fs.FileInfo
	name string
	caps string
}

// skippedFS are the file systems whose files are no files of the system: the virtual ones of the kernel, those of
// FUSE, which root may not read, and those of the network, which belong to other systems.
func skippedFS(fsType string) bool {
	return networkFS(fsType) || strings.HasPrefix(fsType, "fuse.") || slices.Contains([]string{
		procFS, sysFS, "devtmpfs", "devpts", "cgroup", "cgroup2", "securityfs", "debugfs", "tracefs", "pstore",
		"bpf", "configfs", "fusectl", "fuse", "mqueue", "hugetlbfs", "efivarfs", "binfmt_misc", "autofs", "nsfs",
		"rpc_pipefs", "nfsd", "selinuxfs", "overlay",
	}, fsType)
}

func newWalk(inert map[string]bool, err error) *walk {
	return &walk{
		err: err, owned: map[uint32]int{}, unowned: pathGroups{list: nil, open: nil}, setuid: nil, capable: nil,
		writable: pathGroups{list: nil, open: nil}, closed: "", files: 0, unreadable: 0, inert: inert, mounts: nil,
		inertSetuid: 0, inertCapable: 0,
	}
}

// walk walks the local file systems of the system, and notes the files that the checks of the walk report.
func (a *audit) walk(ctx context.Context) *walk {
	leave, inert, later, mountErr := a.leftOut()
	walked := newWalk(inert, mountErr)

	if walked.err != nil {
		return walked
	}

	var start string

	visited := map[[2]uint64]bool{}
	pending := make([]fileRead, 0, batchSize)

	visit := func(host string, entry fs.DirEntry, err error) error {
		// The walk stays within the tree.
		name, _ := a.root.Inside(host)

		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			walked.unread(err)

			return nil
		case entry.IsDir() && host != start && (leave[name] != "" || rootlessStorage(name)):
			return filepath.SkipDir
		}

		if !entry.IsDir() {
			pending = append(pending, fileRead{name: name, entry: entry, info: nil, err: nil})
			if len(pending) < batchSize {
				return nil
			}
		}

		a.noteFiles(ctx, walked, pending)
		pending = pending[:0]

		if !entry.IsDir() {
			return ctx.Err()
		}

		return a.noteDirectory(walked, name, entry, visited)
	}

	for _, point := range append([]string{"/"}, later...) {
		start = filepath.Clean(a.root.Host(point))
		walked.closed = a.closedAbove(point)

		err := filepath.WalkDir(start, visit)

		a.noteFiles(ctx, walked, pending)
		pending = pending[:0]

		walked.err = cmp.Or(err, ctx.Err())
		if walked.err != nil {
			break
		}
	}

	return walked
}

func (a *audit) noteDirectory(walked *walk, name string, entry fs.DirEntry, visited map[[2]uint64]bool) error {
	info, err := entry.Info()
	if err != nil {
		walked.unread(err)

		return nil
	}

	// A directory mounted twice, by a bind mount, is walked once.
	if stat, isStat := info.Sys().(*syscall.Stat_t); isStat {
		key := [2]uint64{stat.Dev, stat.Ino}
		if visited[key] {
			return filepath.SkipDir
		}

		visited[key] = true
	}

	a.note(walked, name, info)

	return nil
}

const batchSize = 512

type fileRead struct {
	entry fs.DirEntry
	info  fs.FileInfo
	err   error
	name  string
}

// noteFiles overlaps metadata reads in large directories. The mount and permission checks and the grouping
// of findings depend on depth-first order, so only the reads run concurrently.
func (a *audit) noteFiles(ctx context.Context, walked *walk, files []fileRead) {
	const (
		threshold = 64
		readers   = 8
	)

	read := func(index int) {
		files[index].info, files[index].err = files[index].entry.Info()
	}

	if len(files) >= threshold {
		parallel.Each(ctx, readers, len(files), read)
	}

	for index := range files {
		if ctx.Err() != nil {
			return
		}

		if len(files) < threshold {
			read(index)
		}

		file := &files[index]
		if file.err != nil {
			walked.unread(file.err)
		} else {
			a.note(walked, file.name, file.info)
		}
	}
}

// closedAbove is the outermost directory above dir that others cannot enter, or empty.
func (a *audit) closedAbove(dir string) string {
	for above := range ancestors(dir) {
		info, err := a.root.Lstat(above)
		if err == nil && info.IsDir() && info.Mode().Perm()&othersSearch == 0 {
			return above
		}
	}

	return ""
}

// ancestors are the directories above dir, the outermost first.
func ancestors(dir string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for index := 1; index < len(dir); index++ {
			if dir[index] == '/' && !yield(dir[:index]) {
				return
			}
		}
	}
}

// leftOut are the directories that the walk does not enter, with why: the mount points of skipped file systems,
// /proc and /sys whatever the mount table says, and the excluded directories; the mount points of the others, with
// whether they are mounted nosuid or noexec; and the mount points to walk after the rest, the outermost first.
func (a *audit) leftOut() (map[string]string, map[string]bool, []string, error) {
	leave := map[string]string{}
	inert := map[string]bool{}

	points, shown, err := a.shownMounts()
	if err != nil {
		return nil, nil, nil, err
	}

	// The walk enters each directory once. A file system mounted twice, as a bind mount does, is walked where it is
	// mounted closest to the root, as /usr rather than the /usr of a chroot, or the files on it would be told by a
	// path that no package installed, and with the options of the other mount, such as nosuid.
	closest := map[string]string{}

	for _, point := range points {
		mount := shown[point]

		if skippedFS(mount.FSType) {
			leave[point] = mount.FSType

			continue
		}

		inert[point] = mount.Option("nosuid") || mount.Option("noexec")

		if other, found := closest[mount.Device]; !found || depth(point) < depth(other) {
			closest[mount.Device] = point
		}
	}

	for _, point := range points {
		if mount := shown[point]; !skippedFS(mount.FSType) && closest[mount.Device] != point {
			leave[point] = mountedElsewhere
		}
	}

	later := a.later(points, shown, leave)

	leave[procDir] = procFS
	leave[sysDir] = sysFS

	for _, dir := range a.exclude {
		leave[dir] = "excluded"
	}

	return leave, inert, later, nil
}

// later are the mount points of points, which show the mounts of shown, that the walk leaves for after the rest, the
// outermost first: those that leave tells mounted elsewhere, and those of a local file system mounted within a
// skipped one, as the tmpfs of /dev/shm within the devtmpfs of /dev.
func (a *audit) later(points []string, shown map[string]lostfiles.Mount, leave map[string]string) []string {
	var later []string

	for _, point := range points {
		if !skippedFS(shown[point].FSType) && !a.excluded(point) &&
			(leave[point] == mountedElsewhere || skippedAbove(leave, point)) {
			later = append(later, point)
		}
	}

	slices.SortStableFunc(later, func(one, other string) int { return depth(one) - depth(other) })

	return later
}

// shownMounts are the mount points within the system, in the order of the mount table, and the mount that each
// shows. A mount over another one on the same point comes after it, and hides it: a file system that systemd mounts
// over its automount, on the first access, is walked.
func (a *audit) shownMounts() ([]string, map[string]lostfiles.Mount, error) {
	shown := map[string]lostfiles.Mount{}

	mounts, err := a.mounts()
	if err != nil {
		return nil, nil, err
	}

	var points []string

	for _, mount := range mounts {
		inside, within := a.root.Inside(mount.Point)
		if !within {
			continue
		}

		if _, seen := shown[inside]; !seen {
			points = append(points, inside)
		}

		shown[inside] = mount
	}

	return points, shown, nil
}

// mountedElsewhere is why the walk leaves a mount point for after the rest: its file system is mounted closer to
// the root too.
const mountedElsewhere = "mounted elsewhere"

// excluded tells whether the walk leaves out dir whatever is mounted there: it lies within /proc, /sys or a
// directory of audit_exclude.
func (a *audit) excluded(dir string) bool {
	return fsroot.WithinAny(dir, procDir, sysDir) || fsroot.WithinAny(dir, a.exclude...)
}

// skippedAbove tells whether the walk leaves out a directory above point, by leave. One mounted elsewhere counts
// too: its own later walk stops at once when the directory it shows was walked already, as that of a bind mount
// was, so it never reaches what is mounted within it.
func skippedAbove(leave map[string]string, point string) bool {
	for above := range ancestors(point) {
		if leave[above] != "" {
			return true
		}
	}

	return false
}

// depth is how many directories hold dir.
func depth(dir string) int {
	if dir == "/" {
		return 0
	}

	return strings.Count(dir, "/")
}

// mounts is the mount table of the running system, or none when the file does not exist (as in synthetic tests).
func (a *audit) mounts() ([]lostfiles.Mount, error) {
	mounts, err := lostfiles.ReadMounts(a.sys.mountInfo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return mounts, err
}

// rootlessStorage tells whether dir holds the containers that podman or docker keep in a home, without root: their
// files belong to the subordinate IDs of its account, which have no account of their own.
func rootlessStorage(dir string) bool {
	return strings.HasSuffix(dir, "/.local/share/containers") || strings.HasSuffix(dir, "/.local/share/docker")
}

// unread counts a path that the walk could not read, for err, and goes on with the others. A path that went away
// since its directory was listed, as the files of /tmp or of a build do, is no path to read.
func (w *walk) unread(err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		w.unreadable++
	}
}

// note notes what the checks of the walk report of the file name.
func (a *audit) note(walked *walk, name string, info fs.FileInfo) {
	walked.files++

	uid, gid := a.sys.owner(info)
	walked.owned[uid]++

	a.noteOwner(walked, name, info.Mode(), uid, gid)
	walked.noteMode(name, info)
	a.noteCapabilities(walked, name, info)
}

// noteCapabilities notes the regular file name, described by info, that someone can run and that has file
// capabilities, or only counts it on a file system mounted nosuid or noexec, where the kernel ignores them. A file
// that no one can run gets no rights from them.
func (a *audit) noteCapabilities(walked *walk, name string, info fs.FileInfo) {
	if !info.Mode().IsRegular() || info.Mode().Perm()&runBits == 0 {
		return
	}

	value, err := a.sys.capability(a.root.Host(name))

	switch {
	case err != nil:
		walked.unread(err)
	case len(value) == 0:
	case walked.inertMount():
		walked.inertCapable++
	default:
		walked.capable = append(walked.capable, privilegedFile{info: info, name: name, caps: capabilityWords(value)})
	}
}

// ofDynamicUser tells whether id, the owner of name, is one that systemd allots to a service with DynamicUser= while it
// runs, which never has an account: the state, the cache and the logs of the service keep the last one, and systemd
// gives them to the next when the service starts. Anywhere else, a file with such an ID was left behind.
func (a *audit) ofDynamicUser(name string, id uint32) bool {
	const first, last = 61184, 65519

	return id >= first && id <= last && slices.ContainsFunc([]string{"/var/lib", "/var/cache", "/var/log"},
		func(base string) bool { return fsroot.Within(name, path.Join(a.root.RealDir(base), "private")) })
}

// noteOwner notes name, with mode, when its user or group has no account.
func (a *audit) noteOwner(walked *walk, name string, mode fs.FileMode, uid, gid uint32) {
	if a.accounts != nil {
		var ids []string

		if len(a.accounts.uids[uid]) == 0 && !a.ofDynamicUser(name, uid) {
			ids = append(ids, idWord(uidKind, uid))
		}

		if len(a.accounts.gids[gid]) == 0 && !a.ofDynamicUser(name, gid) {
			ids = append(ids, idWord(gidKind, gid))
		}

		if len(ids) > 0 {
			problem := strings.Join(ids, " and ") + " without an account"
			walked.unowned.add(name, problem, problem, mode.IsDir())
		}
	}
}

// noteMode notes name, described by info, when it is setuid or setgid, or when others can reach it and everyone
// can write it.
func (w *walk) noteMode(name string, info fs.FileInfo) {
	if w.closed != "" && !fsroot.Within(name, w.closed) {
		w.closed = ""
	}

	reachable := w.closed == ""

	mode := info.Mode()
	w.enter(name, mode.IsDir())

	if mode.IsDir() && reachable && mode.Perm()&othersSearch == 0 {
		w.closed = name
	}

	if mode.IsRegular() && mode&(fs.ModeSetuid|fs.ModeSetgid) != 0 {
		w.noteSetuid(name, info)
	}

	switch {
	case !reachable || mode&fs.ModeSymlink != 0 || mode.Perm()&othersWrite == 0:
	case mode.IsRegular():
		w.writable.add(name, "", "a file, mode "+octal(mode), false)
	// Others write in a directory only when they can search it too.
	case mode.IsDir() && mode&fs.ModeSticky == 0 && mode.Perm()&othersSearch != 0:
		w.writable.add(name, "", "a directory without the sticky bit, mode "+octal(mode), true)
	}
}

// enter keeps mounts to the mount points that hold name, and adds name when it is a directory that is one.
func (w *walk) enter(name string, dir bool) {
	for len(w.mounts) > 0 && !fsroot.Within(name, w.mounts[len(w.mounts)-1]) {
		w.mounts = w.mounts[:len(w.mounts)-1]
	}

	if _, isMount := w.inert[name]; dir && isMount {
		w.mounts = append(w.mounts, name)
	}
}

// noteSetuid notes the setuid or setgid file name, described by info, or only counts it on a file system mounted
// nosuid or noexec, where it runs with no one's rights: a copy of a system kept there, such as a backup, would bury
// those that matter.
func (w *walk) noteSetuid(name string, info fs.FileInfo) {
	if w.inertMount() {
		w.inertSetuid++

		return
	}

	w.setuid = append(w.setuid, privilegedFile{info: info, name: name, caps: ""})
}

// inertMount tells whether the path being walked lies on a file system mounted nosuid or noexec.
func (w *walk) inertMount() bool {
	return len(w.mounts) > 0 && w.inert[w.mounts[len(w.mounts)-1]]
}

// add notes name, with problem, of the kind key: below a directory noted with the same kind, or after a file of its
// directory noted with it, it counts with them. The walk goes depth first: the directories noted that hold the
// path are the last ones opened, and the files of a directory follow each other.
func (g *pathGroups) add(name, key, problem string, dir bool) {
	for len(g.open) > 0 && !fsroot.Within(name, g.list[g.open[len(g.open)-1]].name) {
		g.open = g.open[:len(g.open)-1]
	}

	for _, index := range slices.Backward(g.open) {
		if holder := &g.list[index]; holder.key == key {
			holder.below++

			return
		}
	}

	if last := len(g.list) - 1; !dir && last >= 0 {
		if previous := &g.list[last]; !previous.dir && previous.key == key &&
			path.Dir(previous.name) == path.Dir(name) {
			previous.siblings++

			return
		}
	}

	g.list = append(g.list, pathGroup{name: name, key: key, problem: problem, below: 0, siblings: 0, dir: dir})

	if dir {
		g.open = append(g.open, len(g.list)-1)
	}
}

// words tell the groups, each a path, its problem and how many paths it stands for.
func (g *pathGroups) words() []string {
	problems := make([]string, 0, len(g.list))

	for _, group := range g.list {
		problem := group.name + ": " + group.problem

		switch {
		case group.below > 0:
			problem += ", and " + cli.Plural(group.below, "path", "paths") + " below it"
		case group.siblings > 0:
			problem += ", and " + cli.Plural(group.siblings, "more file", "more files") + " beside it"
		}

		problems = append(problems, problem)
	}

	return problems
}

// walkSkipped is the finding of a check of the walk when there was none, or when it stopped.
func (a *audit) walkSkipped(name string) (finding, bool) {
	switch {
	case a.walked == nil:
		return found(name, stateSkipped, "--quick leaves out the walk of the file systems", "", nil), true
	case a.walked.err != nil:
		return found(name, stateUnknown, "the walk stopped: "+a.walked.err.Error(), "", nil), true
	default:
		return finding{}, false
	}
}

// walkTally is the finding of a check of the walk: unknown, rather than ok, when some paths could not be read, by
// the walk or, unread more, by the check.
func (a *audit) walkTally(name, okSummary, one, many, hint string, problems []string, unread int) finding {
	result := tally(name, okSummary, one, many, hint, problems)

	if unread += a.walked.unreadable; unread > 0 {
		return incomplete(result, cli.Plural(unread, "path", "paths")+" could not be read")
	}

	return result
}

// unownedFiles tells the files whose user or group has no account: those of a removed package, or unpacked from an
// archive of another system, which an account created later would own.
func (a *audit) unownedFiles() finding {
	const name = "unowned-files"

	if skipped, isSkipped := a.walkSkipped(name); isSkipped {
		return skipped
	}

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	return a.walkTally(name, cli.Plural(a.walked.files, "path", "paths")+" walked, each with its user and group",
		"path", "paths", "give them an owner with chown, or delete them", a.walked.unowned.words(), 0)
}

// setuidFiles tells the setuid and setgid files that no package installed, or whose content differs from what
// their package installed. Packages record no permissions: a file of a package that someone made setuid since
// does not show.
func (a *audit) setuidFiles(ctx context.Context) finding {
	return a.privileged(ctx, privilege{
		words: a.setuidWords,
		files: func(walked *walk) ([]privilegedFile, int) { return walked.setuid, walked.inertSetuid },
		name:  "setuid-files", one: "setuid or setgid file", many: "setuid or setgid files",
		hint:  "reinstall the package of a changed file; chmod u-s,g-s a file that nothing needs",
		inert: "the bit does nothing",
	})
}

// privilege is a kind of file that runs with more rights than those of its user, which the walk finds.
type privilege struct {
	// words tell a file, and files are those of the walk, with how many more are on file systems mounted nosuid or
	// noexec, where inert tells what their privilege does.
	words func(privilegedFile) string
	files func(*walk) ([]privilegedFile, int)
	// name is the name of the check, one and many name the files, and hint tells what to do with them.
	name, one, many, hint, inert string
}

// privileged tells the files of the walk with the privilege that no package installed, or whose content differs
// from what their package installed.
func (a *audit) privileged(ctx context.Context, kind privilege) finding {
	if skipped, isSkipped := a.walkSkipped(kind.name); isSkipped {
		return skipped
	}

	index, err := a.packageIndex(ctx)
	if err != nil {
		return unknown(kind.name, err)
	}

	files, inert := kind.files(a.walked)
	problems, unread := a.unpackaged(ctx, index, files, kind.words)

	result := a.walkTally(kind.name, cli.Plural(len(files), kind.one, kind.many)+", each as its package installed it",
		"file", "files", kind.hint, problems, unread)

	if inert > 0 {
		result.Summary += "; " + strconv.Itoa(inert) + " more on file systems mounted nosuid or noexec, where " +
			kind.inert
	}

	return result
}

// unpackaged words, sorted, the files among files that no package installed, and those whose content differs from
// what their package installed, each after what words tells of it; and how many could not be read.
func (a *audit) unpackaged(ctx context.Context, index *pkgdb.Index, files []privilegedFile,
	words func(privilegedFile) string,
) ([]string, int) {
	var (
		problems []string
		unread   int
	)

	byPackage := map[int][]privilegedFile{}

	for _, file := range files {
		owner, recorded := index.Lookup(file.name)

		switch {
		case !recorded || owner.Flags&pkgdb.FlagObj == 0:
			problems = append(problems, words(file)+", which no package installed")
		case owner.Package != pkgdb.SeveralPackages:
			byPackage[owner.Package] = append(byPackage[owner.Package], file)
		}
	}

	for position, files := range byPackage {
		changed, unreadable := a.changedFiles(ctx, index.Packages()[position], files, words)
		problems = append(problems, changed...)
		unread += unreadable
	}

	slices.Sort(problems)

	return problems, unread
}

// changedFiles words the files of pkg among files whose content differs from what it installed, each after what
// words tells of it, and tells how many of them could not be read, as a file installed 4711 by a user.
func (a *audit) changedFiles(ctx context.Context, pkg pkgdb.Package, files []privilegedFile,
	words func(privilegedFile) string,
) ([]string, int) {
	wanted := map[string]privilegedFile{}
	for _, file := range files {
		wanted[file.name] = file
	}

	verified, err := pkgdb.NewVerifier(a.database.Source).Verify(ctx, pkg, pkgdb.VerifyOptions{
		Skip: func(entry pkgdb.Entry) bool {
			_, isWanted := wanted[pkgdb.Canonical(a.root, entry.Path)]

			return entry.Type != pkgdb.Obj || !isWanted
		},
		NoChecksum: false, NoMTime: true,
	})
	if err != nil {
		return nil, 1
	}

	var (
		problems []string
		unread   int
	)

	for _, difference := range verified.Differences {
		file, isWanted := wanted[pkgdb.Canonical(a.root, difference.Entry.Path)]

		switch {
		case !isWanted:
		case difference.Change == pkgdb.Checksum:
			problems = append(problems, words(file)+", which differs from what "+pkg.String()+" installed")
		case difference.Change == pkgdb.Unreadable:
			unread++
		}
	}

	return problems, unread
}

// setuidWords tells the path of file and as whom it runs.
func (a *audit) setuidWords(file privilegedFile) string {
	uid, gid := a.sys.owner(file.info)

	var roles []string

	if file.info.Mode()&fs.ModeSetuid != 0 {
		roles = append(roles, "setuid "+a.userName(uid))
	}

	if file.info.Mode()&fs.ModeSetgid != 0 {
		roles = append(roles, "setgid "+a.groupName(gid))
	}

	return file.name + ": " + strings.Join(roles, " and ")
}

// worldWritable tells the files that everyone can write, and the directories that everyone can write without the
// sticky bit, which lets anyone delete or replace what others put there.
func (a *audit) worldWritable() finding {
	const name = "world-writable"

	if skipped, isSkipped := a.walkSkipped(name); isSkipped {
		return skipped
	}

	return a.walkTally(name, "no file that everyone can write, and the sticky bit on the directories that everyone "+
		"can write", "path", "paths", "chmod o-w them, or chmod +t a directory that everyone shares",
		a.walked.writable.words(), 0)
}
