package lostfiles

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/pkgdb"
)

const (
	// maxInitFile bounds a file of the init system read for the paths it names: scripts and units are small.
	maxInitFile = 1 << 20
	// initDepth is how many directories below one of initDirs hold its files, as /etc/runlevels/default/sshd and
	// /etc/systemd/system/sshd.service.d/override.conf.
	initDepth = 2
	// deletedRoot ends the root of a bind mount whose directory was deleted: it shows nothing that a path holds.
	deletedRoot = "//deleted"
	sysBlock    = "/sys/block"
	// nfsExports lists what the NFS server of the kernel exports while it runs, one line for each client. It holds only
	// what the clients asked for in the last half hour; nfs-utils keeps all the exports in nfsTable.
	nfsExports = procDir + "/fs/nfs/exports"
	nfsTable   = "/var/lib/nfs/etab"
)

// ErrInUse reports a lost path that the system uses: Remove leaves it, and a UseError tells what uses it.
var ErrInUse = errors.New("in use")

// pathToken is an absolute path that a line of a script or a unit names: after a character that does not continue
// a name or a variable, so that "-/usr/bin/foo" of ExecStart names /usr/bin/foo and "${dir}/foo" names nothing, or
// after a short option, as "-d/var/lib/foo".
var pathToken = regexp.MustCompile(`(?:^|[^\w.~})$/]|(?:^|[\s"'=])-\w)(/[\w.+@%~/-]*)`)

var (
	// tokenPath is a path that pathToken finds whole.
	tokenPath = regexp.MustCompile(`^[\w.+@%~/-]*$`)
	// nameGoesOn starts what follows a name in a line when the name there is a longer one.
	nameGoesOn = regexp.MustCompile(`^\.?[\w+@%~\pL\pN-]`)
	// escapedChar is a character as a unit writes it, as \x20 for a space, or as fstab does, as \040, or as a shell
	// does, after a backslash.
	escapedChar = regexp.MustCompile(`\\(?:x[0-9A-Fa-f]{2}|[0-7]{3}|.)`)
	// remoteSource is what a line of fstab mounts from a server, as 192.0.2.1:/srv, whose path is none of this system.
	remoteSource = regexp.MustCompile(`(?m)^[ \t]*[^#/\s][^/\s]*:/\S*`)
)

// UseError tells what uses a lost path that Remove does not delete.
type UseError struct {
	Path string
	// Reasons say what uses it, or a path below it, one each.
	Reasons []string
}

func (e *UseError) Error() string {
	return e.Path + ": " + ErrInUse.Error() + ": " + strings.Join(e.Reasons, "; ")
}

func (*UseError) Unwrap() error {
	return ErrInUse
}

// uses tells what uses name, a lost path that is a directory when isDir, or a path below it, as the system is now:
// mounts, the kernel, the processes of <root>/proc and the services of OpenRC and systemd. Apart, as unused, it tells
// what services that neither run nor start name: they keep nothing.
func (s *Scanner) uses(ctx context.Context, name string, isDir bool) ([]string, []string, error) {
	// The mount table is read again, since a mount may come after the scan.
	mounts, err := s.mountsNow()
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}

	reasons := s.mountUses(mounts, name)

	// What uses another path where a bind mount shows name, as /var/www/x when /var/www shows the directory that
	// holds it, uses name.
	shown := append([]string{name}, s.aliases(mounts, name)...)

	for _, other := range shown {
		kernel, err := kernelUses(s.cfg.Root, other)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w: %w", name, ErrUnchecked, err)
		}

		reasons = append(reasons, kernel...)

		mounted, err := fstabUses(s.cfg.Root, other)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w: %w", name, ErrUnchecked, err)
		}

		if mounted != "" {
			reasons = append(reasons, mounted)
		}
	}

	reasons = append(reasons, s.heldReasons(shown, isDir)...)

	var unused []string

	known := map[service]string{}

	for _, other := range shown {
		used, idle, err := s.initUses(ctx, other, known)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w: %w", name, ErrUnchecked, err)
		}

		reasons = append(reasons, used...)
		unused = append(unused, idle...)
	}

	return reasons, unused, nil
}

// mountsNow is the mount table, or none where there is none, as in a chroot without /proc: the devices tell the mounts
// there. One that cannot be read is an error, since it may hold a bind mount, which no device tells.
func (s *Scanner) mountsNow() ([]Mount, error) {
	table := cmp.Or(s.cfg.MountInfo, DefaultMountInfo)

	mounts, read := ReadMountTable(table)
	if read {
		return mounts, nil
	}

	_, err := os.Stat(table)
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the mount table %s cannot be read", ErrUnchecked, table)
	}

	return nil, nil
}

