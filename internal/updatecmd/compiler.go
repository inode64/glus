package updatecmd

import (
	"context"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/compilerplan"
)

func (j *job) rebuildCompiler() int {
	if j.binaryOnly() {
		j.run.error("Binary-only policy prevents rebuilding compiler packages from source")

		return refused
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	plan, err := compilerplan.Build(context.Background(), root, compilerplan.Options{
		Compilers: j.set.compiler, Packages: fields(j.set.compilerPackages),
		Exclude: fields(j.set.exclude), IncludeUnknown: j.set.includeUnknown == yes,
	})
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	err = plan.Write(j.run.out, false)
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	for _, warning := range plan.Warnings {
		j.run.warn(warning)
	}

	targets, err := plan.Targets()
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	if len(targets) == 0 {
		return j.skip("No packages selected by compiler evidence; inspect the indeterminate packages")
	}
	// An inherited -u/-K or action such as --depclean must not change a forced source rebuild.
	previousOptions, previousBinary := j.emergeOpts, j.binaryArgs

	j.emergeOpts, j.binaryArgs = nil, nil
	defer func() { j.emergeOpts, j.binaryArgs = previousOptions, previousBinary }()

	return j.compile(append([]string{
		"--ignore-default-opts", "--usepkg=n", "--getbinpkg=n",
		"--with-bdeps=y", "--",
	}, targets...)...)
}
