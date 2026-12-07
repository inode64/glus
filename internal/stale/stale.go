// Package stale tells what still runs the old code after an update: the processes that run or map a program or
// a library that a merge replaced, with the services of OpenRC or systemd that they belong to, and a running
// kernel older than the newest one installed. They keep the old code, bugs and security holes included, until they
// restart.
package stale

import (
	"bufio"
	"cmp"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// deleted is what the kernel appends to the name of a file that was removed or replaced while it was mapped.
const deleted = " (deleted)"

// The fields of the files of /proc/PID that stale reads.
const (
	// sessionField is the session among the fields of stat after the command: state, ppid, pgrp and session.
	sessionField = 3
	// mapsFields are those of a line of maps: address, perms, offset, dev, inode and the path, which may hold spaces.
	mapsFields = 6
	// cgroupFields are those of a line of cgroup: hierarchy, controllers and the path, which may hold colons.
	cgroupFields = 3
)

// Process is a process that runs or maps replaced files.
type Process struct {
	// Name is its command.
	Name string
	// Service is the service of OpenRC or the unit of systemd that it belongs to, or empty.
	Service string
	// Files are the replaced files, its program first.
	Files []string
	PID   int
}

// Processes are those of the system at root that run or map a replaced program or shared library, by PID. The
// session of the caller is left out: it ends with the caller, as the shell of a cron job that runs glus. So is a
// process that cannot be read, as those of other users are for a user.
func Processes(root string) []Process {
	dir := filepath.Join(root, "proc")

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	_, own := stat(filepath.Join(dir, "self"))

	var processes []Process

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		processDir := filepath.Join(dir, entry.Name())

		name, session := stat(processDir)
		if own != 0 && session == own {
			continue
		}

		if files := replaced(processDir); len(files) > 0 {
			processes = append(processes, Process{PID: pid, Name: name, Service: service(processDir), Files: files})
		}
	}

	slices.SortFunc(processes, func(one, other Process) int { return cmp.Compare(one.PID, other.PID) })

	return processes
}

// stat is the command and the session of the process at dir, from its stat, "pid (comm) state ppid pgrp session
// …", where the command may hold spaces and parentheses.
func stat(dir string) (string, int) {
	content, err := os.ReadFile(filepath.Join(dir, "stat")) //nolint:gosec // A file of /proc.
	if err != nil {
		return "", 0
	}

	text := string(content)

	start, end := strings.IndexByte(text, '('), strings.LastIndexByte(text, ')')
	if start < 0 || end < start {
		return "", 0
	}

	name := text[start+1 : end]

	fields := strings.Fields(text[end+1:])
	if len(fields) <= sessionField {
		return name, 0
	}

	session, err := strconv.Atoi(fields[sessionField])
	if err != nil {
		return name, 0
	}

	return name, session
}

// replaced are the replaced program and shared libraries of the process at dir.
func replaced(dir string) []string {
	var files []string

	// A kernel thread has no program.
	program, err := os.Readlink(filepath.Join(dir, "exe"))
	if err == nil && strings.HasSuffix(program, deleted) {
		files = append(files, strings.TrimSuffix(program, deleted))
	}

	maps, err := os.Open(filepath.Join(dir, "maps")) //nolint:gosec // A file of /proc.
	if err != nil {
		return files
	}

	defer func() {
		_ = maps.Close() //nolint:errcheck // Only read.
	}()

	scanner := bufio.NewScanner(maps)
	for scanner.Scan() {
		fields := strings.SplitN(scanner.Text(), " ", mapsFields)
		if len(fields) < mapsFields {
			continue
		}

		file := strings.TrimLeft(fields[mapsFields-1], " ")
		if name, found := strings.CutSuffix(file, deleted); found && library(name) && !slices.Contains(files, name) {
			files = append(files, name)
		}
	}

	return files
}

// library tells a shared object of the system, which code runs from: data that a process maps, such as caches,
// fonts and shared memory, does not keep old code.
func library(name string) bool {
	for _, volatile := range []string{"/tmp/", "/dev/", "/run/", "/var/", "/memfd:"} {
		if strings.HasPrefix(name, volatile) {
			return false
		}
	}

	return strings.HasPrefix(name, "/") && strings.Contains(path.Base(name), ".so")
}

