package updatecmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/update"
)

// updateWorld updates world, and a plan tells how long that is expected to take.
func (j *job) updateWorld() int {
	status := j.compile("-uDN", "world", "--complete-graph=y", j.set.bdepsOption())
	j.estimateWorld()

	return status
}

// estimateWorld tells in a plan how long updating world is expected to take: the merges of the installed packages
// that have another version to install or a rebuild pending now, by the merges like them that the emerge log
// keeps. The run may sync first, and emerge adds the new dependencies, which only it tells.
func (j *job) estimateWorld() {
	// A run that only downloads merges nothing.
	if !j.run.dryRun || j.set.fetch != no {
		return
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		j.run.info("Duration not estimated: " + err.Error())

		return
	}

	// Below the mount point of a shared tree is no tree, or an old one. With Sermo, the run also takes a tree that
	// others hold mounted, which is in place.
	trees := config.Dirs(root)

	missing := slices.DeleteFunc(slices.Clone(j.mounted), func(target string) bool {
		holds := slices.ContainsFunc(trees, func(tree string) bool { return fsroot.Within(tree, target) })

		if !holds {
			return true
		}

		active, known := j.mountState(here(), target)

		return active && known
	})
	if len(missing) > 0 {
		j.run.info("Duration not estimated: the run mounts " + strings.Join(missing, " ") + " first")

		return
	}

	forecast, err := j.worldForecast(root)

	switch {
	case err != nil:
		j.run.info("Duration not estimated: " + err.Error())
	case forecast.Packages == 0:
		j.run.info("Estimated duration: nothing to merge, by the tree as it is now")
	default:
		j.run.info("Estimated duration: " + forecast.String() + ", by the tree as it is now")
	}
}

func (j *job) worldForecast(root *fsroot.Root) (historycmd.Forecast, error) {
	var none historycmd.Forecast

	// Reading the packages takes moments: the run stops between its commands, not within them.
	ctx := context.Background()

	checker, err := update.New(ctx, root)
	if err != nil {
		return none, err
	}

	results, err := checker.CheckWithOptions(ctx, []string{"@world"}, update.Options{
		Deep: true, WithBdeps: j.set.bdeps() == "y", IgnoreBuiltSlotOperatorDeps: false,
		IncludeReverseRebuilds: true, DynamicDeps: "",
	})
	if err != nil {
		return none, err
	}

	excluded := wildcardAtoms(j.set.exclude)

	var versions []atom.CPV

	for _, result := range results {
		if result.Best == nil || !result.Status.Pending() {
			continue
		}

		match := result.Best.Match()
		if !slices.ContainsFunc(excluded, func(dep atom.Dep) bool { return dep.Matches(match) }) {
			versions = append(versions, result.Best.CPV)
		}
	}

	return historycmd.Estimate(root, versions)
}

// followBuild tells what emerge does for running, the command of a run that has not ended.
func followBuild(sys *system, running commandLog) (historycmd.Progress, error) {
	var none historycmd.Progress

	root, err := fsroot.New(sys.root)
	if err != nil {
		return none, err
	}

	var (
		told    buildProgress
		command commandRecord
	)

	command.log = running.log

	err = eachLine(command, func(line string) { told.read(line) })
	if err != nil {
		return none, err
	}

	listed, err := os.Open(running.log)
	if err != nil {
		return none, fmt.Errorf("open the output of the command: %w", err)
	}

	progress, err := historycmd.Follow(root, running.ended, listed, told.building)

	return progress, errors.Join(err, listed.Close())
}

// mergeLines tell what emerge merges for running, the command of a run that has not ended, and how long the merges
// that its log lists and have not begun are expected to take.
func mergeLines(sys *system, running commandLog) []string {
	progress, err := followBuild(sys, running)
	lines := make([]string, 0, len(progress.Running)+1)

	for _, line := range progress.Running {
		lines = append(lines, "  "+line)
	}

	switch {
	case err != nil:
		lines = append(lines, "  Still to merge: unknown: "+err.Error())
	case progress.Left.Packages > 0:
		lines = append(lines, "  Still to merge: "+progress.Left.String())
	}

	return lines
}
