// Package worldcmd implements "glus world" without calling emaint.
package worldcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/depclean"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/world"
)

const command = "glus world"

const usage = `usage: glus world [--check | --fix] [--redundant [--keep REGEX]...] [--root DIR] [--json]
                  [--no-interactive]

Check selected packages and sets in world and world_sets. The default is --check.
--fix removes invalid atoms and selections without an installed match, under Portage's locks.
Installed selections with missing or masked ebuilds, or whose ebuilds have no current metadata cache entry, are
reported and retained. Unknown sets and unreadable metadata prevent repairs. Comments and the order of retained
lines are preserved.

--redundant also tells the entries of world whose packages other selections need at run time: @system, @profile,
the sets of world_sets and the rest of world. With --fix it removes them once emerge --pretend --depclean, run
with world mounted without them in a mount namespace of its own, would remove nothing more than with them; a copy
of world is kept first. An entry stays when its package starts a service at boot, or when a regular expression of --keep
or of world_keep in glus.yml matches it.

Without --fix, when standard output is a terminal, --redundant shows the findings on a full-screen list: Space keeps
an entry for this run, Enter tells who needs it, and r removes the others at once, as --fix --redundant does, on the
running system alone. Elsewhere, and with --no-interactive or --json, it writes them.

Options:
  --check           report findings without writing anything
  --fix             remove entries that can be repaired
  --redundant       tell, and with --fix remove, the entries that other selections need
  --keep REGEX      keep the entries that the regular expression matches; it can be repeated
  --root DIR        examine the system mounted at DIR instead of /
  --json            write findings and incomplete checks as JSON
  --no-interactive  write the findings of --redundant, without the full-screen list

Exit status: 0 clean or repaired, 1 entries still need review, 2 usage errors, 3 incomplete or repair failed.
`

var (
	errModes = errors.New("--check and --fix cannot be combined")
	// errDepclean refuses a world file that would let emerge --depclean remove more.
	errDepclean = errors.New("emerge --depclean would also remove")
	errKeep     = errors.New("--keep goes with --redundant")
	// errRoot refuses to remove redundant entries of another system: emerge checks the running one.
	errRoot = errors.New("--fix --redundant checks the running system with emerge: --root must be /")
)

// options are what the command line asks of glus world, besides the options of the review.
type options struct {
	// console opens the terminal of the full-screen list; without it, the findings are written.
	console func() (tui.Console, error)
	// verify checks world without the redundant entries against emerge --depclean.
	verify func(ctx context.Context, after string) error
	dir    string
	keep   []*regexp.Regexp
	// running tells that dir is the running system, the only one whose entries emerge can check.
	running bool
}

