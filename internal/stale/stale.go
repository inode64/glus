// Package stale tells what still runs the old code after an update: the processes that run or map a program or
// a library that a merge replaced, with the services of OpenRC or systemd that they belong to, and a running
// kernel older than the newest one installed. They keep the old code, bugs and security holes included, until they
// restart.
package stale

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/kernels"
)

// unnamed begins the name of a file that is only in memory, and always counts as deleted.
const unnamed = "/memfd:"

// Deleted is what the kernel appends to the name of a file that was removed or replaced while it was mapped, or
// while it ran as the program of a process.
const Deleted = " (deleted)"

// The fields of the files of /proc/PID that stale reads.
const (
	// parentField and sessionField are the parent and the session among the fields of stat after the command: state,
	// ppid, pgrp and session.
	parentField  = 1
	sessionField = 3
	// mapsFields are those of a line of maps: address, perms, offset, dev, inode and the path, which may hold spaces.
	mapsFields = 6
	// cgroupFields are those of a line of cgroup: hierarchy, controllers and the path, which may hold colons.
	cgroupFields = 3
)

// The thread that starts those of the kernel, and the helpers that it runs as processes. In a container, its PID may be
// that of any process.
const (
	kernelThread    = "kthreadd"
	kernelThreadPID = 2
)

// Process is a process that runs or maps replaced files.
type Process struct {
	// Name is its command.
	Name string
	// Service is the service of OpenRC or the unit of systemd that it belongs to, or empty.
	Service string
	PID     int
}

// Processes are those of the system at root that run or map a replaced program or shared library, by PID. The
// session of the caller is left out: it ends with the caller, as the shell of a cron job that runs glus. So is a
// process that cannot be read, as those of other users are for a user, and a helper of the kernel, as bpfilter_umh:
// its program comes with the kernel, and no service restarts it.
func Processes(root string) []Process {
	dir := filepath.Join(root, "proc")

	pids, err := PIDs(dir)
	if err != nil {
		return nil
	}

	own := stat(filepath.Join(dir, "self")).session
	hasKernel := stat(filepath.Join(dir, strconv.Itoa(kernelThreadPID))).name == kernelThread

	var processes []Process

	for _, pid := range pids {
		processDir := filepath.Join(dir, strconv.Itoa(pid))

		process := stat(processDir)
		if own != 0 && process.session == own || hasKernel && process.parent == kernelThreadPID {
			continue
		}

		if replaced(processDir) {
			processes = append(processes, Process{PID: pid, Name: process.name, Service: service(processDir)})
		}
	}

	return processes
}

// Unreadable counts the processes of the system at root whose program and libraries cannot be read, as those of other
// users are for a user, which Processes leaves out.
func Unreadable(root string) (int, error) {
	dir := filepath.Join(root, "proc")

	pids, err := PIDs(dir)
	if err != nil {
		return 0, err
	}

	unread := 0

	for _, pid := range pids {
		_, err := os.Readlink(filepath.Join(dir, strconv.Itoa(pid), "exe"))
		if errors.Is(err, fs.ErrPermission) {
			unread++
		}
	}

	return unread, nil
}

// PIDs are the processes that the /proc at proc lists, in order.
func PIDs(proc string) ([]int, error) {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", err)
	}

	pids := make([]int, 0, len(entries))

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil {
			pids = append(pids, pid)
		}
	}

	slices.Sort(pids)

	return pids, nil
}

// status is what stat tells of a process.
type status struct {
	name            string
	parent, session int
}

// stat reads the stat of the process at dir, "pid (comm) state ppid pgrp session …", where the command may hold
// spaces and parentheses. What it cannot read is empty.
func stat(dir string) status {
	var read status

	content, err := os.ReadFile(filepath.Join(dir, "stat")) //nolint:gosec // A file of /proc.
	if err != nil {
		return read
	}

	text := string(content)

	_, command, opened := strings.Cut(text, "(")
	name, rest, closed := strings.CutLast(command, ")")

	if !opened || !closed {
		return read
	}

	read.name = name

	fields := strings.Fields(rest)
	if len(fields) <= sessionField {
		return read
	}

	parent, parentErr := strconv.Atoi(fields[parentField])
	session, sessionErr := strconv.Atoi(fields[sessionField])

	if parentErr == nil && sessionErr == nil {
		read.parent, read.session = parent, session
	}

	return read
}

// A single replaced executable or library is enough to recommend a restart.
func replaced(dir string) bool {
	// A kernel thread has no program.
	program, err := os.Readlink(filepath.Join(dir, "exe"))
	if err == nil && strings.HasSuffix(program, Deleted) && !strings.HasPrefix(program, unnamed) {
		return true
	}

	maps, err := os.Open(filepath.Join(dir, "maps")) //nolint:gosec // A file of /proc.
	if err != nil {
		return false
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
		if name, found := strings.CutSuffix(file, Deleted); found && library(name) {
			return true
		}
	}

	return false
}

// library tells a shared object of the system, which code runs from: data that a process maps, such as caches,
// fonts and shared memory, does not keep old code.
func library(name string) bool {
	for _, volatile := range []string{"/tmp/", "/dev/", "/run/", "/var/", unnamed} {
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
	return k.Running != "" && kernels.CompareVersions(k.Newest, k.Running) > 0
}

// ReadKernel tells the running and newest kernels of the system at root. The kernels installed are those that
// /boot holds; /lib/modules only counts when /boot, which may be left unmounted, holds none, as it also keeps the
// modules of kernels built and not installed, or left behind.
func ReadKernel(root string) Kernel {
	kernel := Kernel{
		Running: firstLine(filepath.Join(root, kernels.RunningFile)), Newest: "",
		ModulesGone: false,
	}

	releases := bootReleases(filepath.Join(root, kernels.BootDir))
	if len(releases) == 0 {
		releases = slices.DeleteFunc(names(filepath.Join(root, kernels.ModulesDir)),
			func(name string) bool { return !kernels.IsRelease(name) })
	}

	for _, release := range releases {
		if kernels.CompareVersions(release, kernel.Newest) > 0 {
			kernel.Newest = release
		}
	}

	// A kernel without modules has no directory for them, and loads none.
	_, err := os.Stat(filepath.Join(root, kernels.ModulesDir, kernel.Running))
	kernel.ModulesGone = kernel.Running != "" && os.IsNotExist(err) &&
		firstLine(filepath.Join(root, "proc", "modules")) != ""

	return kernel
}

// bootReleases are the releases of the kernels whose images dir holds.
func bootReleases(dir string) []string {
	var releases []string

	for _, name := range names(dir) {
		if release, isImage := kernels.ImageRelease(name); isImage {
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
