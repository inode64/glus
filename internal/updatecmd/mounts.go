package updatecmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
)

const (
	sermoctl   = "sermoctl"
	mount      = "mount"
	umountTool = "umount"
)

// findMounts lists the fstab entries below the shared Portage trees, a parent before the mounts within it. Shared
// trees are mounted with noauto, and only while glus needs them.
func (j *job) findMounts() {
	j.mounts = nil
	if j.set.mount != auto {
		return
	}

	j.mounts = sharedTrees(j.findmnt(fstabTargets()))
}

// sharedTrees are the targets of fstab, as findmnt lists them, below the trees that Portage may share, a parent
// before the mounts within it.
func sharedTrees(list string) []string {
	var shared []string

	for target := range strings.SplitSeq(list, "\n") {
		// findmnt escapes unusual characters as \x..; such a target cannot be given to mount.
		if target == "" || strings.Contains(target, `\x`) {
			continue
		}

		// fstab may write a mount point with a trailing slash, as /usr/portage/: mount takes it either way, and the
		// paths it is compared with have none.
		target = fsroot.Clean(target)
		if fsroot.WithinAny(target, "/usr/portage", "/var/db/repos", "/var/cache/binpkgs", "/var/cache/distfiles") {
			shared = append(shared, target)
		}
	}

	slices.Sort(shared)

	return slices.Compact(shared)
}

// heldBy is the first of targets that is path or a directory above it, or empty.
func heldBy(targets []string, path string) string {
	for _, target := range targets {
		if fsroot.Within(path, target) {
			return target
		}
	}

	return ""
}

// mountPortage mounts the shared trees that are not mounted. With Sermo, its reference count shares a mount that
// other users of Sermo hold; a mount made outside Sermo is left alone.
func (j *job) mountPortage() int {
	mounted, done := j.mountOn(here(), j.mounts, j.hasSermo())
	j.mounted = mounted

	if !done {
		return refused
	}

	return 0
}

// mountOn mounts on host those of targets that are not mounted, with sermoctl when sermo is set, and returns what it
// mounted, also when a mount fails.
func (j *job) mountOn(host machine, targets []string, sermo bool) ([]string, bool) {
	var mounted []string

	for _, target := range targets {
		active, known := j.mountState(host, target)
		if !known {
			return mounted, false
		}

		if active && (!sermo || j.sermoUsers(host, target) == 0) {
			continue
		}

		args := host.argv(mount, target)
		if sermo {
			args = host.argv(sermoctl, mount, target)
		}

		status := j.run.pretendCommand(args)
		if status != 0 {
			j.run.error("Unable to mount " + target + where(host))

			return mounted, false
		}

		mounted = append(mounted, target)
	}

	return mounted, true
}

// releaseMounts unmounts what the run mounted, the other way round, and tells whether all of it went: first what
// a signal left mounted on a client, then here. With Sermo, the mount stays while other users hold it.
func (j *job) releaseMounts() bool {
	var failed []string

	for _, client := range j.clientMounts {
		for _, target := range j.releaseOn(client.host, client.mounted, client.sermo) {
			failed = append(failed, client.host.destination+":"+target)
		}
	}

	failed = append(failed, j.releaseOn(here(), j.mounted, j.hasSermo())...)
	j.unmountFailed = append(j.unmountFailed, failed...)
	j.mounted, j.clientMounts = nil, nil

	return len(failed) == 0
}

// releaseOn unmounts mounted on host, the other way round, and returns what stays mounted.
func (j *job) releaseOn(host machine, mounted []string, sermo bool) []string {
	var failed []string

	for _, target := range slices.Backward(mounted) {
		args := host.argv(umountTool, target)
		if sermo {
			args = host.argv(sermoctl, "umount", target)
		}

		if j.run.pretendCommand(args) != 0 {
			failed = append(failed, target)
		}
	}

	return failed
}

func (j *job) hasSermo() bool {
	search := searchPath(j.run.env)
	_, err := lookPath(sermoctl, search)

	return err == nil
}

// sermoUsers is how many users of Sermo hold a mount on host.
func (j *job) sermoUsers(host machine, target string) int {
	out, _ := j.run.output(host.argv(sermoctl, mount, "status", target), io.Discard)

	number, _ := lineNumber(out, "refcount:")

	return max(number, 0)
}

