// Package revdepcmd implements "glus revdep".
package revdepcmd

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus revdep"

// Consistent is what glus revdep writes when nothing is broken, in the words of revdep-rebuild.
const Consistent = "Your system is consistent"

const usage = `usage: glus revdep [options] [-- EMERGE_OPTION...]

Finds the installed programs and libraries that need a library the system no longer has, as revdep-rebuild of
gentoolkit does, and builds again with emerge --oneshot --complete-graph=y --keep-going the slots of the packages
that installed them, going on with the others when one fails. It searches /bin, /usr/bin, the PATH and ROOTPATH of
/etc/profile.env, the directories of /etc/ld.so.conf and the SEARCH_DIRS of /etc/revdep-rebuild, without its
SEARCH_DIRS_MASK and the kernel modules. Each ELF program or library must find every library it needs among those of
its class, 32 or 64 bits, but for those of LD_LIBRARY_MASK, and each libtool archive the libraries of its
dependency_libs. SEARCH_DIRS, SEARCH_DIRS_MASK and LD_LIBRARY_MASK in the environment add to those of
/etc/revdep-rebuild.

With -i, the packages to build again show on a full-screen list: Enter tells their broken files, Space leaves one
out, t shows or hides how long building each one takes, by the emerge log, and e builds the others at once, on the
running system alone. Without a terminal, -i builds nothing and lists the broken files, as --list does.

Options:
  -p, --pretend      show what emerge would build again, with emerge --pretend
  -l, --list         list the broken files and their packages, and build nothing
  -i, --interactive  choose on a full-screen list what is built again
  -t, --time         tell how long building each package of the broken files takes, and all of them, by the emerge log;
                     the list of -i opens with it, as t shows it
  --root DIR         check the system mounted at DIR instead of /; implies --list but with -i

The options after -- go to emerge. They follow --keep-going, so that --keep-going=n there turns it off.

Exit status: 0 nothing is broken, or emerge built again what it can, which --pretend only shows: a file of no package
or of no installable version is reported and left; 1 with --list, or -i left without e, something is broken; 2 usage
errors; 3 incomplete: the system could not be read; else the status of emerge.
`

// errInteractive refuses -l with -i, which lists the broken files when it builds nothing.
var errInteractive = errors.New("-i and -l do not go together")

type options struct {
	// console opens the terminal of the full-screen list of -i; without it, -i lists the broken files.
	console func() (tui.Console, error)
	root    string
	// elsewhere is the --root of another system than the running one, whose packages -i does not build.
	elsewhere string
	search    revdep.Options
	// program is the emerge that builds the packages again.
	program     string
	emerge      []string
	pretend     bool
	list        bool
	interactive bool
	times       bool
}

// Run runs "glus revdep" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts.search = revdep.Options{
		SearchDirs:     os.Getenv("SEARCH_DIRS"),
		SearchDirsMask: os.Getenv("SEARCH_DIRS_MASK"),
		LibraryMask:    os.Getenv("LD_LIBRARY_MASK"),
	}

	if opts.interactive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := new(options)
	opts.program = "emerge"

	flags := cli.Flags(command)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.list, "l", false, "")
	flags.BoolVar(&opts.list, "list", false, "")
	flags.BoolVar(&opts.interactive, "i", false, "")
	flags.BoolVar(&opts.interactive, "interactive", false, "")
	flags.BoolVar(&opts.times, "t", false, "")
	flags.BoolVar(&opts.times, "time", false, "")
	flags.StringVar(&opts.root, "root", "", "")

	emerge, err := cli.EmergeArgs(flags, args)
	if err != nil {
		return nil, err
	}

	opts.emerge = emerge

	if opts.interactive && opts.list {
		return nil, errInteractive
	}

	// The list of -i builds another root nothing either: it says so.
	opts.list = opts.list || opts.root != "" && !opts.interactive
	opts.elsewhere = cli.Elsewhere(opts.root)

	return opts, nil
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	broken, err := revdep.Find(ctx, root, opts.search)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if len(broken) == 0 {
		return cli.Write(stdout, Consistent+"\n", cli.ExitOK)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	names := make([]string, 0, len(broken))
	for _, file := range broken {
		names = append(names, file.Path)
	}

	owners, err := revdep.Owners(ctx, root, database, names)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if opts.interactive {
		return browse(ctx, opts, root, broken, owners, stdout, stderr)
	}

	status := cli.Write(stdout, report(broken, owners)+buildTimes(opts, owners), cli.ExitOK)
	if status != cli.ExitOK || opts.list {
		return max(status, cli.ExitFound)
	}

	targets, status := installable(ctx, root, owners, stderr)
	if status != cli.ExitOK || len(targets) == 0 {
		return status
	}

	return rebuild(ctx, opts, targets, stdout, stderr)
}

