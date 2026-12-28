package updatecmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/tui"
)

const queueUsage = `usage: glus queue [--no-interactive] [--log-dir DIR]

Shows what the run in progress of glus update or glus maintain has left to build: the packages that emerge builds now
and those that it goes on with, as it listed them, with how long each is expected to take by the merges that the emerge
log keeps. On a terminal they show on a full-screen list where packages can be left out while the run goes on: Space or
x skips the package under the cursor, or builds it after all, and e, after a question, tells the run.

The run skips a package when its turn comes, and stops its build if it began already, but never a merge: what is
installed stays as it was. emerge does not build either the packages that need a new one that was skipped. Neither
fails the run, whose summary tells them. A package stays skipped in the later updates of the run.

Elsewhere, with --no-interactive, and for a build that cannot skip packages, it writes them.

Options:
  --no-interactive  write the packages, without the full-screen list
  --log-dir DIR     the run logs, instead of log_dir of glus.yml or /var/log/glus

Run it as the user that runs glus.

Exit status: 0 success, 2 usage errors, 3 the lock, the logs or the emerge log cannot be read, or the build ended
before it could be told.
`

// The states of a package that a run has left to build.
const (
	stateBuild   = "build"
	stateSkip    = "skip"
	stateInstall = "install"
)

var errBuildEnded = errors.New("the build ended meanwhile: nothing was skipped")

// Queue runs "glus queue" with args, the arguments after the command name, and returns the exit status.
func Queue(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sys := defaultSystem()
	if tui.IsTerminal(stdout) {
		sys.show = screen(ctx, tui.Opener())
	}

	return showQueue(args, os.Environ(), stdout, stderr, sys)
}

func showQueue(args, env []string, stdout, stderr io.Writer, sys *system) int {
	flags := cli.Flags(queueCommand)
	written := flags.Bool("no-interactive", false, "")

	where, rest, status := locateRuns(flags, queueUsage, args, env, stdout, stderr, sys)
	if where == nil {
		return status
	}

	if len(rest) > 0 {
		return cli.Usage(stdout, stderr, queueCommand, queueUsage, fmt.Errorf("%w %s", cli.ErrArgument, rest[0]))
	}

	holder, runs, err := runsNow(where)
	if err != nil {
		return cli.Fail(stderr, queueCommand, err, cli.ExitIncomplete)
	}

	if holder == 0 {
		return cli.Write(stdout, "No glus run is in progress.\n", cli.ExitOK)
	}

	building, found := runningBuild(runs)
	if !found {
		return cli.Write(stdout, withoutQueue(nil), cli.ExitOK)
	}

	progress, err := followBuild(sys, building)
	if err != nil {
		return cli.Fail(stderr, queueCommand, err, cli.ExitIncomplete)
	}

	if len(progress.Queue) == 0 {
		return cli.Write(stdout, withoutQueue(progress.Running), cli.ExitOK)
	}

	skipped, err := readSkips(building.log + skipSuffix)
	fixed := errors.Is(err, fs.ErrNotExist)

	if err != nil && !fixed {
		return cli.Fail(stderr, queueCommand, err, cli.ExitIncomplete)
	}

	list := skipList(progress.Queue, skipped)

	if sys.show != nil && !*written && !fixed {
		return chooseSkips(sys, list, progress.Queue, building, stdout, stderr)
	}

	text := describeQueue(list, progress.Queue)
	if fixed {
		text += "This build cannot skip packages: an older glus began it, or a command of the run other than emerge.\n"
	}

	return cli.Write(stdout, text, cli.ExitOK)
}

// withoutQueue tells that no package can be skipped: nothing is built, or emerge --quiet lists none beside running.
func withoutQueue(running []string) string {
	if len(running) == 0 {
		return "The run in progress builds nothing now.\n"
	}

	return "The build in progress lists no packages to skip, as with emerge --quiet:\n  " +
		strings.Join(running, "\n  ") + "\n"
}

// runningBuild is the command that runs on this host for the one of runs in progress, and whether there is one.
func runningBuild(runs []runRecord) (commandLog, bool) {
	run, found := runInProgress(runs)
	if !found {
		return commandLog{}, false
	}

	building, found := runningCommand(readCommandLogs(run.dir))

	return building, found && building.isLocal()
}