// resolveSync decides GLUS_SYNC=auto: no sync when the gentoo repository is on a network file system, whose
// server syncs it.
func (j *job) resolveSync() {
	j.syncSkip = ""

	if j.syncWord != auto || j.set.selective() {
		return
	}

	j.syncWord = yes

	location := j.gentooLocation()
	if location == "" {
		j.run.warn("Unable to locate the gentoo repository; GLUS_SYNC=auto keeps the sync")

		return
	}

	fsType := j.fsType(location)
	if networkFS(fsType) {
		j.syncWord = no
		j.syncSkip = location + " is shared over " + fsType + "; its server syncs it"
	}
}

func (j *job) gentooLocation() string {
	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return ""
	}

	vars, err := portageconfig.Environment(root, variables(j.run.env))
	if err != nil {
		return ""
	}

	location, err := repo.Location(root, vars, "gentoo")
	if err != nil {
		return ""
	}

	return location
}

// fsType is the file system of path. Under a mount of the run that is not there, as when the run only plans, it
// is the one fstab names.
func (j *job) fsType(path string) string {
	best := ""

	for _, target := range j.mounted {
		if fsroot.Within(path, target) && len(target) > len(best) {
			best = target
		}
	}

	if best != "" && !j.run.quietly(mountpointProgram, "-q", "--", best) {
		return strings.TrimSpace(j.findmnt(findmntColumn("FSTYPE", "--fstab", "--first-only", "--mountpoint", best)))
	}

	return strings.TrimSpace(j.findmnt(findmntColumn("FSTYPE", "--first-only", "--target", path)))
}

// findmnt is the answer of findmnt to args.
func (j *job) findmnt(args []string) string {
	out, _ := j.run.output(concat([]string{findmntProgram}, args), io.Discard)

	return out
}

// findmntColumn are the arguments that make findmnt write column alone, without headings, followed by args.
func findmntColumn(column string, args ...string) []string {
	return concat([]string{"--noheadings", "--output", column}, args)
}

// fstabTargets are the arguments that make findmnt write the targets of fstab, one per line.
func fstabTargets() []string {
	return findmntColumn("TARGET", "--fstab", "--raw")
}

// resolveBinary turns the binary mode into emerge's option: auto modes use binary packages when PKGDIR has an
// index.
func (j *job) resolveBinary() {
	switch j.set.binary {
	case yes:
		j.binaryArgs = []string{"-k"}
	case "only":
		j.binaryArgs = []string{"-K"}
	case auto:
		j.binaryArgs = j.ifPackages("-k")
	case autoOnly:
		j.binaryArgs = j.ifPackages("-K")
	default:
		j.binaryArgs = nil
	}
}

func (j *job) ifPackages(option string) []string {
	pkgdir, status := j.portageVar(pkgdirVar, io.Discard)
	if status != 0 || pkgdir == "" {
		return nil
	}

	if !packagesIndexed(pkgdir) {
		return nil
	}

	return []string{option}
}

// packagesIndexed tells whether pkgdir has the index of its binary packages, which binary: auto asks for.
func packagesIndexed(pkgdir string) bool {
	info, err := os.Stat(filepath.Join(pkgdir, "Packages"))
	if err != nil {
		return false
	}

	return info.Size() > 0
}

func networkFS(fsType string) bool {
	return slices.Contains([]string{
		"nfs", "nfs4", "cifs", "smb3", "smbfs", "ceph", "glusterfs", "fuse.glusterfs", "fuse.sshfs", "9p",
		"virtiofs", "afs", "lustre",
	}, fsType)
}

// on runs program with args on host without their output, and tells whether they succeeded.
func (j *job) mountState(host machine, target string) (bool, bool) {
	const notMounted = 32

	status := j.run.exec(host.argv(mountpointProgram, "-q", "--", target), nil, io.Discard, j.run.errOut)
	if status != 0 && status != notMounted {
		j.run.error(fmt.Sprintf("Unable to determine mount state of %s%s (exit %d)", target, where(host), status))

		return false, false
	}

	return status == 0, true
}

func (j *job) on(host machine, program string, args ...string) bool {
	return j.run.exec(host.argv(program, args...), nil, io.Discard, io.Discard) == 0
}

// where tells the host of a message: nothing for this system.
func where(host machine) string {
	if host.destination == "" {
		return ""
	}

	return " on " + host.destination
}
