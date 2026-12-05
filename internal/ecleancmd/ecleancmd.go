// Package ecleancmd implements "glus eclean".
package ecleancmd

import (
	"context"
	"errors"
	"flag"
	"io"
	"os/exec"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/eclean"
)

const usage = `usage: glus eclean [options] distfiles|packages

Removes what the installed packages no longer need, as eclean --deep of gentoolkit does: with distfiles, the files
of DISTDIR that no installed version fetches, and the checkouts of its git3-src that no installed live package
keeps; with packages, the binary packages of PKGDIR that are not the build of an installed version, with their
debug tarballs, and those that are not valid. emaint binhost --fix then brings the index of PKGDIR up to date.

The exclusion file, /etc/eclean/distfiles.exclude or /etc/eclean/packages.exclude, keeps the files of the packages
it names, a line each: a category, category/name, or !category/name for a package of a kept category that is
cleaned all the same. Any other line is a regular expression that keeps the distfiles whose names it matches from
their start.

Options:
  -p, --pretend            list what would be removed, and remove nothing
  -e, --exclude-file FILE  read the exclusions from FILE instead

Exit status: 0 done; 1 something could not be removed, or emaint failed; 2 usage errors; 3 incomplete: the system
could not be read.
`

var (
	// errArguments reports a command line without one of the two things to clean.
	errArguments = errors.New("clean distfiles or packages")
	// errEmaint reports that emaint could not bring the index of the binary packages up to date.
	errEmaint = errors.New("emaint binhost --fix failed; the index of the binary packages may name removed ones")
)

// exitFailed tells that something could not be removed, or that emaint failed.
const exitFailed = 1

type options struct {
	root    string
	exclude string
	// what is distfiles or packages.
	what string
	// reindex is the command that brings the index of the binary packages up to date.
	reindex []string
	pretend bool
}

// Run runs "glus eclean" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return cli.Write(stdout, usage, cli.ExitOK)
	}

	if err != nil {
		return cli.Write(stderr, "glus eclean: "+err.Error()+"\n\n"+usage, cli.ExitUsage)
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := new(options)
	opts.reindex = []string{"emaint", "binhost", "--fix"}

	flags := flag.NewFlagSet("glus eclean", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.StringVar(&opts.exclude, "e", "", "")
	flags.StringVar(&opts.exclude, "exclude-file", "", "")

	err := flags.Parse(args)
	if err != nil {
		return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
	}

	if flags.NArg() != 1 || flags.Arg(0) != "distfiles" && flags.Arg(0) != "packages" {
		return nil, errArguments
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
		return fail(stderr, err, cli.ExitUsage)
	}

	system, err := eclean.Open(ctx, root)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	var (
		files    []eclean.File
		warnings []string
	)

	if opts.what == "distfiles" {
		files, err = system.Distfiles(ctx, excl)
	} else {
		files, warnings, err = system.Packages(ctx, excl)
	}

	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	status := cli.ExitOK
	for _, warning := range warnings {
		status = max(status, cli.Write(stderr, "glus eclean: "+warning+"\n", cli.ExitOK))
	}

	return max(status, clean(ctx, opts, system, files, stdout, stderr))
}

// clean removes files, or with --pretend lists them, and tells what that frees.
func clean(ctx context.Context, opts *options, system *eclean.System, files []eclean.File,
	stdout, stderr io.Writer,
) int {
	if len(files) == 0 {
		return cli.Write(stdout, "No "+opts.what+" to remove\n", cli.ExitOK)
	}

	var (
		size    int64
		removed int
		status  = cli.ExitOK
	)

	for _, file := range files {
		if !opts.pretend {
			err := system.Remove(file)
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

	if opts.what == "packages" && removed > 0 && !opts.pretend {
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
	return cli.Write(stderr, "glus eclean: "+err.Error()+"\n", status)
}