// heldReasons tells the processes that hold one of names open, or with isDir a path below one, once each.
//
// The kernel tells the paths that processes hold as the running system sees them: with --root, below the directory
// of the tree. Those of the tree itself count too, at worst for a path of the running system alike, and so do the
// processes of other mount namespaces, as the services that systemd runs with PrivateTmp or ProtectSystem: a path
// they see alike is worth a refusal.
func (s *Scanner) heldReasons(names []string, isDir bool) []string {
	open := readOpenFiles(s.cfg.Root, s.index, false, true)

	var processes []Process

	for _, name := range names {
		processes = append(processes, open.held(name, isDir)...)

		if host := s.cfg.Root.Host(name); host != name {
			processes = append(processes, open.held(host, isDir)...)
		}
	}

	var reasons []string

	seen := map[int]bool{}

	for _, process := range processes {
		if !seen[process.PID] {
			seen[process.PID] = true
			reasons = append(reasons, "held open by "+cmp.Or(process.Comm, path.Base(process.Exe))+" (pid "+
				strconv.Itoa(process.PID)+")"+s.descriptorDetail(process.PID, names, isDir))
		}
	}

	return reasons
}

// Look up access only for a refusal. A descriptor that has closed since the check, a working directory
// or a mapping still blocks removal. Prefer a writer when the same process also reads other files.
func (s *Scanner) descriptorDetail(pid int, names []string, isDir bool) string {
	dir := path.Join(procDir, strconv.Itoa(pid))
	detail := ""

	for fd, target := range openDescriptors(s.cfg.Root, dir, "", nil) {
		name := inTree(s.cfg.Root, target)
		if !slices.Contains(names, name) && (!isDir || !fsroot.WithinAny(name, names...)) {
			continue
		}

		flags, known := descriptorFlags(s.cfg.Root, dir, fd)
		if !known {
			continue
		}

		suffix := ": " + strconv.Quote(name)

		switch {
		case flags&unix.O_PATH != 0:
			detail = suffix + " (path only)"
		case flags&unix.O_ACCMODE == unix.O_RDWR:
			return suffix + " (read/write)"
		case flags&unix.O_ACCMODE == unix.O_WRONLY:
			return suffix + " (write only)"
		case flags&unix.O_ACCMODE == unix.O_RDONLY:
			detail = suffix + " (read only)"
		}
	}

	return detail
}

// aliases are the other paths of the tree where mounts show name: a bind mount of a directory that holds it, or
// another mount of its whole file system.
func (s *Scanner) aliases(mounts []Mount, name string) []string {
	host := s.cfg.Root.Host(name)

	var holder *Mount

	// A later mount on the same point hides the earlier one.
	for position, mount := range mounts {
		if fsroot.Within(host, mount.Point) && (holder == nil || len(mount.Point) >= len(holder.Point)) {
			holder = &mounts[position]
		}
	}

	if holder == nil {
		return nil
	}

	var aliases []string

	inside := path.Join(holder.Root, strings.TrimPrefix(host, holder.Point))

	for _, mount := range mounts {
		if mount.Device != holder.Device || !fsroot.Within(inside, mount.Root) {
			continue
		}

		alias, inTree := s.cfg.Root.Inside(path.Join(mount.Point, strings.TrimPrefix(inside, mount.Root)))
		if inTree && alias != name {
			aliases = append(aliases, alias)
		}
	}

	return aliases
}

// subject names named in a reason about name: "it", or the path below it.
func subject(named, name string) string {
	if named == name {
		return "it"
	}

	return named + " below it"
}

// mountUses tells the mounts of mounts at name or below it, and the bind mounts that show name, or a directory below
// it, at another path too: deleting it would empty what that path shows. Without a mount table, a mount below a
// directory is still told by its device.
func (s *Scanner) mountUses(mounts []Mount, name string) []string {
	points := mountPoints(s.cfg.Root, mounts)

	var reasons []string

	for _, point := range slices.Sorted(maps.Keys(points)) {
		if fsroot.Within(point, name) {
			reasons = append(reasons, subject(point, name)+" is a mount point ("+points[point]+")")
		}
	}

	for _, mount := range mounts {
		source, bound := bindSource(mounts, mount)
		if !bound {
			continue
		}

		source, within := s.cfg.Root.Inside(source)
		if !within || !fsroot.Within(source, name) {
			continue
		}

		reasons = append(reasons, subject(source, name)+" shows at "+inTree(s.cfg.Root, mount.Point)+
			" too, by a bind mount")
	}

	return reasons
}

