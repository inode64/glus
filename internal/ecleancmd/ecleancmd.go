// Package ecleancmd implements "glus eclean".
package ecleancmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/eclean"
)

const command = "glus eclean"

// What glus eclean cleans: the source archives or the binary packages.
const (
	whatDistfiles = "distfiles"
	whatPackages  = "packages"
)

const usage = `usage: glus eclean [options] distfiles|packages

Removes what the installed packages no longer need, as eclean --deep of gentoolkit does: with distfiles, the files
of DISTDIR that no installed version fetches, and the checkouts of its git3-src that no installed live package
keeps; with packages, the binary packages of PKGDIR that are not the build of an installed version, with their
debug tarballs, and those that are not valid. emaint binhost --fix then brings the index of PKGDIR up to date.

The exclusion file, /etc/eclean/distfiles.exclude or /etc/eclean/packages.exclude, keeps the files of the packages
it names, a line each: a category, category/name, or !category/name for a package of a kept category that is
cleaned all the same. Any other line keeps the distfile of that name, and those whose names it matches from their
start as a regular expression. A broken link at the system file or its directory stops the cleaning with status 3.

With -i, what would be removed shows on a full-screen list, the largest first: Space keeps a file for this run, a
keeps it for good with a line of the exclusion file, s sorts by size or by name, and r removes the others after a
y. Quitting with q keeps the rules added with a. Without a terminal, -i removes nothing and lists them, as -p does.

Options:
  -p, --pretend            list what would be removed, and remove nothing
  -i, --interactive        choose on a full-screen list what is removed
  -e, --exclude-file FILE  read the existing FILE instead and save the rules added with a there

Exit status: 0 done, 1 a removal or emaint failed, 2 usage error including an invalid -e file at startup,
3 the system could not be read or the run was stopped.
`

var (
	// errArguments reports a command line without one of the two things to clean.
	errArguments = errors.New("clean distfiles or packages")
	// errInteractive refuses -p with -i, which removes nothing until r anyway.
	errInteractive = errors.New("-i and -p do not go together: -i removes nothing until r")
	// errEmaint reports that emaint could not bring the index of the binary packages up to date.
	errEmaint = errors.New("emaint binhost --fix failed; the index of the binary packages may name removed ones")
	// errCleaned refuses to keep a package that a line with ! of the exclusion file cleans all the same.
	errCleaned = errors.New("the exclusion file cleans the package all the same: drop that line first")
	// errUnnamed refuses to keep a distfile whose name no line tells, as one that starts with # does.
	errUnnamed    = errors.New("no line of an exclusion file keeps such a name")
	errNotRegular = errors.New("can only add exclusions to a regular file")
)

// exitFailed tells that something could not be removed, or that emaint failed.
const exitFailed = 1

type options struct {
	// console opens the terminal of the full-screen list of -i; without it, -i lists what would be removed.
	console func() (tui.Console, error)
	root    string
	exclude string
	// what is distfiles or packages.
	what string
	// reindex is the command that brings the index of the binary packages up to date.
	reindex     []string
	pretend     bool
	interactive bool
}

// Run runs "glus eclean" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	if opts.interactive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := new(options)
	opts.reindex = []string{"emaint", "binhost", "--fix"}

	flags := cli.Flags(command)

	cli.BoolFlag(flags, &opts.pretend, "p", "pretend")
	cli.BoolFlag(flags, &opts.interactive, "i", "interactive")
	flags.StringVar(&opts.exclude, "e", "", "")
	flags.StringVar(&opts.exclude, "exclude-file", "", "")

	err := flags.Parse(args)
	if err != nil {
		return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
	}

	if flags.NArg() != 1 || flags.Arg(0) != whatDistfiles && flags.Arg(0) != whatPackages {
		return nil, errArguments
	}

	if opts.interactive && opts.pretend {
		return nil, errInteractive
	}

	opts.what = flags.Arg(0)

	return opts, nil
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	excl, err := eclean.ReadExclusions(root, opts.exclude, opts.what)
	if err != nil {
		if opts.exclude == "" {
			return fail(stderr, err, cli.ExitIncomplete)
		}

		return fail(stderr, err, cli.ExitUsage)
	}

	found, err := scan(ctx, opts, root, excl)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	status := cli.ExitOK
	for _, warning := range found.warnings {
		status = max(status, cli.Write(stderr, command+": "+cli.Quote(warning)+"\n", cli.ExitOK))
	}

	if opts.interactive {
		return max(status, browse(ctx, opts, root, found, stdout, stderr))
	}

	return max(status, clean(ctx, opts, found, stdout, stderr))
}