// skipList is the full-screen list of queue, what a build has left, without skipped.
func skipList(queue []historycmd.Merge, skipped []string) *tui.Picker {
	list := queueList(queueCommand, queue)
	list.Out, list.InNote, list.OutNote = stateSkip, "to be built after all", "to be skipped"
	list.Toggles, list.Acts = "skip/build", "tell the run"
	// Every package may be skipped.
	list.Empty = ""

	for index, merge := range queue {
		choice := &list.Choices[index]
		choice.Name, choice.Out = merge.Package, slices.Contains(skipped, merge.Package)

		// Only the build of an ebuild can be stopped before its files reach the system.
		if strings.HasPrefix(merge.Shown, "[binary") {
			choice.Locked, choice.Why, choice.Out = stateInstall, "a binary package is not built", false
		}
	}

	list.Confirm = func() string { return skipQuestion(list, queue, skipped) }

	return list
}

// skipQuestion asks for what the choices of list change in a build that left out skipped.
func skipQuestion(list *tui.Picker, queue []historycmd.Merge, skipped []string) string {
	var stop, skip, build []string

	for index, merge := range queue {
		before := slices.Contains(skipped, merge.Package)

		switch out := list.Choices[index].Out; {
		case out && !before && merge.Running != "":
			stop = append(stop, merge.Package)
		case out && !before:
			skip = append(skip, merge.Package)
		case !out && before:
			build = append(build, merge.Package)
		}
	}

	var changes []string

	if len(stop) > 0 {
		changes = append(changes, "stop building "+strings.Join(stop, ", "))
	}

	if len(skip) > 0 {
		changes = append(changes, "skip "+cli.Plural(len(skip), "package", "packages"))
	}

	if len(build) > 0 {
		changes = append(changes, "build "+cli.Plural(len(build), "skipped package", "skipped packages")+" after all")
	}

	if len(changes) == 0 {
		return "Nothing changes. Close the list?"
	}

	text := strings.Join(changes, ", ") + "?"

	return strings.ToUpper(text[:1]) + text[1:]
}

// chooseSkips shows list, that of queue, and tells the choices to the run, whose command building is.
func chooseSkips(sys *system, list *tui.Picker, queue []historycmd.Merge, building commandLog,
	stdout, stderr io.Writer,
) int {
	err := sys.show(list)
	if err != nil {
		return cli.Fail(stderr, queueCommand, err, cli.ExitIncomplete)
	}

	if !list.Acted {
		return cli.ExitOK
	}

	skipped, err := tellSkips(list, queue, building)
	if err != nil {
		return cli.Fail(stderr, queueCommand, err, cli.ExitIncomplete)
	}

	if len(skipped) == 0 {
		return cli.Write(stdout, "The run skips no package.\n", cli.ExitOK)
	}

	return cli.Write(stdout, "The run skips: "+strings.Join(skipped, ", ")+"\n", cli.ExitOK)
}

// tellSkips writes the choices of list, that of queue, for the run to read, and returns all the versions that it skips.
func tellSkips(list *tui.Picker, queue []historycmd.Merge, building commandLog) ([]string, error) {
	meta, err := os.ReadFile(building.log + metaSuffix)
	if err != nil {
		return nil, fmt.Errorf("read how the build goes: %w", err)
	}

	if strings.Contains(string(meta), "\nExit: ") {
		return nil, errBuildEnded
	}

	// Read again, as the list may have been open for long. What is not on it, of a build before, stays.
	skipped, err := readSkips(building.log + skipSuffix)
	if err != nil {
		return nil, err
	}

	for index, merge := range queue {
		skipped = slices.DeleteFunc(skipped, func(name string) bool { return name == merge.Package })

		if list.Choices[index].Out {
			skipped = append(skipped, merge.Package)
		}
	}

	return skipped, writeSkips(building.log+skipSuffix, skipped)
}

// describeQueue writes list, that of queue, as text.
func describeQueue(list *tui.Picker, queue []historycmd.Merge) string {
	lines := make([]string, 0, len(list.Choices)+1)

	for _, choice := range list.Choices {
		state := stateBuild

		switch {
		case choice.Locked != "":
			state = choice.Locked
		case choice.Out:
			state = stateSkip
		}

		lines = append(lines, fmt.Sprintf("%-*s  %s", len(stateInstall), state, choice.Row))
	}

	return strings.Join(append(lines, "Left to merge: "+leftToMerge(list, queue)), "\n") + "\n"
}