// Run runs glus world with args after its command name.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var (
		fix, check, redundant, asJSON, noInteractive bool
		dir                                          string
		keep                                         []*regexp.Regexp
	)

	flags := cli.Flags(command)
	flags.BoolVar(&fix, "fix", false, "")
	flags.BoolVar(&check, "check", false, "")
	flags.BoolVar(&redundant, "redundant", false, "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.BoolVar(&noInteractive, "no-interactive", false, "")
	flags.StringVar(&dir, "root", "/", "")
	flags.Func("keep", "", func(value string) error {
		pattern, err := regexp.Compile(value)
		if err != nil {
			return fmt.Errorf("regular expression: %w", err)
		}

		keep = append(keep, pattern)

		return nil
	})

	err := cli.ParseNoArgs(flags, args)
	if err == nil {
		err = combine(fix, check, redundant, len(keep) > 0, dir)
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts := options{console: nil, verify: verifyDepclean, dir: dir, keep: keep, running: filepath.Clean(dir) == "/"}

	// The list is the default on a terminal alone, so that a pipe, a script or cron still get the findings written.
	if redundant && !fix && !asJSON && !noInteractive && tui.IsTerminal(stdout) {
		opts.console = func() (tui.Console, error) {
			term, openErr := tui.Open()
			if openErr != nil {
				return nil, openErr
			}

			return term, nil
		}
	}

	return execute(ctx, opts, fix, redundant, asJSON, stdout, stderr)
}

// combine refuses the options that do not go together.
func combine(fix, check, redundant, keep bool, dir string) error {
	switch {
	case fix && check:
		return errModes
	case keep && !redundant:
		return errKeep
	case fix && redundant && dir != "/":
		return errRoot
	default:
		return nil
	}
}

// execute reviews world as opts and the modes ask, and shows the findings on the full-screen list when opts has a
// console and the review is complete.
func execute(ctx context.Context, opts options, fix, redundant, asJSON bool, stdout, stderr io.Writer) int {
	report, err := review(ctx, opts.dir, world.Options{
		Keep: nil, Leave: nil, Verify: opts.verify, Backup: "", Fix: fix, Redundant: redundant,
	}, opts.keep)
	if err != nil {
		report.Problems = append(report.Problems, err.Error())
	}

	if opts.console != nil && len(report.Findings) > 0 && len(report.Problems) == 0 && ctx.Err() == nil {
		return browse(ctx, opts, report, stdout, stderr)
	}

	return output(stdout, stderr, report, asJSON)
}

func review(ctx context.Context, dir string, opts world.Options, keep []*regexp.Regexp) (world.Report, error) {
	root, err := fstab.OpenPortage(dir)
	if err != nil {
		return world.Report{}, err
	}

	if opts.Redundant {
		patterns, keepErr := updatecmd.WorldKeep(root.Host(distro.Detect(root).ConfigDir()))
		if keepErr != nil {
			return world.Report{}, keepErr
		}

		for _, pattern := range patterns {
			compiled, compileErr := regexp.Compile(pattern)
			if compileErr != nil {
				return world.Report{}, fmt.Errorf("world_keep: %w", compileErr)
			}

			keep = append(keep, compiled)
		}

		opts.Keep = keeper(keep)
		opts.Backup = config.WorldFile + ".before-redundant-" + time.Now().Format("20060102-150405")
	}

	return world.ReviewWith(ctx, root, opts)
}

// keeper tells why an entry stays: a pattern matches it.
func keeper(patterns []*regexp.Regexp) func(entry string) string {
	return func(entry string) string {
		for _, pattern := range patterns {
			if pattern.MatchString(entry) {
				return "--keep or world_keep " + pattern.String()
			}
		}

		return ""
	}
}

func output(stdout, stderr io.Writer, report world.Report, asJSON bool) int {
	text := make([]string, 0, len(report.Findings))
	pending := false

	for _, finding := range report.Findings {
		action := ""

		switch {
		case finding.Removed:
			action = "removed: "
		case !finding.Kept:
			pending = true
		}

		text = append(
			text,
			finding.File+":"+strconv.Itoa(finding.Line)+": "+action+finding.Entry+": "+finding.Reason+"\n",
		)
	}

	if report.Backup != "" {
		text = append(text, "Copy of world before the removal: "+report.Backup+"\n")
	}

	status := cli.CheckStatus(len(report.Problems) > 0, pending)
	if asJSON {
		return cli.WriteJSON(stdout, stderr, command, report, status)
	}

	notes := slices.Concat(cli.Notes(command, report.Problems), cli.Notes(command, report.Warnings))

	return cli.Report(stdout, stderr, strings.Join(text, ""), strings.Join(notes, ""), status)
}

// mountedWorld runs emerge --pretend --depclean with the file that GLUS_WORLD names mounted over world.
const mountedWorld = `mount --bind "$GLUS_WORLD" ` + config.WorldFile + ` && exec emerge --pretend --depclean`

// verifyDepclean fails when emerge --depclean would remove more with world as after than with world as it is. It
// mounts after over world in a mount namespace of its own: the other processes, emerge among them, keep reading the
// world file as it is.
func verifyDepclean(ctx context.Context, after string) (err error) {
	before, err := depcleanSelection(exec.CommandContext(ctx, "emerge", "--pretend", "--depclean"))
	if err != nil {
		return err
	}

	file, err := os.CreateTemp("", "glus-world-")
	if err != nil {
		return fmt.Errorf("write world for emerge: %w", err)
	}

	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()

	_, err = file.WriteString(after)

	err = errors.Join(err, file.Close())
	if err != nil {
		return fmt.Errorf("write world for emerge: %w", err)
	}

	cmd := exec.CommandContext(ctx, "unshare", "--mount", "--propagation", "private", "--", "sh", "-c", mountedWorld)

	cmd.Env = append(os.Environ(), "GLUS_WORLD="+file.Name())

	with, err := depcleanSelection(cmd)
	if err != nil {
		return err
	}

	extra := slices.DeleteFunc(with, func(cpv string) bool { return slices.Contains(before, cpv) })
	if len(extra) > 0 {
		return fmt.Errorf("%w %s", errDepclean, strings.Join(extra, " "))
	}

	return nil
}

// depcleanSelection is what emerge --pretend --depclean selects, as cmd runs it.
func depcleanSelection(cmd *exec.Cmd) ([]string, error) {
	cmd.Env = append(cmd.Environ(), "NOCOLOR=true")

	output, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")

		return nil, fmt.Errorf("emerge --pretend --depclean: %w: %s", err, lines[len(lines)-1])
	}

	return depclean.Selection(string(output)), nil
}