// bindSource is the path on the running system of the directory that bind shows, when it is a bind mount of a
// directory: its root, below the mount of its file system with the closest root above it. That root is not "/" when
// the system mounts a subvolume of btrfs, as / from /@, or a container its own part of a file system.
func bindSource(mounts []Mount, bind Mount) (string, bool) {
	if bind.Root == "/" || strings.HasSuffix(bind.Root, deletedRoot) {
		return "", false
	}

	var source *Mount

	for position, other := range mounts {
		if other.Device == bind.Device && other.Root != bind.Root && fsroot.Within(bind.Root, other.Root) &&
			(source == nil || len(other.Root) > len(source.Root)) {
			source = &mounts[position]
		}
	}

	if source == nil {
		return "", false
	}

	return path.Join(source.Point, strings.TrimPrefix(bind.Root, source.Root)), true
}

// kernelUses tells the active swap files, the files behind loop devices and the directories that the NFS server
// exports that are name or below it: the kernel holds them without a descriptor that /proc shows. Deleting a swap
// file fails, and would stop a directory half deleted; an export would go from under its clients. What tells them but
// cannot be read is an error.
func kernelUses(root *fsroot.Root, name string) ([]string, error) {
	var reasons []string

	for _, uses := range []func(*fsroot.Root, string) ([]string, error){nfsUses, swapUses, loopUses} {
		found, err := uses(root, name)
		if err != nil {
			return nil, err
		}

		reasons = append(reasons, found...)
	}

	return reasons, nil
}

// swapUses tells the active swap files that are name or below it. /proc/swaps escapes the path as the mount table
// does; a partition has the type "partition".
func swapUses(root *fsroot.Root, name string) ([]string, error) {
	swaps, err := readPresent(root, procDir+"/swaps", smallLimit)
	if err != nil {
		return nil, err
	}

	var reasons []string

	for line := range strings.Lines(string(swaps)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "file" {
			continue
		}

		file, err := unescapeMount(fields[0])
		if err == nil && fsroot.Within(inTree(root, file), name) {
			reasons = append(reasons, subject(inTree(root, file), name)+" is an active swap file")
		}
	}

	return reasons, nil
}

// loopUses tells the files behind loop devices that are name or below it.
func loopUses(root *fsroot.Root, name string) ([]string, error) {
	entries, err := readDirPresent(root, sysBlock)
	if err != nil {
		return nil, err
	}

	var reasons []string

	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "loop") {
			continue
		}

		backing, err := readPresent(root, path.Join(sysBlock, entry.Name(), "loop/backing_file"), smallLimit)
		if err != nil {
			return nil, err
		}

		file := strings.TrimSuffix(string(backing), "\n")
		if strings.HasPrefix(file, "/") && fsroot.Within(inTree(root, file), name) {
			reasons = append(reasons, subject(inTree(root, file), name)+" backs /dev/"+entry.Name())
		}
	}

	return reasons, nil
}

// readPresent is readSmall for what tells whether the system uses a path: a file that is missing tells of no use, but
// one that cannot be read is an error, since it may tell one.
func readPresent(root *fsroot.Root, name string, limit int64) ([]byte, error) {
	content, err := root.ReadFileLimit(name, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return content, err
}

// readDirPresent lists the directory name as readPresent reads a file.
func readDirPresent(root *fsroot.Root, name string) ([]fs.DirEntry, error) {
	entries, err := root.ReadDir(name)
	if fsroot.Absent(err) {
		return nil, nil
	}

	return entries, err
}

// inTree is the path within root of file, a path of the running system as the kernel tells it, or file itself when
// it lies outside root.
func inTree(root *fsroot.Root, file string) string {
	if inside, within := root.Inside(file); within {
		return inside
	}

	return file
}

// nfsUses tells the directories that the NFS server exports that are name or below it, once each. The kernel and
// nfs-utils escape their paths as the mount table does.
func nfsUses(root *fsroot.Root, name string) ([]string, error) {
	kernel, kernelErr := readPresent(root, nfsExports, mapsLimit)
	table, tableErr := readPresent(root, nfsTable, mapsLimit)

	err := errors.Join(kernelErr, tableErr)
	if err != nil {
		return nil, err
	}

	var reasons []string

	seen := map[string]bool{}

	for line := range strings.Lines(string(slices.Concat(kernel, table))) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}

		exported, err := unescapeMount(fields[0])
		if err != nil || seen[exported] || !fsroot.Within(inTree(root, exported), name) {
			continue
		}

		seen[exported] = true
		reasons = append(reasons, subject(inTree(root, exported), name)+" is exported by the NFS server")
	}

	return reasons, nil
}

