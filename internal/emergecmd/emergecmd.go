// Package emergecmd implements "glus emerge".
package emergecmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/portage/update"
)

const command = "glus emerge"

const usage = `usage: glus emerge [options] [ATOM|@SET...]

Tells which packages emerge --update would install, as emerge --pretend --update shows them, from the
repositories and the configuration, without running emerge. Each installed slot of a package is checked on its
own, and so is a newer slot that is not installed. Without arguments every installed package is checked.
Installed consumers needing a rebuild against a selected compiler or library are also listed, even without -D.
Nothing is installed.

Arguments:
  ATOM                   a package, such as dev-lang/python, dev-lang/python:3.13, >=dev-lang/php-8.4 or
                         python when one installed package has that name
  @SET                   @world, @selected, @system, @profile, @selected-packages, @selected-sets or a set of
                         /etc/portage/sets

Options:
  --root DIR             check the system mounted at DIR instead of /
  -D, --deep             also check the installed packages that the dependencies of the targets reach
  --with-bdeps y|n       include installed build dependencies (default y)
  --dynamic-deps y|n     follow the dependencies that the ebuild of an installed package names today, and not those
                         recorded when it was installed (default that of EMERGE_DEFAULT_OPTS, or else y)
  --ignore-built-slot-operator-deps y|n
                         ignore recorded := bindings instead of reporting rebuilds (default n)
  --rebuild-compiler LIST inventory the packages that gcc or clang built and those that use llvm, go or rust, such
                         as gcc,clang; select exact installed versions, which
                         "glus update --rebuild-compiler LIST" rebuilds
  --include-unknown      also select indeterminate packages (may include scripts and data)
  -X, --exclude LIST     omit installed atoms or sets from the compiler inventory before inspecting them
  -t, --time             tell how long building each package takes, and all of them, by the emerge log
  -v, --verbose          also list the slots that are current, and the newer versions that are masked and why
  --json                 write JSON Lines (header, one record per slot, summary), or one JSON document with
                         --rebuild-compiler
  --check                print nothing and answer with the exit status: 0 when there is something to install,
                         as in "glus emerge --check @world && emerge --update @world"

Statuses: U update, R rebuild after a sub-slot change or from another repository, UD downgrade of a version that
is masked, whose ebuild is gone or that ATOM leaves out, NS new slot, N not installed in any version, = current
(with -v), ! no visible version.

Exit status: 0 nothing to install, 1 updates found, 2 usage or configuration errors, 3 incomplete check.
With --check: 0 updates found, 1 nothing to install, 2 and 3 as above.
`

// With --check the exit status is the answer, so that shell conditions read it: success means there is something
// to install.
const (
	checkPending = cli.ExitOK
	checkNothing = 1
)

var errUsage = errors.New("invalid usage")

type options struct {
	compiler                    string
	exclude                     string
	root                        string
	withBdeps                   string
	dynamicDeps                 string
	ignoreBuiltSlotOperatorDeps string
	targets                     []string
	includeUnknown              bool
	deep                        bool
	times                       bool
	verbose                     bool
	json                        bool
	check                       bool
}

// Run runs "glus emerge" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return cli.Buffered(stdout, func(out *bufio.Writer) int { return check(ctx, opts, out, stderr) })
}