// unneeded are the files that the cleaning would remove, and the system that they are of.
type unneeded struct {
	system   *eclean.System
	files    []eclean.File
	warnings []string
}

// scan reads the system at root and finds the files that nothing needs and excl does not keep.
func scan(ctx context.Context, opts *options, root *fsroot.Root, excl *eclean.Exclusions) (*unneeded, error) {
	err := checkMounts(root, opts.what)
	if err != nil {
		return nil, err
	}

	system, err := eclean.Open(ctx, root)
	if err != nil {
		return nil, err
	}

	found := &unneeded{system: system, files: nil, warnings: nil}

	if opts.what == whatDistfiles {
		found.files, err = system.Distfiles(ctx, excl)
	} else {
		found.files, found.warnings, err = system.Packages(ctx, excl)
	}

	return found, err
}

// checkMounts fails when a directory that the cleaning of what reads is not mounted: without the repositories, the
// distfiles of the packages that the exclusions keep would go.
func checkMounts(root *fsroot.Root, what string) error {
	vars, err := config.Vars(root)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}

	dirs := []string{vars["PKGDIR"]}
	if what == whatDistfiles {
		dirs = append(config.Dirs(root), vars["DISTDIR"])
	}

	return fstab.Check(root, fstab.MountInfo, dirs...)
}

// clean removes the files of found, or with --pretend lists them, and tells what that frees. Once ctx ends, it leaves
// the rest.
func clean(ctx context.Context, opts *options, found *unneeded, stdout, stderr io.Writer) int {
	if len(found.files) == 0 {
		return cli.Write(stdout, "No "+opts.what+" to remove\n", cli.ExitOK)
	}

	var (
		size    int64
		removed int
		status  = cli.ExitOK
	)

	for _, file := range found.files {
		err := ctx.Err()
		if err != nil {
			status = max(status, fail(stderr, fmt.Errorf("remove the %s: %w", opts.what, err), cli.ExitIncomplete))

			break
		}

		if !opts.pretend {
			err = found.system.Remove(file)
			if err != nil {
				status = max(status, fail(stderr, err, exitFailed))

				continue
			}
		}

		size += file.Size
		removed++
		status = max(status, cli.Write(stdout, cli.Quote(file.Path())+" ("+cli.Human(file.Size)+")\n", cli.ExitOK))
	}

	verb := "Removed "
	if opts.pretend {
		verb = "Would remove "
	}

	status = max(status, cli.Write(stdout, verb+cli.Plural(removed, "file", "files")+", "+cli.Human(size)+"\n",
		cli.ExitOK))

	if opts.what == whatPackages && removed > 0 && !opts.pretend {
		// A run that was stopped leaves no removed package in the index: emaint would not start with its context.
		if ctx.Err() != nil {
			ctx = context.WithoutCancel(ctx)
		}

		status = max(status, reindex(ctx, opts, stdout, stderr))
	}

	return status
}

// reindex brings the index of the binary packages up to date with emaint, as eclean does.
func reindex(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	cmd := exec.CommandContext(ctx, opts.reindex[0], opts.reindex[1:]...) //nolint:gosec // emaint, as PATH finds it.
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }

	err := cmd.Run()
	if err != nil {
		return fail(stderr, errEmaint, exitFailed)
	}

	return cli.ExitOK
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}