// initDirs are where OpenRC and systemd find the services, their settings and the links that start them. Those of
// /etc/default, which the services of Debian read, also belong to programs that are no service, as those of grub, so
// they always count.
func initDirs() []initDir {
	return []initDir{
		{path: initsys.Scripts, init: initOpenRC},
		{path: initsys.Settings, init: initOpenRC},
		{path: "/etc/default", init: ""},
		{path: initsys.LocalScripts, init: initOpenRC},
		{path: initsys.Runlevels, init: initOpenRC},
		{path: initsys.Units, init: initSystemd},
		{path: "/etc/systemd/user", init: ""},
		{path: initsys.SystemdBooted, init: initSystemd},
		{path: "/run/systemd/transient", init: initSystemd},
		{path: "/run/systemd/generator", init: initSystemd},
		{path: "/run/systemd/generator.early", init: initSystemd},
		{path: "/run/systemd/generator.late", init: initSystemd},
		{path: "/usr/local/lib/systemd/system", init: initSystemd},
		{path: "/usr/lib/systemd/system", init: initSystemd},
		{path: "/usr/lib/systemd/user", init: ""},
		{path: "/lib/systemd/system", init: initSystemd},
		{path: "/lib/systemd/user", init: ""},
	}
}

// initUses tells the files of OpenRC and systemd that name name, or a path below it, and their links that lead
// there, as that of a runlevel to an init script: a service needs it, under either init system. A file that is
// name, or below it, goes with it. Those of a service that neither runs nor starts, as idle tells with known, come
// apart as unused: they keep nothing, but whoever starts the service again needs the path back. A file that cannot be
// read is an error, since it may name name.
func (s *Scanner) initUses(ctx context.Context, name string, known map[service]string) ([]string, []string, error) {
	var used, unused []string

	seen := map[string]bool{}

	for _, dir := range initDirs() {
		// On a merged-usr system, /lib/systemd/system is /usr/lib/systemd/system.
		resolved := s.cfg.Root.RealDir(dir.path)
		if seen[resolved] {
			continue
		}

		seen[resolved] = true

		uses, err := initDirUses(s.cfg.Root, resolved, name, initDepth)
		if err != nil {
			return nil, nil, err
		}

		for _, use := range uses {
			svc, served := serviceOf(dir, resolved, use.file)

			why := ""
			if served {
				why = s.idle(ctx, svc, known)
			}

			if why == "" {
				used = append(used, use.reason)
			} else {
				unused = append(unused, use.reason+", but "+why)
			}
		}
	}

	return used, unused, nil
}

// initDirUses tells which files of dir, and of its directories depth levels below, name name.
func initDirUses(root *fsroot.Root, dir, name string, depth int) ([]initUse, error) {
	entries, err := readDirPresent(root, dir)
	if err != nil {
		return nil, err
	}

	var uses []initUse

	for _, entry := range entries {
		file := path.Join(dir, entry.Name())

		var (
			found []initUse
			err   error
		)

		switch {
		case fsroot.Within(file, name):
		case entry.Type()&fs.ModeSymlink != 0:
			found, err = initLinkUses(root, file, name)
		case entry.IsDir():
			if depth > 0 {
				found, err = initDirUses(root, file, name, depth-1)
			}
		case entry.Type().IsRegular():
			found, err = initFileUses(root, file, name)
		}

		if err != nil {
			return nil, err
		}

		uses = append(uses, found...)
	}

	return uses, nil
}

// initLinkUses tells how file, a link in one of initDirs, uses name: it leads there, or to a file that names it, as
// the link that "systemctl link" makes to a unit kept elsewhere. A file of initDirs is read where it is.
func initLinkUses(root *fsroot.Root, file, name string) ([]initUse, error) {
	target, err := root.Readlink(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	uses := []initUse{{file: file, reason: file + " links to " + target}}

	linked := pkgdb.LinkTarget(root, file, target)
	if fsroot.Within(linked, name) {
		return uses, nil
	}

	resolved, err := root.Realpath(file)

	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, fsroot.ErrLoop):
		// A link that leads nowhere names nothing.
		return nil, nil
	case err != nil:
		return nil, err
	case fsroot.Within(resolved, name):
		return uses, nil
	case slices.ContainsFunc(initDirs(), func(dir initDir) bool {
		resolvedDir := root.RealDir(dir.path)

		return fsroot.Within(linked, resolvedDir) || fsroot.Within(resolved, resolvedDir)
	}):
		return nil, nil
	}

	info, err := root.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}

	return initFileUses(root, file, name)
}

