// Package revdepcmd implements "glus revdep".
package revdepcmd

import (
	"context"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

// Consistent is what glus revdep writes when nothing is broken, in the words of revdep-rebuild.
const Consistent = "Your system is consistent"

const usage = `usage: glus revdep [options] [-- EMERGE_OPTION...]

Finds the installed programs and libraries that need a library the system no longer has, as revdep-rebuild of
gentoolkit does, and builds again with emerge --oneshot --complete-graph=y the slots of the packages that installed
them. It searches /bin, /usr/bin, the PATH and ROOTPATH of /etc/profile.env, the directories of /etc/ld.so.conf and
the SEARCH_DIRS of /etc/revdep-rebuild, without its SEARCH_DIRS_MASK and the kernel modules. Each ELF program or
library must find every library it needs among those of its class, 32 or 64 bits, but for those of LD_LIBRARY_MASK,
and each libtool archive the libraries of its dependency_libs. SEARCH_DIRS, SEARCH_DIRS_MASK and LD_LIBRARY_MASK in
the environment add to those of /etc/revdep-rebuild.

Options:
  -p, --pretend    show what emerge would build again, with emerge --pretend
  -l, --list       list the broken files and their packages, and build nothing
  --root DIR       check the system mounted at DIR instead of /; implies --list

The options after -- go to emerge.

Exit status: 0 nothing is broken, or emerge built it again; 1 with --list, something is broken; 2 usage errors;
3 incomplete: the system could not be read; else the status of emerge.
`

// errArguments reports words before -- that are not options.
var errArguments = errors.New("the options of emerge go after --")

type options struct {
	root   string
	search revdep.Options
	// program is the emerge that builds the packages again.
	program string
	emerge  []string
	pretend bool
	list    bool
}

// Run runs "glus revdep" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return cli.Write(stdout, usage, cli.ExitOK)
	}

	if err != nil {
		return cli.Write(stderr, "glus revdep: "+err.Error()+"\n\n"+usage, cli.ExitUsage)
	}

	opts.search = revdep.Options{
		SearchDirs:     os.Getenv("SEARCH_DIRS"),
		SearchDirsMask: os.Getenv("SEARCH_DIRS_MASK"),
		LibraryMask:    os.Getenv("LD_LIBRARY_MASK"),
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := new(options)
	opts.program = "emerge"

	flags := flag.NewFlagSet("glus revdep", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.list, "l", false, "")
	flags.BoolVar(&opts.list, "list", false, "")
	flags.StringVar(&opts.root, "root", "", "")

	err := flags.Parse(args)
	if err != nil {
		return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
	}

	rest := flags.Args()
	if len(rest) > 0 && (len(args) == len(rest) || args[len(args)-len(rest)-1] != "--") {
		return nil, errArguments
	}

	opts.emerge = rest
	opts.list = opts.list || opts.root != ""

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

	status := cli.Write(stdout, report(broken, owners), cli.ExitOK)
	if status != cli.ExitOK || opts.list {
		return max(status, cli.ExitFound)
	}

	targets, status := installable(ctx, root, owners, stderr)
	if status != cli.ExitOK || len(targets) == 0 {
		return status
	}

	return emerge(ctx, opts, targets, stdout, stderr)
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
		lines[index] = "glus revdep: " + warning + "\n"
	}

	return targets, cli.Write(stderr, strings.Join(lines, ""), cli.ExitOK)
}

// emerge builds the targets again, and returns the exit status of emerge.
func emerge(ctx context.Context, opts *options, targets []string, stdout, stderr io.Writer) int {
	args := slices.Concat(opts.emerge, []string{"--oneshot", "--complete-graph=y"})
	if opts.pretend {
		args = append(args, "--pretend")
	}

	args = slices.Concat(args, []string{"--"}, targets)

	status := cli.Write(stdout, "emerge "+strings.Join(args, " ")+"\n", cli.ExitOK)
	if status != cli.ExitOK {
		return status
	}

	program, err := exec.LookPath(opts.program)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // emerge, as PATH finds it.
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// emerge gets a signal of the terminal or of glus update itself, which ends its process group; a cancellation
	// that reaches glus alone passes on to it as the SIGTERM that lets it clean up.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }

	err = cmd.Run()

	exited, ok := errors.AsType[*exec.ExitError](err)
	if ok && exited.ExitCode() > 0 {
		return exited.ExitCode()
	}

	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	return cli.ExitOK
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Write(stderr, "glus revdep: "+err.Error()+"\n", code)
}