// rebuild builds the slots of targets again with emerge, and returns its status.
func rebuild(ctx context.Context, opts *options, targets []string, stdout, stderr io.Writer) int {
	run := &cli.Emerge{
		Stdout: stdout, Stderr: stderr, Command: command, Program: opts.program, Env: nil, Pretend: opts.pretend,
	}

	// Before the options of the user, so that a --keep-going=n of theirs, which comes later, wins.
	options := slices.Concat([]string{"--keep-going"}, opts.emerge)

	return run.Run(ctx, nil, options, []string{"--oneshot", "--complete-graph=y"}, targets)
}

// report is a line for each broken file: its packages, and what it misses.
func report(broken []revdep.Broken, owners map[string][]vdb.Package) string {
	lines := make([]string, 0, len(broken))

	for _, file := range broken {
		names := make([]string, 0, len(owners[file.Path]))
		for _, pkg := range owners[file.Path] {
			names = append(names, pkg.CPV.String())
		}

		if len(names) == 0 {
			names = []string{"no package"}
		}

		quoted := make([]string, 0, len(file.Missing))
		for _, missing := range file.Missing {
			quoted = append(quoted, cli.Quote(missing))
		}

		lines = append(lines, cli.Quote(file.Path)+" ("+strings.Join(names, ", ")+") needs "+
			strings.Join(quoted, ", ")+"\n")
	}

	return strings.Join(lines, "")
}

// buildTimes is, with -t, a line for each package of owners with how long building it takes, and another for all.
func buildTimes(opts *options, owners map[string][]vdb.Package) string {
	if !opts.times {
		return ""
	}

	builds := map[string]struct{}{}

	for _, packages := range owners {
		for _, pkg := range packages {
			builds[pkg.CPV.String()] = struct{}{}
		}
	}

	versions := slices.Sorted(maps.Keys(builds))
	cells, total := historycmd.BuildTimes(opts.root, versions, versions)
	lines := make([]string, 0, len(versions)+1)

	for index, version := range versions {
		lines = append(lines, cells[index]+version+"\n")
	}

	if total != "" {
		lines = append(lines, "Build time: "+total+"\n")
	}

	return strings.Join(lines, "")
}

// installable are the slots of the packages of the broken files that emerge can install a version in, as atoms;
// it warns of the others, which emerge would refuse, building nothing.
func installable(ctx context.Context, root *fsroot.Root, owners map[string][]vdb.Package, stderr io.Writer) (
	[]string, int,
) {
	slots := map[string]struct{}{}

	for _, packages := range owners {
		for _, pkg := range packages {
			slots[pkg.CPV.CP()+":"+pkg.Slot.Main] = struct{}{}
		}
	}

	if len(slots) == 0 {
		return nil, cli.ExitOK
	}

	checker, err := update.New(ctx, root)
	if err != nil {
		return nil, fail(stderr, err, cli.ExitIncomplete)
	}

	results, err := checker.Check(ctx, slices.Sorted(maps.Keys(slots)), false)
	if err != nil {
		return nil, fail(stderr, err, cli.ExitIncomplete)
	}

	targets, warnings := update.Installable(results)

	lines := slices.Concat(checker.Problems, warnings)
	for index, warning := range lines {
		lines[index] = command + ": " + warning + "\n"
	}

	return targets, cli.Write(stderr, strings.Join(lines, ""), cli.ExitOK)
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Fail(stderr, command, err, code)
}
