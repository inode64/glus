package lostfiles

import (
	"cmp"
	"iter"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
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
	// mapsLimit bounds /proc/PID/maps, which a large program fills with thousands of mappings, /proc/PID/net/unix,
	// which has a line for each end of a connection, and the exports of the NFS server, with one for each client.
	mapsLimit = 16 << 20
	// ttyField is the position of tty_nr among the fields of /proc/PID/stat after the name of the program.
	ttyField = 4
)

// boundSocket is a line of /proc/PID/net/unix of a socket bound to a path, which may hold spaces: the inode of the
// socket, which is not that of its file, comes before it. The path of an abstract one, which has no file, starts
// with "@".
var boundSocket = regexp.MustCompile(`^(?:\S+\s+){6}(\d+) ([^@\n].*)`)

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
	holders map[string][]int
	// accepted are the files that services of installed packages hold, with the service that vouches for each.
	accepted map[string]string
	// sockets are the paths of the bound UNIX sockets of each network namespace, as boundSockets gives them.
	sockets   map[string]map[string]string
	paths     []string
	processes []Process
}

// held is what a process holds open, outside the kernel's own file systems.
type held struct {
	cwd         string
	descriptors []string
	// data are the files it maps without running them, code those it maps to run, such as libraries.
	data, code []string
	// written are the files it may write: descriptors open for writing and files mapped shared and writable.
	written []string
}

// readOpenFiles lists what the processes of <root>/proc hold open: descriptors, working directories and mapped
// files. Unless everyNamespace, processes in another mount namespace, such as containers, see other files under the
// same paths and are left out; those that end or cannot be read meanwhile are left out too. With accept it also
// collects the files that services of installed packages hold, as servicePackage tells them.
func readOpenFiles(root *fsroot.Root, index *pkgdb.Index, accept, everyNamespace bool) *openFiles {
	open := &openFiles{
		holders: map[string][]int{}, accepted: map[string]string{}, sockets: map[string]map[string]string{},
		paths: nil, processes: nil,
	}

	namespace, err := root.Readlink(procDir + "/self/ns/mnt")
	if err != nil {
		return open
	}

	entries, err := root.ReadDir(procDir)
	if err != nil {
		return open
	}

	// The scan itself vouches for nothing, such as the file its output goes to.
	self, err := root.Readlink(procDir + "/self")
	if err != nil {
		self = ""
	}

	for _, entry := range entries {
		open.read(root, index, entry.Name(), namespace, everyNamespace, accept && entry.Name() != self)
	}

	for name := range open.holders {
		open.paths = append(open.paths, name)
	}

	slices.Sort(open.paths)

	return open
}