func check(ctx context.Context, opts *options, out *bufio.Writer, stderr io.Writer) int {
	root, err := fstab.OpenPortage(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	if opts.compiler != "" {
		return checkCompilers(ctx, root, opts, out, stderr)
	}

	checker, err := update.New(ctx, root)
	if err != nil {
		return fail(stderr, err, failure(err))
	}

	results, err := checker.CheckWithOptions(ctx, opts.targets, update.Options{
		Deep: opts.deep, WithBdeps: opts.withBdeps == "y", DynamicDeps: opts.dynamicDeps,
		IgnoreBuiltSlotOperatorDeps: opts.ignoreBuiltSlotOperatorDeps == "y", IncludeReverseRebuilds: true,
	})
	if err != nil {
		return fail(stderr, err, failure(err))
	}

	if opts.check {
		return answer(checker, results, stderr)
	}

	printer := output{out: out, opts: opts}

	err = printer.write(checker, results)
	if err != nil || !warn(stderr, slices.Concat(checker.Config().Warnings, checker.Warnings)) {
		return cli.ExitIncomplete
	}

	return status(checker, results, stderr)
}

// answer is the exit status of --check. It writes only what may make the answer wrong: the configuration's
// warnings and the problems, not the missing world labels, which it does not print.
func answer(checker *update.Checker, results []update.Result, stderr io.Writer) int {
	if !warn(stderr, checker.Config().Warnings) {
		return cli.ExitIncomplete
	}

	switch code := status(checker, results, stderr); code {
	case cli.ExitFound:
		return checkPending
	case cli.ExitOK:
		return checkNothing
	default:
		return code
	}
}

// warn writes warnings and reports whether it could.
func warn(stderr io.Writer, warnings []string) bool {
	for _, warning := range warnings {
		if cli.Write(stderr, command+": warning: "+warning+"\n", cli.ExitOK) != cli.ExitOK {
			return false
		}
	}

	return true
}

// status is the exit status: incomplete when some ebuilds could not be judged, else whether there is anything
// to install.
func status(checker *update.Checker, results []update.Result, stderr io.Writer) int {
	for _, problem := range checker.Problems {
		if cli.Write(stderr, command+": "+problem+"\n", cli.ExitOK) != cli.ExitOK {
			return cli.ExitIncomplete
		}
	}

	if len(checker.Problems) > 0 {
		return cli.ExitIncomplete
	}

	for _, result := range results {
		if result.Status.Pending() {
			return cli.ExitFound
		}
	}

	return cli.ExitOK
}

func parse(args []string) (*options, error) {
	opts := options{
		compiler: "", exclude: "", includeUnknown: false,
		root: "/", targets: nil, deep: false, times: false, verbose: false, json: false, check: false,
		withBdeps: "y", dynamicDeps: "", ignoreBuiltSlotOperatorDeps: "n",
	}

	flags := cli.Flags(command)

	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.json, "json", false, "")
	flags.BoolVar(&opts.check, "check", false, "")
	flags.Func("rebuild-compiler", "", opts.setCompiler)
	flags.StringVar(&opts.exclude, "exclude", "", "")
	flags.StringVar(&opts.exclude, "X", "", "")
	flags.BoolVar(&opts.includeUnknown, "include-unknown", false, "")
	flags.StringVar(&opts.withBdeps, "with-bdeps", "y", "")
	flags.StringVar(&opts.dynamicDeps, "dynamic-deps", "", "")
	flags.StringVar(&opts.ignoreBuiltSlotOperatorDeps, "ignore-built-slot-operator-deps", "n", "")

	cli.BoolFlag(flags, &opts.deep, "D", "deep")
	cli.BoolFlag(flags, &opts.times, "t", "time")
	cli.BoolFlag(flags, &opts.verbose, "v", "verbose")

	// Targets may come between options; everything after "--" is a target.
	targets, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	opts.targets = targets

	err = compilerOptions(&opts)
	if err != nil {
		return nil, err
	}

	for _, option := range []struct {
		name, value string
	}{
		{name: "with-bdeps", value: opts.withBdeps},
		{name: "dynamic-deps", value: cmp.Or(opts.dynamicDeps, "y")},
		{name: "ignore-built-slot-operator-deps", value: opts.ignoreBuiltSlotOperatorDeps},
	} {
		if option.value != "y" && option.value != "n" {
			return nil, fmt.Errorf("%w: --%s expects y or n", errUsage, option.name)
		}
	}

	err = opts.formats()
	if err != nil {
		return nil, err
	}

	return &opts, nil
}

// formats refuses the options of the output that do not go together.
func (o *options) formats() error {
	switch {
	case o.json && o.verbose:
		return fmt.Errorf("%w: --json already lists every slot and mask; leave out --verbose", errUsage)
	case o.check && (o.json || o.verbose || o.times):
		return fmt.Errorf("%w: --check prints nothing; leave out --json, --verbose and --time", errUsage)
	case o.json && o.times:
		return historycmd.ErrTimesJSON
	default:
		return nil
	}
}

// failure is the exit status of an error: an interrupted check is incomplete, any other error is the
// configuration's or the arguments'.
func failure(err error) int {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return cli.ExitIncomplete
	}

	return cli.ExitUsage
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Fail(stderr, command, err, code)
}
