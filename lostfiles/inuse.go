package lostfiles

import (
	"cmp"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
)

const (
	// maxHolders bounds the processes kept for one open path and reported for one lost path: a few tell which
	// program uses a file, and a busy web server holds the same file in hundreds of workers.
	maxHolders  = 8
	maxReported = 5
	// maxScriptArgs is how many arguments after the program name may name the script an interpreter runs.
	maxScriptArgs = 4
	deletedSuffix = " (deleted)"
	procDir       = "/proc"
	smallLimit    = 64 << 10
	// mapsLimit bounds /proc/PID/maps, which a large program fills with thousands of mappings.
	mapsLimit = 16 << 20
)

// Process is a running program that holds a lost path, or a path below a lost directory, open.
type Process struct {
	// Exe is the executable of the program.
	Exe string
	// Script is the first argument that names a file a package records, such as the script an interpreter runs,
	// or empty.
	Script string
	// Comm is the name the kernel gives the process.
	Comm string
	// Packages are the packages that record Exe and Script, as category/name-version.
	Packages []string
	PID      int
}

// openFiles are the paths that processes hold open, sorted, with the processes that hold each.
type openFiles struct {
	paths     []string
	holders   map[string][]int
	processes []Process
}

// readOpenFiles lists what the processes of <root>/proc hold open: descriptors, working directories and mapped
// files. Processes in another mount namespace, such as containers, see other files under the same paths and are
// left out, as are those that end or cannot be read meanwhile.
func readOpenFiles(root *fsroot.Root, index *vdb.Index) *openFiles {
	open := &openFiles{paths: nil, holders: map[string][]int{}, processes: nil}

	namespace, err := root.Readlink(procDir + "/self/ns/mnt")
	if err != nil {
		return open
	}

	entries, err := root.ReadDir(procDir)
	if err != nil {
		return open
	}

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		dir := path.Join(procDir, entry.Name())

		own, err := root.Readlink(dir + "/ns/mnt")
		if err != nil || own != namespace {
			continue
		}

		// Kernel threads have no executable.
		exe, err := root.Readlink(dir + "/exe")
		if err != nil {
			continue
		}

		held := heldPaths(root, dir)
		if len(held) == 0 {
			continue
		}

		process := Process{Exe: exe, Script: script(root, dir, index), Comm: comm(root, dir), Packages: nil, PID: pid}
		// A program replaced by an update runs on as "PATH (deleted)"; PATH now holds its new version.
		process.Packages = owners(index, strings.TrimSuffix(exe, deletedSuffix), process.Script)
		open.add(process, held)
	}

	for name := range open.holders {
		open.paths = append(open.paths, name)
	}

	slices.Sort(open.paths)

	return open
}

func (o *openFiles) add(process Process, held []string) {
	number := len(o.processes)
	o.processes = append(o.processes, process)

	for _, name := range held {
		if holders := o.holders[name]; len(holders) < maxHolders && !slices.Contains(holders, number) {
			o.holders[name] = append(holders, number)
		}
	}
}

// held returns the processes that hold name open, or for a directory anything below it, one per program.
func (o *openFiles) held(name string, isDir bool) []Process {
	if o == nil || len(o.paths) == 0 {
		return nil
	}

	numbers := slices.Clone(o.holders[name])

	if isDir {
		prefix := strings.TrimSuffix(name, "/") + "/"

		start, _ := slices.BinarySearch(o.paths, prefix)
		for _, inside := range o.paths[start:] {
			if !strings.HasPrefix(inside, prefix) {
				break
			}

			numbers = append(numbers, o.holders[inside]...)
		}
	}

	slices.Sort(numbers)

	var processes []Process

	for _, number := range slices.Compact(numbers) {
		process := o.processes[number]

		samePrograms := func(other Process) bool { return other.Exe == process.Exe && other.Script == process.Script }
		if !slices.ContainsFunc(processes, samePrograms) && len(processes) < maxReported {
			processes = append(processes, process)
		}
	}

	slices.SortFunc(processes, func(a, b Process) int { return cmp.Compare(a.PID, b.PID) })

	return processes
}

// heldPaths are the absolute paths that the process at dir holds open, outside the kernel's own file systems.
func heldPaths(root *fsroot.Root, dir string) []string {
	var held []string

	keep := func(name string) {
		if strings.HasPrefix(name, "/") && !strings.HasSuffix(name, deletedSuffix) && !kernelPath(name) {
			held = append(held, path.Clean(name))
		}
	}

	cwd, err := root.Readlink(dir + "/cwd")
	if err == nil {
		keep(cwd)
	}

	descriptors, err := root.ReadDir(dir + "/fd")
	if err == nil {
		for _, descriptor := range descriptors {
			target, err := root.Readlink(path.Join(dir, "fd", descriptor.Name()))
			if err == nil {
				keep(target)
			}
		}
	}

	for _, mapped := range mappedFiles(root, dir) {
		keep(mapped)
	}

	slices.Sort(held)

	return slices.Compact(held)
}

func kernelPath(name string) bool {
	for _, prefix := range []string{procDir, "/sys", "/dev"} {
		if name == prefix || strings.HasPrefix(name, prefix+"/") {
			return true
		}
	}

	return false
}

// mappedFiles are the files of /proc/PID/maps. The path is the rest of a line from its first "/": the fields
// before it hold none.
func mappedFiles(root *fsroot.Root, dir string) []string {
	var mapped []string

	for line := range strings.Lines(string(readSmall(root, dir+"/maps", mapsLimit))) {
		start := strings.IndexByte(line, '/')
		if start >= 0 {
			mapped = append(mapped, strings.TrimSuffix(line[start:], "\n"))
		}
	}

	return mapped
}

func comm(root *fsroot.Root, dir string) string {
	content := readSmall(root, dir+"/comm", smallLimit)

	return strings.TrimSpace(string(content))
}

// script is the first of the arguments after the program name that is a file a package records. Only such
// paths are kept, so no other argument, which might be a password, is ever reported.
func script(root *fsroot.Root, dir string, index *vdb.Index) string {
	args := strings.Split(string(readSmall(root, dir+"/cmdline", smallLimit)), "\x00")

	for _, arg := range args[1:min(len(args), maxScriptArgs+1)] {
		if !strings.HasPrefix(arg, "/") {
			continue
		}

		if _, owned := index.Lookup(vdb.Canonical(root, arg)); owned {
			return vdb.Canonical(root, arg)
		}
	}

	return ""
}

// readSmall reads at most limit bytes of name. A file that cannot be read, or only in part, loses a name or a
// mapping, never the scan.
func readSmall(root *fsroot.Root, name string, limit int64) []byte {
	file, err := root.Open(name)
	if err != nil {
		return nil
	}

	content, readErr := io.ReadAll(io.LimitReader(file, limit))
	closeErr := file.Close()

	if readErr != nil || closeErr != nil {
		return nil
	}

	return content
}

// owners are the packages that record the given paths; a path that several packages record names none.
func owners(index *vdb.Index, names ...string) []string {
	var packages []string

	for _, name := range names {
		if name == "" {
			continue
		}

		owner, owned := index.Lookup(name)
		if owned && owner.Package != vdb.SeveralPackages {
			packages = append(packages, index.Packages()[owner.Package].CPV.String())
		}
	}

	slices.Sort(packages)

	return slices.Compact(packages)
}