// service is the service that the process at dir belongs to, from its control group: openrc.NAME for OpenRC with
// cgroup v2, NAME in the name=openrc hierarchy with v1, and system.slice/…/NAME.service for systemd. The processes
// of a session belong to none.
func service(dir string) string {
	content, err := os.ReadFile(filepath.Join(dir, "cgroup")) //nolint:gosec // A file of /proc.
	if err != nil {
		return ""
	}

	for line := range strings.Lines(string(content)) {
		parts := strings.SplitN(strings.TrimSpace(line), ":", cgroupFields)
		if len(parts) < cgroupFields {
			continue
		}

		segments := strings.Split(strings.Trim(parts[cgroupFields-1], "/"), "/")
		switch {
		case parts[1] == "name=openrc" && segments[0] != "":
			return segments[0]
		case strings.HasPrefix(segments[0], "openrc."):
			return strings.TrimPrefix(segments[0], "openrc.")
		case segments[0] == "system.slice":
			for _, segment := range segments[1:] {
				if strings.HasSuffix(segment, ".service") {
					return segment
				}
			}
		}
	}

	return ""
}

// firstLine is the first line of a file, or empty.
func firstLine(file string) string {
	content, err := os.ReadFile(file) //nolint:gosec // A file of /proc.
	if err != nil {
		return ""
	}

	line, _, _ := strings.Cut(string(content), "\n")

	return line
}

// Kernel tells whether the running kernel is the one installed.
type Kernel struct {
	// Running is the release of the running kernel, and Newest that of the newest one installed.
	Running, Newest string
	// ModulesGone is set when the modules of the running kernel, which loads them, were removed: a module that
	// it did not load yet cannot be loaded any more.
	ModulesGone bool
}

// Pending tells whether a reboot would start a newer kernel.
func (k Kernel) Pending() bool {
	return k.Running != "" && compareReleases(k.Newest, k.Running) > 0
}

// ReadKernel tells the running and newest kernels of the system at root. The kernels installed are those that
// /boot holds; /lib/modules only counts when /boot, which may be left unmounted, holds none, as it also keeps the
// modules of kernels built and not installed, or left behind.
func ReadKernel(root string) Kernel {
	kernel := Kernel{
		Running: firstLine(filepath.Join(root, "proc", "sys", "kernel", "osrelease")), Newest: "",
		ModulesGone: false,
	}

	releases := bootReleases(filepath.Join(root, "boot"))
	if len(releases) == 0 {
		releases = names(filepath.Join(root, "lib", "modules"))
	}

	for _, release := range releases {
		if compareReleases(release, kernel.Newest) > 0 {
			kernel.Newest = release
		}
	}

	// A kernel without modules has no directory for them, and loads none.
	_, err := os.Stat(filepath.Join(root, "lib", "modules", kernel.Running))
	kernel.ModulesGone = kernel.Running != "" && os.IsNotExist(err) &&
		firstLine(filepath.Join(root, "proc", "modules")) != ""

	return kernel
}

// bootReleases are the releases of the kernels in dir, named vmlinuz-RELEASE, kernel-RELEASE or bzImage-RELEASE,
// as make install and installkernel name them, or kernel-genkernel-ARCH-RELEASE. The copies of make install,
// RELEASE.old, are left out.
func bootReleases(dir string) []string {
	var releases []string

	for _, name := range names(dir) {
		for _, prefix := range []string{"vmlinuz-", "kernel-", "bzImage-"} {
			release, found := strings.CutPrefix(name, prefix)
			if !found || strings.HasSuffix(release, ".old") {
				continue
			}

			if rest, genkernel := strings.CutPrefix(release, "genkernel-"); genkernel {
				_, release, _ = strings.Cut(rest, "-")
			}

			releases = append(releases, release)
		}
	}

	return releases
}

// names are the names of the entries of dir, or none.
func names(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	list := make([]string, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entry.Name())
	}

	return list
}

// compareReleases orders releases of the kernel by their numbers, as 6.12.50-gentoo, and then by the revision of
// their sources, as 6.12.50-gentoo-r1: an empty one first.
func compareReleases(one, other string) int {
	return cmp.Or(
		slices.Compare(releaseNumbers(one), releaseNumbers(other)),
		cmp.Compare(revision(one), revision(other)),
	)
}

// revision is the revision of the sources that a release names, as 1 for 6.12.50-gentoo-r1, or 0.
func revision(release string) int {
	for part := range strings.SplitSeq(release, "-") {
		if digits, found := strings.CutPrefix(part, "r"); found {
			number, err := strconv.Atoi(digits)
			if err == nil {
				return number
			}
		}
	}

	return 0
}

func releaseNumbers(release string) []int {
	numbers := []int{}

	version, _, _ := strings.Cut(release, "-")
	for part := range strings.SplitSeq(version, ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			break
		}

		numbers = append(numbers, number)
	}

	return numbers
}
