package lostfiles

import (
	"cmp"
	"errors"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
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
)

// ErrInUse reports a lost path that the system uses: Remove leaves it, and a UseError tells what uses it.
var ErrInUse = errors.New("in use")

// pathToken is an absolute path that a line of a script or a unit names: after a character that does not continue
// a name or a variable, so that "-/usr/bin/foo" of ExecStart names /usr/bin/foo and "${dir}/foo" names nothing, or
// after a short option, as "-d/var/lib/foo".
var pathToken = regexp.MustCompile(`(?:^|[^\w.~})$/]|(?:^|[\s"'=])-\w)(/[\w.+@%~/-]*)`)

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
// mounts, the kernel, the processes of <root>/proc and the services of OpenRC and systemd.
func (s *Scanner) uses(name string, isDir bool) []string {
	// The mount table is read again, since a mount may come after the scan.
	mounts, _ := readMountTable(cmp.Or(s.cfg.MountInfo, DefaultMountInfo))
	reasons := s.mountUses(mounts, name)

	// What uses another path where a bind mount shows name, as /var/www/x when /var/www shows the directory that
	// holds it, uses name.
	shown := append([]string{name}, s.aliases(mounts, name)...)

	for _, other := range shown {
		reasons = append(reasons, kernelUses(s.cfg.Root, other)...)
	}

	reasons = append(reasons, s.heldReasons(shown, isDir)...)

	for _, other := range shown {
		reasons = append(reasons, initUses(s.cfg.Root, other)...)
	}

	return reasons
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
				strconv.Itoa(process.PID)+")")
		}
	}

	return reasons
}

// aliases are the other paths of the tree where bind mounts of mounts show name, below the directories they show.
func (s *Scanner) aliases(mounts []Mount, name string) []string {
	var aliases []string

	for _, mount := range mounts {
		source, bound := bindSource(mounts, mount)
		if !bound {
			continue
		}

		source, sourceInTree := treePath(s.cfg.Root.Dir(), source)
		target, targetInTree := treePath(s.cfg.Root.Dir(), mount.Point)

		if sourceInTree && targetInTree && source != name && fsroot.Within(name, source) {
			aliases = append(aliases, path.Join(target, strings.TrimPrefix(name, source)))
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

		source, inTree := treePath(s.cfg.Root.Dir(), source)
		if !inTree || !fsroot.Within(source, name) {
			continue
		}

		target := mount.Point
		if inside, within := treePath(s.cfg.Root.Dir(), mount.Point); within {
			target = inside
		}

		reasons = append(reasons, subject(source, name)+" shows at "+target+" too, by a bind mount")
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

// kernelUses tells the active swap files and the files behind loop devices that are name or below it: the kernel
// holds them without a descriptor that /proc shows. Deleting a swap file fails, and would stop a directory half
// deleted.
func kernelUses(root *fsroot.Root, name string) []string {
	var reasons []string

	// /proc/swaps escapes the path as the mount table does; a partition has the type "partition".
	for line := range strings.Lines(string(readSmall(root, procDir+"/swaps", smallLimit))) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "file" {
			continue
		}

		file, err := unescapeMount(fields[0])
		if err == nil && fsroot.Within(inTree(root, file), name) {
			reasons = append(reasons, subject(inTree(root, file), name)+" is an active swap file")
		}
	}

	entries, err := root.ReadDir(sysBlock)
	if err != nil {
		return reasons
	}

	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "loop") {
			continue
		}

		file := strings.TrimSuffix(string(readSmall(root, path.Join(sysBlock, entry.Name(), "loop/backing_file"),
			smallLimit)), "\n")
		if strings.HasPrefix(file, "/") && fsroot.Within(inTree(root, file), name) {
			reasons = append(reasons, subject(inTree(root, file), name)+" backs /dev/"+entry.Name())
		}
	}

	return reasons
}

// inTree is the path within root of file, a path of the running system as the kernel tells it, or file itself when
// it lies outside root.
func inTree(root *fsroot.Root, file string) string {
	if inside, within := treePath(root.Dir(), file); within {
		return inside
	}

	return file
}

// initDirs are where OpenRC and systemd find the services, their settings and the links that start them.
func initDirs() []string {
	return []string{
		"/etc/init.d", "/etc/conf.d", "/etc/local.d", "/etc/runlevels",
		"/etc/systemd/system", "/etc/systemd/user", "/run/systemd/system", "/run/systemd/transient",
		"/run/systemd/generator", "/run/systemd/generator.early", "/run/systemd/generator.late",
		"/usr/local/lib/systemd/system", "/usr/lib/systemd/system", "/usr/lib/systemd/user", "/lib/systemd/system",
		"/lib/systemd/user",
	}
}

// initUses tells the files of OpenRC and systemd that name name, or a path below it, and their links that lead
// there, as that of a runlevel to an init script: a service needs it, under either init system. A file that is
// name, or below it, goes with it.
func initUses(root *fsroot.Root, name string) []string {
	var reasons []string

	seen := map[string]bool{}

	for _, dir := range initDirs() {
		// On a merged-usr system, /lib/systemd/system is /usr/lib/systemd/system.
		resolved := root.RealDir(dir)
		if !seen[resolved] {
			seen[resolved] = true
			reasons = append(reasons, initDirUses(root, resolved, name, initDepth)...)
		}
	}

	return reasons
}

// initDirUses tells what the files of dir, and of its directories depth levels below, name of name.
func initDirUses(root *fsroot.Root, dir, name string, depth int) []string {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var reasons []string

	for _, entry := range entries {
		file := path.Join(dir, entry.Name())

		switch {
		case fsroot.Within(file, name):
		case entry.Type()&fs.ModeSymlink != 0:
			target, err := root.Readlink(file)
			if err == nil && fsroot.Within(vdb.LinkTarget(root, file, target), name) {
				reasons = append(reasons, file+" links to "+target)
			}
		case entry.IsDir():
			if depth > 0 {
				reasons = append(reasons, initDirUses(root, file, name, depth-1)...)
			}
		case entry.Type().IsRegular():
			reason := namedIn(root, file, name)
			if reason != "" {
				reasons = append(reasons, reason)
			}
		}
	}

	return reasons
}

// namedIn tells the first line of file that names name, or a path below it, as "file:line names path", and how many
// more do; or is empty. Comments, the lines that start with "#" or ";", name nothing.
func namedIn(root *fsroot.Root, file, name string) string {
	var (
		first        string
		number, more int
	)

	for line := range strings.Lines(string(readSmall(root, file, maxInitFile))) {
		number++

		text := strings.TrimSpace(line)
		if text == "" || text[0] == '#' || text[0] == ';' {
			continue
		}

		named := namedPath(root, text, name)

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
			if fsroot.Within(named, name) || fsroot.Within(vdb.Canonical(root, named), name) {
				return named
			}
		}
	}

	return ""
}
