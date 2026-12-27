package updatecmd

import (
	"context"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/compilerplan"
)

// rebuildCompiler builds again from source the packages that the compiler evidence selects.
func (j *job) rebuildCompiler() int {
	if j.binaryOnly() {
		j.run.error("Binary-only policy prevents rebuilding compiler packages from source")

		return refused
	}

	targets, err := j.compilerTargets()
	if err != nil {
		j.run.error(err.Error())

		return refused
	}

	if len(targets) == 0 {
		return j.skip("No packages selected by compiler evidence; inspect the indeterminate packages")
	}

	return j.buildFromSource(targets)
}

// buildFromSource builds the packages again from source, whatever the binary policy.
func (j *job) buildFromSource(targets []string) int {
	// An inherited -u/-K or action such as --depclean must not change a forced source rebuild.
	previousOptions, previousBinary := j.emergeOpts, j.binaryArgs

	j.emergeOpts, j.binaryArgs = nil, nil
	defer func() { j.emergeOpts, j.binaryArgs = previousOptions, previousBinary }()

	return j.compile(append([]string{
		"--ignore-default-opts", "--usepkg=n", "--getbinpkg=n",
		"--with-bdeps=y", "--",
	}, targets...)...)
}

// compilerTargets writes the compiler plan of the system, with its warnings, and returns the packages it selects. The
// exclusions of the run become those of the plan, which emerge takes.
func (j *job) compilerTargets() ([]string, error) {
	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil, err
	}

	plan, err := compilerplan.Build(context.Background(), root, compilerplan.Options{
		Compilers: j.set.compiler, Packages: fields(j.set.compilerPackages),
		Exclude: fields(j.set.exclude), IncludeUnknown: j.set.includeUnknown == yes,
		Deep: false, WithBdeps: true,
	})
	if err != nil {
		return nil, err
	}

	err = plan.Write(j.run.out, false)
	if err != nil {
		return nil, err
	}

	for _, warning := range plan.Warnings {
		j.run.warn(warning)
	}

	j.excludeArgs = excludeOptions(plan.Excludes)

	return plan.Targets()
}
