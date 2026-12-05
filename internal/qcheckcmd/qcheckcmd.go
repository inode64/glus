// Package qcheckcmd implements "glus qcheck".
package qcheckcmd

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

// errNoMatch reports an atom that matches no installed package.
var errNoMatch = errors.New("no installed package matches")

const usage = `usage: glus qcheck [options] [PACKAGE...]

Checks that the files of the installed packages are as Portage recorded them in CONTENTS, as qcheck of
portage-utils does: each path must exist with the recorded kind, each file must keep its MD5 checksum and its
modification time, and each symbolic link its target. Portage records no sizes or permissions to compare. The
paths below CONFIG_PROTECT are left out, as they are there to be edited, but for those below CONFIG_PROTECT_MASK.

PACKAGE is an atom, such as sys-apps/portage, portage or >=sys-apps/portage-3.0; without one, every installed
package is checked.

Options:
  --root DIR       check the system mounted at DIR instead of /
  --protected      also check the paths below CONFIG_PROTECT
  --no-checksum    compare no checksums, which reads no files
  --no-mtime       compare no modification times

Each path that differs is a line with its package and what differs; a summary follows on standard error.

Exit status: 0 every path is as recorded, 1 some paths differ, 2 usage or configuration errors, 3 incomplete: a
package or a file could not be read.
`

type options struct {
	root       string
	packages   []string
	protected  bool
	noChecksum bool
	noMTime    bool
}

// Run runs "glus qcheck" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return cli.Write(stdout, usage, cli.ExitOK)
	}

	if err != nil {
		return cli.Write(stderr, "glus qcheck: "+err.Error()+"\n\n"+usage, cli.ExitUsage)
	}

	out := bufio.NewWriter(stdout)
	status := run(ctx, opts, out, stderr)

	if out.Flush() != nil && status != cli.ExitUsage {
		return cli.ExitIncomplete
	}

	return status
}

func parse(args []string) (*options, error) {
	opts := options{root: "/", packages: nil, protected: false, noChecksum: false, noMTime: false}

	flags := flag.NewFlagSet("glus qcheck", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.protected, "protected", false, "")
	flags.BoolVar(&opts.noChecksum, "no-checksum", false, "")
	flags.BoolVar(&opts.noMTime, "no-mtime", false, "")

	// Packages may come between options.
	for {
		err := flags.Parse(args)
		if err != nil {
			return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
		}

		if flags.NArg() == 0 {
			break
		}

		opts.packages = append(opts.packages, flags.Arg(0))
		args = flags.Args()[1:]
	}

	return &opts, nil
}

func run(ctx context.Context, opts *options, out *bufio.Writer, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	var skip func(vdb.Entry) bool

	if !opts.protected {
		skip, err = protection(root)
		if err != nil {
			return fail(stderr, err, cli.ExitUsage)
		}
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	packages, err := choose(installed, opts.packages)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	report := newReporter(out, stderr, len(packages))
	verify(ctx, database, packages, vdb.VerifyOptions{Skip: skip, NoChecksum: opts.noChecksum, NoMTime: opts.noMTime},
		report.add)

	return report.finish()
}

// protection tells the paths that Portage protects, which are left unchecked.
func protection(root *fsroot.Root) (func(vdb.Entry) bool, error) {
	cfg, err := config.Load(root)
	if err != nil {
		return nil, fmt.Errorf("read CONFIG_PROTECT: %w", err)
	}

	protect, mask := cfg.ConfigProtect(), cfg.ConfigProtectMask()

	return func(entry vdb.Entry) bool { return config.Protected(entry.Path, protect, mask) }, nil
}

// choose returns the installed packages that the atoms match, every one without atoms. A name without a category
// matches the packages of that name in any category, as qcheck takes it.
func choose(installed []vdb.Package, args []string) ([]vdb.Package, error) {
	if len(args) == 0 {
		return installed, nil
	}

	deps, err := parseAtoms(args)
	if err != nil {
		return nil, err
	}

	matched := make([]bool, len(deps))

	var chosen []vdb.Package

	for _, pkg := range installed {
		taken := false

		for index, dep := range deps {
			if dep.Matches(atom.Match{Slot: pkg.Slot, Repo: pkg.Repo, CPV: pkg.CPV}) {
				matched[index], taken = true, true
			}
		}

		if taken {
			chosen = append(chosen, pkg)
		}
	}

	for index := range deps {
		if !matched[index] {
			return nil, fmt.Errorf("%w %s", errNoMatch, args[index])
		}
	}

	return chosen, nil
}

func parseAtoms(args []string) ([]atom.Dep, error) {
	deps := make([]atom.Dep, 0, len(args))

	for _, arg := range args {
		if !strings.Contains(arg, "/") {
			name := strings.TrimLeft(arg, "<>=~")
			arg = arg[:len(arg)-len(name)] + "*/" + name
		}

		dep, err := atom.ParseDep(arg, atom.DepOptions{Wildcards: true, Blockers: false})
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}

		deps = append(deps, dep)
	}

	return deps, nil
}

type result struct {
	err      error
	pkg      vdb.Package
	verified vdb.Verified
}

// verify checks the packages in parallel, as reading their files waits on the disk more than on the processor,
// and hands each result to report in the order of the packages.
func verify(ctx context.Context, database *vdb.DB, packages []vdb.Package, opts vdb.VerifyOptions,
	report func(result),
) {
	results := make([]chan result, len(packages))
	for index := range results {
		results[index] = make(chan result, 1)
	}

	var (
		next    atomic.Int64
		workers sync.WaitGroup
	)

	for range min(runtime.GOMAXPROCS(0), len(packages)) {
		workers.Go(func() {
			for {
				index := int(next.Add(1) - 1)
				if index >= len(packages) {
					return
				}

				verified, err := database.Verify(ctx, packages[index], opts)
				results[index] <- result{err: err, pkg: packages[index], verified: verified}
			}
		})
	}

	for _, done := range results {
		report(<-done)
	}

	workers.Wait()
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Write(stderr, "glus qcheck: "+err.Error()+"\n", code)
}