// initFileUses tells how file, a script, a unit or their settings, names name.
func initFileUses(root *fsroot.Root, file, name string) ([]initUse, error) {
	reason, err := namedIn(root, file, name)
	if err != nil || reason == "" {
		return nil, err
	}

	return []initUse{{file: file, reason: reason}}, nil
}

// namedIn tells the first line of file that names name, or a path below it, as "file:line names path", and how many
// more do; or is empty. Comments, the lines that start with "#" or ";", name nothing.
func namedIn(root *fsroot.Root, file, name string) (string, error) {
	content, err := readPresent(root, file, maxInitFile)

	return namedLines(root, file, string(content), name), err
}

// fstabUses is namedIn for fstab, as for a swap file that is off or an image that is not mounted, which the next boot
// needs.
func fstabUses(root *fsroot.Root, name string) (string, error) {
	content, err := readPresent(root, FstabFile, maxInitFile)

	return namedLines(root, FstabFile, remoteSource.ReplaceAllString(string(content), "remote"), name), err
}

// namedLines tells the lines of content, that of file, as namedIn.
func namedLines(root *fsroot.Root, file, content, name string) string {
	var (
		first        string
		number, more int
	)

	for line := range strings.Lines(content) {
		number++

		text := strings.TrimSpace(line)
		if text == "" || text[0] == '#' || text[0] == ';' {
			continue
		}

		named := namedPath(root, text, name)
		if named == "" && !tokenPath.MatchString(name) {
			named = cmp.Or(namedWhole(root, text, name), namedWhole(root, unescaped(text), name))
		}

		switch {
		case named == "":
		case first == "":
			first = file + ":" + strconv.Itoa(number) + " names " + named
		default:
			more++
		}
	}

	switch more {
	case 0:
		return first
	case 1:
		return first + " (and 1 more line)"
	default:
		return first + " (and " + strconv.Itoa(more) + " more lines)"
	}
}

// namedPath is the first path that line names that is name or below it, as written, or empty. A path names it also
// through the links of its directories, as /sbin/foo names /usr/bin/foo on a merged-usr system.
func namedPath(root *fsroot.Root, line, name string) string {
	for _, match := range pathToken.FindAllStringSubmatch(line, -1) {
		// A sentence may end after the path, as in a message of the script; "/." and ".." name directories.
		sentence := match[1]
		if strings.HasSuffix(sentence, ".") && !strings.HasSuffix(sentence, "/.") &&
			!strings.HasSuffix(sentence, "..") {
			sentence = strings.TrimSuffix(sentence, ".")
		}

		for _, token := range []string{match[1], sentence} {
			named := fsroot.Clean(token)
			if fsroot.Within(named, name) || fsroot.Within(pkgdb.Canonical(root, named), name) {
				return named
			}
		}
	}

	return ""
}

// namedWhole is name as line names it, or a path below it, when name holds a character that pathToken takes for the
// end of a path, as a space, or empty. Only what is looked for tells there where the path ends.
func namedWhole(root *fsroot.Root, line, name string) string {
	last := "/" + path.Base(name)

	for _, match := range pathToken.FindAllStringSubmatchIndex(line, -1) {
		// The path starts where the group of pathToken does.
		text := line[match[2]:]

		for end := 0; ; {
			position := strings.Index(text[end:], last)
			if position < 0 {
				break
			}

			end += position + len(last)

			named := fsroot.Clean(text[:end])
			if !nameGoesOn.MatchString(text[end:]) && (named == name || pkgdb.Canonical(root, named) == name) {
				return named
			}
		}
	}

	return ""
}

// unescaped is line with the characters that escapedChar finds as they are.
func unescaped(line string) string {
	return escapedChar.ReplaceAllStringFunc(line, func(escaped string) string {
		digits, base := escaped[1:], 8
		if hex, found := strings.CutPrefix(digits, "x"); found {
			digits, base = hex, 16
		}

		code, err := strconv.ParseUint(digits, base, 8)
		if err != nil || len(digits) == 1 {
			return escaped[1:]
		}

		return string([]byte{byte(code)})
	})
}
