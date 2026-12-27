package emergecmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/compilerplan"
)

func compilerOptions(opts *options) error {
	if opts.compiler == "" {
		if opts.includeUnknown || opts.exclude != "" {
			return fmt.Errorf("%w: --include-unknown and --exclude require --rebuild-compiler", errUsage)
		}

		return nil
	}

	_, err := compilerplan.Parse(opts.compiler)
	if err != nil {
		return err
	}

	if opts.ignoreBuiltSlotOperatorDeps != "n" {
		return fmt.Errorf("%w: --rebuild-compiler keeps the installed versions; omit --ignore-built-slot-operator-deps",
			errUsage)
	}

	if opts.withBdeps != "y" && !opts.deep {
		return fmt.Errorf("%w: --rebuild-compiler follows dependencies only with --deep; omit --with-bdeps", errUsage)
	}

	return nil
}

func checkCompilers(ctx context.Context, root *fsroot.Root, opts *options, out *bufio.Writer, stderr io.Writer) int {
	plan, err := compilerplan.Build(ctx, root, compilerplan.Options{
		Compilers:      opts.compiler,
		Packages:       opts.targets,
		IncludeUnknown: opts.includeUnknown,
		Exclude:        strings.Fields(opts.exclude),
		Deep:           opts.deep,
		WithBdeps:      opts.withBdeps == "y",
	})
	if err != nil {
		return fail(stderr, err, failure(err))
	}

	if !opts.check {
		err = plan.Write(out, opts.json)
		if err != nil {
			return fail(stderr, err, cli.ExitIncomplete)
		}
	}

	if !warn(stderr, plan.Warnings) {
		return cli.ExitIncomplete
	}

	targets, err := plan.Targets()
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if opts.check {
		if len(targets) > 0 {
			return checkPending
		}

		return checkNothing
	}

	if len(targets) > 0 {
		return cli.ExitFound
	}

	return cli.ExitOK
}

func (o *options) setCompiler(value string) error {
	_, err := compilerplan.Parse(value)
	o.compiler = value

	return err
}
