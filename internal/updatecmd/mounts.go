package updatecmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
)

const (
	sermoctl   = "sermoctl"
	mount      = "mount"
	umountTool = "umount"
)

func sharedTrees(entries []lostfiles.Mount) []string {
	var shared []string

	for _, entry := range entries {
		target := entry.Point
		if fsroot.WithinAny(target, "/usr/portage", "/var/db/repos", defaultPkgdir, defaultDistdir) {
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
	if j.set.mount != auto {
		return 0
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	entries, err := lostfiles.ReadFstab(root)
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	mounted, done := j.mountOn(here(), sharedTrees(entries), j.hasSermo())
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
			j.noteCut(active, clientMount{host: host, mounted: []string{target}, sermo: sermo})

			return mounted, false
		}

		mounted = append(mounted, target)
		if !j.confirmMount(host, target) {
			return mounted, false
		}
	}

	return mounted, true
}

// noteCut keeps for the end of the run a mount that failed because a signal stopped it: the program may end once the
// tree is mounted, and on a client it goes on without ssh. One that was active before is left to who made it.
func (j *job) noteCut(active bool, cut clientMount) {
	if !active && j.run.isStopped() {
		j.cutMount = &cut
	}
}

// keepCut adds the mount that noteCut kept to those that the run made, when it is mounted.
func (j *job) keepCut() {
	if j.cutMount == nil {
		return
	}

	cut := *j.cutMount
	j.cutMount = nil

	active, _ := j.mountState(cut.host, cut.mounted[0])

	switch {
	case !active:
	case cut.host.destination == "":
		j.mounted = append(j.mounted, cut.mounted...)
	default:
		// It goes before the trees of the client that were mounted earlier, which may hold it.
		j.clientMounts = slices.Insert(j.clientMounts, 0, cut)
	}
}

// releaseMounts unmounts what the run mounted, the other way round, and tells whether all of it went: first what
// a signal left mounted on a client, then here. With Sermo, the mount stays while other users hold it.
func (j *job) releaseMounts() bool {
	var failed []string

	j.keepCut()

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
func (j *job) resolveSync() bool {
	j.syncSkip = ""

	if j.syncWord != auto || j.set.selective() {
		return true
	}

	j.syncWord = yes

	location := j.gentooLocation()
	if location == "" {
		j.run.warn("Unable to locate the gentoo repository; GLUS_SYNC=auto keeps the sync")

		return true
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		j.run.error(err.Error())

		return false
	}

	var planned []string
	if j.run.dryRun || j.run.debug {
		planned = j.mounted
	}

	fsType, err := treeType(root, j.sys.mountInfo, location, planned)
	if err != nil {
		j.run.error(err.Error())

		return false
	}

	if networkFS(fsType) {
		j.syncWord = no
		j.syncSkip = location + " is shared over " + fsType + "; its server syncs it"
	}

	return true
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

// A later mount can hide one at the same path. A nested mount takes precedence over its parents.
func covering(entries []lostfiles.Mount, location string) lostfiles.Mount {
	var best lostfiles.Mount
	for _, entry := range entries {
		if len(entry.Point) >= len(best.Point) && fsroot.Within(location, entry.Point) {
			best = entry
		}
	}

	return best
}

func currentMounts(table string) ([]lostfiles.Mount, error) {
	entries, err := lostfiles.ReadMounts(table)
	if err != nil {
		return nil, fmt.Errorf("mount state unknown: %w", err)
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("empty mount table: %w", os.ErrInvalid)
	}

	return entries, nil
}

// Re-read the table after mounting. A plan can contain targets not yet mounted.
func treeType(root *fsroot.Root, table, location string, planned []string) (string, error) {
	entries, err := currentMounts(table)
	if err != nil {
		return "", err
	}

	location = root.RealDir(location)
	best := covering(entries, location)

	if len(planned) > 0 {
		configured, err := lostfiles.ReadFstab(root)
		if err != nil {
			return "", fmt.Errorf("planned mounts: %w", err)
		}

		for _, item := range configured {
			point := root.RealDir(item.Point)
			if len(point) > len(best.Point) && fsroot.Within(location, point) && slices.Contains(planned, item.Point) {
				best = item
				best.Point = point
			}
		}
	}

	if best.FSType == "" {
		return "", fmt.Errorf("no mount for %s: %w", location, os.ErrNotExist)
	}

	return best.FSType, nil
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

// mountState reports whether the target is mounted and whether the answer is known.
func (j *job) mountState(host machine, target string) (bool, bool) {
	if host.destination == "" {
		root, err := fsroot.New(j.sys.root)
		if err != nil {
			j.run.error(err.Error())

			return false, false
		}

		entries, err := currentMounts(j.sys.mountInfo)
		if err != nil {
			j.run.error(err.Error())

			return false, false
		}

		point := root.RealDir(target)

		return covering(entries, point).Point == point, true
	}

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

func (j *job) confirmMount(host machine, target string) bool {
	if host.destination != "" || j.run.dryRun || j.run.debug {
		return true
	}

	active, known := j.mountState(host, target)
	if !known || !active {
		j.run.error("Mount not confirmed: " + target)

		return false
	}

	return true
}
