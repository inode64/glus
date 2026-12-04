package updatecmd

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

	targets := strings.Split(j.findmnt("TARGET", "--fstab", "--raw"), "\n")
	slices.Sort(targets)

	for _, target := range slices.Compact(targets) {
		// findmnt escapes unusual characters as \x..; such a target cannot be given to mount.
		if target == "" || strings.Contains(target, `\x`) {
			continue
		}

		for _, root := range []string{"/usr/portage", "/var/db/repos", "/var/cache/binpkgs", "/var/cache/distfiles"} {
			if target == root || strings.HasPrefix(target, root+"/") {
				j.mounts = append(j.mounts, target)

				break
			}
		}
	}
}

// mountPortage mounts the shared trees that are not mounted. With Sermo, its reference count shares a mount that
// other users of Sermo hold; a mount made outside Sermo is left alone.
func (j *job) mountPortage() int {
	j.mounted = nil
	sermo := j.hasSermo()

	for _, target := range j.mounts {
		if j.run.quietly("mountpoint", "-q", "--", target) && (!sermo || j.sermoUsers(target) == 0) {
			continue
		}

		tool := []string{mount, target}
		if sermo {
			tool = []string{sermoctl, mount, target}
		}

		status := j.run.command(commandFlags{pretendSafe: true, discard: false}, tool, nil)
		if status != 0 {
			j.run.error("Unable to mount " + target)

			return refused
		}

		j.mounted = append(j.mounted, target)
	}

	return 0
}

// releaseMounts unmounts what the run mounted, the other way round, and tells whether all of it went. With Sermo,
// the mount stays while other users hold it.
func (j *job) releaseMounts() bool {
	tool := []string{umountTool}
	if j.hasSermo() {
		tool = []string{sermoctl, "umount"}
	}

	released := true

	for _, target := range slices.Backward(j.mounted) {
		if j.run.command(commandFlags{pretendSafe: true, discard: false}, append(slices.Clone(tool), target),
			nil) != 0 {
			j.unmountFailed = append(j.unmountFailed, target)
			released = false
		}
	}

	j.mounted = nil

	return released
}

func (j *job) hasSermo() bool {
	search := getenv(j.run.env, "PATH")
	_, err := lookPath(sermoctl, search)

	return err == nil
}

// sermoUsers is how many users of Sermo hold a mount.
func (j *job) sermoUsers(target string) int {
	out, _ := j.run.output([]string{sermoctl, mount, "status", target}, io.Discard)

	for line := range strings.Lines(out) {
		count, found := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "refcount: ")
		if found {
			number, err := strconv.Atoi(count)
			if err == nil && number >= 0 {
				return number
			}
		}
	}

	return 0
}

// resolveSync decides GLUS_SYNC=auto: no sync when the gentoo repository is on a network file system, whose
// server syncs it.
func (j *job) resolveSync() {
	j.syncSkip = ""

	if j.syncWord != auto || j.set.packagesOnly {
		return
	}

	j.syncWord = yes
	root := cmp.Or(j.set.vars["EROOT"], "/")

	repo, status := j.run.output([]string{portageqProgram, "get_repo_path", root, "gentoo"}, io.Discard)
	if status != 0 || repo == "" {
		j.run.warn("Unable to locate the gentoo repository; GLUS_SYNC=auto keeps the sync")

		return
	}

	fsType := j.fsType(repo)
	if networkFS(fsType) {
		j.syncWord = no
		j.syncSkip = repo + " is shared over " + fsType + "; its server syncs it"
	}
}

// fsType is the file system of path. Under a mount of the run that is not there, as when the run only plans, it
// is the one fstab names.
func (j *job) fsType(path string) string {
	best := ""

	for _, target := range j.mounted {
		if (path == target || strings.HasPrefix(path, target+"/")) && len(target) > len(best) {
			best = target
		}
	}

	if best != "" && !j.run.quietly("mountpoint", "-q", "--", best) {
		return strings.TrimSpace(j.findmnt("FSTYPE", "--fstab", "--first-only", "--mountpoint", best))
	}

	return strings.TrimSpace(j.findmnt("FSTYPE", "--first-only", "--target", path))
}

// findmnt is the column of findmnt's answer for args, without headings.
func (j *job) findmnt(column string, args ...string) string {
	out, _ := j.run.output(concat([]string{"findmnt", "--noheadings", "--output", column}, args), io.Discard)

	return out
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
	case "autoonly":
		j.binaryArgs = j.ifPackages("-K")
	default:
		j.binaryArgs = nil
	}
}

func (j *job) ifPackages(option string) []string {
	pkgdir, status := j.run.output([]string{portageqProgram, "envvar", "PKGDIR"}, io.Discard)
	if status != 0 || pkgdir == "" {
		return nil
	}

	info, err := os.Stat(filepath.Join(pkgdir, "Packages"))
	if err != nil || info.Size() == 0 {
		return nil
	}

	return []string{option}
}

func networkFS(fsType string) bool {
	return slices.Contains([]string{
		"nfs", "nfs4", "cifs", "smb3", "smbfs", "ceph", "glusterfs", "fuse.glusterfs", "fuse.sshfs", "9p",
		"virtiofs", "afs", "lustre",
	}, fsType)
}