// read adds what the process of the /proc entry name holds open, when it runs in namespace or everyNamespace, and
// with accept takes what it holds as a service of a package as that package's.
func (o *openFiles) read(root *fsroot.Root, index *pkgdb.Index, name, namespace string, everyNamespace, accept bool) {
	pid, err := strconv.Atoi(name)
	if err != nil {
		return
	}

	dir := path.Join(procDir, name)

	mounts, err := root.Readlink(dir + "/ns/mnt")
	if err != nil || mounts != namespace && !everyNamespace {
		return
	}

	// Kernel threads have no executable.
	exe, err := root.Readlink(dir + "/exe")
	if err != nil {
		return
	}

	files := readHeld(root, dir, o.socketsOf(root, dir), accept)

	all := files.all()
	if len(all) == 0 {
		return
	}

	args := fromDir(arguments(root, dir), files.cwd)
	process := Process{Exe: exe, Script: script(root, args, index), Comm: comm(root, dir), Packages: nil, PID: pid}
	// A program replaced by an update runs on as "PATH (deleted)"; PATH now holds its new version.
	process.Packages = owners(index, strings.TrimSuffix(exe, deletedSuffix), process.Script)
	o.add(process, all)

	if !accept {
		return
	}

	pkg := servicePackage(root, dir, index, process, args)
	if pkg != "" {
		o.accept(process, pkg, files.own())
	}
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

// accept takes the files a service of pkg holds as its own, unless another one already vouches for them.
func (o *openFiles) accept(process Process, pkg string, files []string) {
	reason := "held open by " + pkg + " (" + process.Comm + ", pid " + strconv.Itoa(process.PID) + ")"

	for _, name := range files {
		if _, accepted := o.accepted[name]; !accepted {
			o.accepted[name] = reason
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

// socketsOf are the bound UNIX sockets of the network namespace of the process at dir, which many share.
func (o *openFiles) socketsOf(root *fsroot.Root, dir string) map[string]string {
	namespace, err := root.Readlink(dir + "/ns/net")
	if err != nil {
		namespace = dir
	}

	if o.sockets[namespace] == nil {
		o.sockets[namespace] = boundSockets(root, dir)
	}

	return o.sockets[namespace]
}

// boundSockets are the paths that the UNIX sockets which the process at dir sees were bound to, as they were given,
// by the links of their descriptors, which do not tell the path.
func boundSockets(root *fsroot.Root, dir string) map[string]string {
	bound := map[string]string{}

	for line := range strings.Lines(string(readSmall(root, dir+"/net/unix", mapsLimit))) {
		fields := boundSocket.FindStringSubmatch(line)
		if fields != nil {
			bound["socket:["+fields[1]+"]"] = fields[2]
		}
	}

	return bound
}

// readHeld reads what the process at dir holds open: its working directory, descriptors, with the paths of sockets,
// and mapped files.
func readHeld(root *fsroot.Root, dir string, sockets map[string]string, accept bool) held {
	files := held{cwd: "", descriptors: nil, data: nil, code: nil, written: nil}

	cwd, err := root.Readlink(dir + "/cwd")
	if err == nil && keptPath(cwd) {
		files.cwd = path.Clean(cwd)
	}

	for fd, name := range openDescriptors(root, dir, files.cwd, sockets) {
		files.descriptors = append(files.descriptors, name)

		if accept {
			flags, ok := descriptorFlags(root, dir, fd)
			if ok && flags&unix.O_ACCMODE != unix.O_RDONLY {
				files.written = append(files.written, name)
			}
		}
	}

	for _, mapping := range mappedFiles(root, dir) {
		switch {
		case !keptPath(mapping.name):
		case mapping.code:
			files.code = append(files.code, path.Clean(mapping.name))
		default:
			files.data = append(files.data, path.Clean(mapping.name))
			if mapping.written {
				files.written = append(files.written, path.Clean(mapping.name))
			}
		}
	}

	return files
}

// openDescriptors yields the descriptor number and path for each file the process at dir holds open, and for each
// socket of sockets, as boundSockets gives them for a process that works in cwd.
func openDescriptors(root *fsroot.Root, dir, cwd string, sockets map[string]string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		descriptors, err := root.ReadDir(dir + "/fd")
		if err != nil {
			return
		}

		for _, descriptor := range descriptors {
			fd := descriptor.Name()

			target, err := root.Readlink(path.Join(dir, "fd", fd))
			if bound, isBound := sockets[target]; isBound {
				target = socketPath(root, bound, cwd)
			}

			if err == nil && keptPath(target) && !yield(fd, path.Clean(target)) {
				return
			}
		}
	}
}

// socketPath is the file of a socket that a process working in cwd bound to the path bound, which may be relative, or
// lead through links, as /var/run to /run.
func socketPath(root *fsroot.Root, bound, cwd string) string {
	if !path.IsAbs(bound) {
		bound = path.Join(cwd, bound)
	}

	return pkgdb.Canonical(root, bound)
}

// all are the paths the process holds, sorted, each once.
func (h held) all() []string {
	all := slices.Concat(h.descriptors, h.data, h.code)
	if h.cwd != "" {
		all = append(all, h.cwd)
	}

	slices.Sort(all)

	return slices.Compact(all)
}

// own are the files that a service holds as its own, sorted, each once: those it may write. What it only reads may
// be another program's, as the logs that a log shipper reads, its working directory is only where it runs, and the
// code it maps, such as a library or a plugin, may be a copy made by hand that it loads.
func (h held) own() []string {
	code := slices.Sorted(slices.Values(h.code))
	own := slices.DeleteFunc(slices.Clone(h.written), func(name string) bool {
		_, found := slices.BinarySearch(code, name)

		return found
	})

	slices.Sort(own)

	return slices.Compact(own)
}

// A process may close a descriptor before its flags can be read. Unknown access never vouches for a file.
func descriptorFlags(root *fsroot.Root, dir, fd string) (uint64, bool) {
	for line := range strings.Lines(string(readSmall(root, path.Join(dir, "fdinfo", fd), smallLimit))) {
		if value, found := strings.CutPrefix(line, "flags:"); found {
			flags, err := strconv.ParseUint(strings.TrimSpace(value), 8, 32)

			return flags, err == nil
		}
	}

	return 0, false
}

// keptPath tells whether a path a process holds is worth keeping: absolute, still there and outside the kernel's
// own file systems.
func keptPath(name string) bool {
	return strings.HasPrefix(name, "/") && !strings.HasSuffix(name, deletedSuffix) && !kernelPath(name)
}

func kernelPath(name string) bool {
	return fsroot.WithinAny(name, procDir, "/sys", "/dev")
}

// mapping is a file of /proc/PID/maps; code tells whether it is mapped to run, written whether it is mapped shared
// and writable, so that what the process writes there reaches the file.
type mapping struct {
	name          string
	code, written bool
}

// mappedFiles are the files of /proc/PID/maps. The path is the rest of a line from its first "/": the fields
// before it hold none. The second field holds the permissions, with an "x" for code.
func mappedFiles(root *fsroot.Root, dir string) []mapping {
	var mapped []mapping

	for line := range strings.Lines(string(readSmall(root, dir+"/maps", mapsLimit))) {
		start := strings.IndexByte(line, '/')
		if start < 0 {
			continue
		}

		var permissions string
		if fields := strings.Fields(line[:start]); len(fields) > 1 {
			permissions = fields[1]
		}

		mapped = append(mapped, mapping{
			name:    strings.TrimSuffix(line[start:], "\n"),
			code:    strings.Contains(permissions, "x"),
			written: strings.Contains(permissions, "w") && strings.HasSuffix(permissions, "s"),
		})
	}

	return mapped
}

func comm(root *fsroot.Root, dir string) string {
	content := readSmall(root, dir+"/comm", smallLimit)

	return strings.TrimSpace(string(content))
}

// arguments are the first arguments after the program name of the process at dir, those that may name the script
// an interpreter runs.
func arguments(root *fsroot.Root, dir string) []string {
	args := strings.Split(string(readSmall(root, dir+"/cmdline", smallLimit)), "\x00")

	return args[1:min(len(args), maxScriptArgs+1)]
}

// fromDir makes the relative arguments of a process absolute from dir, its working directory, where an interpreter
// opens a script such as "./run.sh". Options stay as they are, and so does every argument when dir is unknown.
func fromDir(args []string, dir string) []string {
	resolved := make([]string, 0, len(args))

	for _, arg := range args {
		if dir != "" && arg != "" && !strings.HasPrefix(arg, "/") && !strings.HasPrefix(arg, "-") {
			arg = path.Join(dir, arg)
		}

		resolved = append(resolved, arg)
	}

	return resolved
}

// script is the first of args that is a file a package records. Only such paths are kept, so no other argument,
// which might be a password, is ever reported.
func script(root *fsroot.Root, args []string, index *pkgdb.Index) string {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "/") {
			continue
		}

		if _, owned := index.Lookup(pkgdb.Canonical(root, arg)); owned {
			return pkgdb.Canonical(root, arg)
		}
	}

	return ""
}

// servicePackage names the installed package whose program the process at dir runs as a service, or is empty.
// The program is one that a package records, run without a controlling terminal: a command from a shell has one,
// and an editor or a pager would otherwise vouch for the lost file it shows. An interpreter is the program of the
// script it runs when a package records it, of its own package when no argument names a path that no package
// records, and of none when it runs code copied by hand.
func servicePackage(root *fsroot.Root, dir string, index *pkgdb.Index, process Process, args []string) string {
	program, recorded := ownerOf(index, strings.TrimSuffix(process.Exe, deletedSuffix))
	if !recorded || hasTerminal(root, dir) {
		return ""
	}

	if !interpreter(program) {
		return program.String()
	}

	runs, recorded := ownerOf(index, process.Script)

	switch {
	case recorded:
		return runs.String()
	case namesUnrecorded(root, index, args):
		return ""
	default:
		return program.String()
	}
}

// interpreter tells whether the programs of pkg run code that their arguments name: languages, shells and Java, by
// their names on Gentoo and on Debian and Ubuntu.
func interpreter(pkg pkgdb.Package) bool {
	category, _, _ := strings.Cut(pkg.Name, "/")

	switch {
	case category == "app-shells" || category == "dev-java" || category == "dev-lang":
		return true
	case pkg.Name == "net-libs/nodejs":
		return true
	case slices.ContainsFunc(debianInterpreters(), func(language string) bool {
		return strings.HasPrefix(pkg.Name, language)
	}):
		return true
	default:
		return slices.Contains([]string{
			"bash",
			"dash",
			"zsh",
			"ksh",
			"mksh",
			"tcsh",
			"csh",
			"fish",
			"busybox",
			"busybox-static",
			"perl",
			"perl-base",
			"nodejs",
		}, pkg.Name)
	}
}

// debianInterpreters begin the names of the packages of Debian and Ubuntu whose programs run code, by the version of
// their language: python3.13-minimal, ruby3.3, php8.4-cli, lua5.4, tcl8.6. Taking a package for one asks more of the
// files that its programs keep open, never less.
func debianInterpreters() []string {
	return []string{
		"python",
		"pypy",
		"ruby",
		"jruby",
		"php",
		"lua",
		"tcl",
		"erlang-base",
		"openjdk-",
		"mono-runtime",
		"r-base-core",
		"guile-",
		"elixir",
	}
}

// hasTerminal tells whether the process at dir has a controlling terminal. One whose status cannot be read counts
// as having one, so that it vouches for nothing.
func hasTerminal(root *fsroot.Root, dir string) bool {
	stat := string(readSmall(root, dir+"/stat", smallLimit))

	// The name of the program, in parentheses, may hold spaces and parentheses of its own.
	_, after, found := strings.CutLast(stat, ")")
	if !found {
		return true
	}

	fields := strings.Fields(after)

	return len(fields) <= ttyField || fields[ttyField] != "0"
}

// namesUnrecorded tells whether one of args names a path that exists and that no package records.
func namesUnrecorded(root *fsroot.Root, index *pkgdb.Index, args []string) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "/") {
			continue
		}

		name := pkgdb.Canonical(root, arg)
		if _, owned := index.Lookup(name); owned {
			continue
		}

		_, err := root.Lstat(name)
		if err == nil {
			return true
		}
	}

	return false
}

// ownerOf is the package that alone records name.
func ownerOf(index *pkgdb.Index, name string) (pkgdb.Package, bool) {
	if name == "" {
		return pkgdb.Package{}, false
	}

	owner, owned := index.Lookup(name)
	if !owned || owner.Package < 0 {
		return pkgdb.Package{}, false
	}

	return index.Packages()[owner.Package], true
}

// readSmall reads at most limit bytes of name. A file that cannot be read, or only in part, loses a name or a
// mapping, never the scan.
func readSmall(root *fsroot.Root, name string, limit int64) []byte {
	content, err := root.ReadFileLimit(name, limit)
	if err != nil {
		return nil
	}

	return content
}

// owners are the packages that record the given paths; a path that several packages record names none.
func owners(index *pkgdb.Index, names ...string) []string {
	var packages []string

	for _, name := range names {
		if name == "" {
			continue
		}

		owner, owned := index.Lookup(name)
		if owned && owner.Package != pkgdb.SeveralPackages {
			packages = append(packages, index.Packages()[owner.Package].String())
		}
	}

	slices.Sort(packages)

	return slices.Compact(packages)
}
