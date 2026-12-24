package updatecmd

import (
	"cmp"
	"context"
	"io"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/update"
)

const doctorUsage = `usage: glus doctor [--json] [--log-dir DIR]

Tells what the system needs, without changing anything: a deprecated profile, a repository or an update that is
too old, unread news, pending configuration updates, preserved libraries, interrupted merges, ebuilds the
build user cannot read, installed packages missing from the repositories, masked, built with a banned EAPI or
without a binary package for clients, older slots of gcc, Python and LLVM that nothing needs, services that run replaced
files, a newer kernel to boot, a /boot that is not mounted or has no room for another kernel, and too little
free space for the builds. On Debian and Ubuntu, it reports a release past its support, outdated package lists,
pending upgrades and security upgrades, packages that dpkg left unfinished, held or removed with their
configuration files, whether unattended-upgrades runs, and the reboot that packages ask for.

Options:
  --json          write one JSON object: the host, how many checks need attention, and each check
  --log-dir DIR   the run logs, instead of log_dir of glus.yml or /var/log/glus

Run it as root, who reads every process and every file of the package manager.

Exit status: 0 nothing needs attention, 1 something does, 2 usage errors, 3 nothing needs attention but a check
could not be done.
`

// The states of a check of glus doctor.
const (
	stateOK        = "ok"
	stateAttention = "attention"
	stateSkipped   = "skipped"
	stateUnknown   = "unknown"
	// asRoot is the hint of a check that could not read what only root can.
	asRoot = "run it as root"
	// shownItems are the items of a check that the text names: --json gives them all.
	shownItems = 20
	// staleAge is how old a repository or the last update may get.
	staleAge = 7 * day
)

// finding is what a check of glus doctor found.
type finding struct {
	Name string `json:"name"`
	// State is ok, attention, skipped when it does not apply, or unknown when it could not be done.
	State   string `json:"state"`
	Summary string `json:"summary"`
	// Hint is what to do about it.
	Hint  string   `json:"hint,omitempty"`
	Items []string `json:"items,omitempty"`
}

// doctorReport is the report of glus doctor and of glus audit.
type doctorReport struct {
	Host      string    `json:"host"`
	Checks    []finding `json:"checks"`
	Attention int       `json:"attention"`
}

// doctor is the system that glus doctor checks.
type doctor struct {
	root    *fsroot.Root
	sys     *system
	set     *settings
	checker *update.Checker
	// checkErr tells why there is no checker.
	checkErr error
	// compared are the installed packages against the repositories, and compareErr why they could not be compared,
	// once compare did it.
	compared   []update.Result
	compareErr error
	// portage are the effective build settings, or nil when configuration cannot be read.
	portage map[string]string
	// main is the main repository, or nil, and mainProblem why there is none.
	main        *repo.Repo
	mainProblem string
	logDir      string
	// away is the shared tree that holds the main repository, which glus update mounts and is not mounted: below it
	// is no tree, or an old one.
	away string
	// packagesErr tells why packages could not be read.
	packagesErr error
	env         []string
	// unmounted are the shared trees that glus update mounts and are not mounted.
	unmounted []string
	// packages are those that dpkg knows of on Debian and Ubuntu.
	packages []dpkg.Package
	locked   bool
	// didCompare tells that compare ran.
	didCompare bool
	// debian is set on Debian and Ubuntu, whose checks are those of apt and dpkg.
	debian bool
}

// Doctor runs "glus doctor" with args, the arguments after the command name, and returns the exit status.
func Doctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runDoctor(ctx, args, os.Environ(), stdout, stderr, defaultSystem())
}

func runDoctor(ctx context.Context, args, env []string, stdout, stderr io.Writer, sys *system) int {
	flags := cli.Flags(doctorCommand)
	asJSON := flags.Bool("json", false, "")
	logDir := flags.String("log-dir", "", "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, doctorCommand, doctorUsage, err)
	}

	examined, problem := newDoctor(ctx, env, stderr, sys, *logDir)
	if examined == nil {
		return cli.Write(stderr, doctorCommand+": "+problem+"\n", cli.ExitUsage)
	}

	return writeReport(doctorName, examined.checks(ctx), *asJSON, stdout, stderr)
}

// writeReport writes the findings of glus command as text or JSON, and returns the exit status: 1 when a check
// needs attention, else 3 when one could not be done.
func writeReport(command string, checks []finding, asJSON bool, stdout, stderr io.Writer) int {
	report := doctorReport{Host: hostName(), Checks: checks, Attention: 0}

	status := cli.ExitOK

	for _, check := range report.Checks {
		switch check.State {
		case stateAttention:
			report.Attention++
			status = cli.ExitFound
		case stateUnknown:
			if status == cli.ExitOK {
				status = cli.ExitIncomplete
			}
		}
	}

	if asJSON {
		return cli.WriteJSON(stdout, stderr, "glus "+command, report, status)
	}

	return cli.Write(stdout, wordReport(command, report), status)
}

// newDoctor reads glus.yml, the lock, the variables of Portage and the installed packages. Without glus.yml, it
// tells why.
func newDoctor(ctx context.Context, env []string, stderr io.Writer, sys *system, logDir string) (*doctor, string) {
	vars := variables(env)

	conf, _, err := loadConf(sys.confDir(vars), vars, func(text string) {
		say(stderr, doctorCommand+": "+text+"\n")
	})
	if err != nil {
		return nil, err.Error()
	}

	maps.Copy(vars, conf)
	env = configuredEnvironment(env, conf)

	set := newSettings(vars)
	if problems := set.numbers(); len(problems) > 0 {
		return nil, problems[0]
	}

	root, err := fsroot.New(sys.root)
	if err != nil {
		return nil, err.Error()
	}

	examined := &doctor{
		root: root, sys: sys, set: set, checker: nil, checkErr: nil, logDir: cmp.Or(logDir, set.logDir),
		portage: nil, env: env, locked: false, away: "", unmounted: nil, main: nil, mainProblem: "",
		packages: nil, packagesErr: nil, debian: sys.release.Family == distro.Debian, compared: nil,
		compareErr: nil, didCompare: false,
	}

	holder, err := lockHolder(procLocks, lockPath(sys, vars))
	examined.locked = err == nil && holder != 0

	if examined.debian {
		examined.installedDpkg(ctx)

		return examined, ""
	}

	examined.portage = portageVars(sys.root, env)
	examined.main, examined.mainProblem = mainRepository(root)

	if set.mount == auto {
		examined.unmounted = unmountedTrees(ctx, env)
		examined.away = examined.awayTree()
	}

	examined.checker, examined.checkErr = update.New(ctx, root)

	return examined, ""
}

// unmountedTrees are the shared trees of fstab, which glus update mounts while it runs, that are not mounted.
func unmountedTrees(ctx context.Context, env []string) []string {
	list, _ := runOutput(ctx, env, findmntProgram, fstabTargets()...)

	var unmounted []string

	for _, target := range sharedTrees(list) {
		if _, mounted := runOutput(ctx, env, mountpointProgram, "-q", "--", target); !mounted {
			unmounted = append(unmounted, target)
		}
	}

	return unmounted
}

// mainRepository is the main repository of the system at root, or why there is none.
func mainRepository(root *fsroot.Root) (*repo.Repo, string) {
	repos, err := repositories(root)
	if err != nil {
		return nil, err.Error()
	}

	main := repos.Get(repos.Main)
	if main == nil {
		return nil, "no main repository"
	}

	return main, ""
}

// awayTree is the tree of unmounted that holds the main repository, or empty.
func (d *doctor) awayTree() string {
	if d.main == nil {
		return ""
	}

	return heldBy(d.unmounted, d.main.Location)
}

// notMounted is the finding of a check that reads tree, which is not mounted.
func notMounted(name, tree string) finding {
	return found(name, stateSkipped, tree+" is not mounted; glus update mounts it", "", nil)
}

// runOutput runs program, found in the PATH of env, with args, and returns what it writes and whether it
// succeeded.
func runOutput(ctx context.Context, env []string, program string, args ...string) (string, bool) {
	found, err := lookPath(program, searchPath(env))
	if err != nil {
		return "", false
	}

	command := exec.CommandContext(ctx, found, args...) //nolint:gosec // The tools of the system.
	command.Env = env

	output, err := command.Output()

	return string(output), err == nil
}

// checks are the checks of the system, in the order that the report gives them.
func (d *doctor) checks(ctx context.Context) []finding {
	if d.debian {
		return d.debianChecks(ctx)
	}

	return []finding{
		d.profile(), d.tree(ctx), d.lastUpdate(), d.news(), d.etcUpdates(ctx), d.preservedLibs(), d.merges(ctx),
		d.ebuildPermissions(ctx), d.noEbuild(ctx), d.masked(ctx), d.eapi(ctx), d.oldSlots(ctx), d.binaryPackages(),
		d.restart(), d.kernel(), d.modules(ctx), d.boot(), d.freeSpace(),
	}
}

// wordReport writes the report of glus command as text: a line for each check, with its items below.
func wordReport(command string, report doctorReport) string {
	headline := cli.Plural(report.Attention, "check needs", "checks need") + " attention"
	if report.Attention == 0 {
		headline = "nothing needs attention"
	}

	lines := []string{"GLUS " + command + " on " + report.Host + ": " + headline}

	for _, check := range report.Checks {
		line := "  " + check.State + strings.Repeat(" ", len(stateAttention)-len(check.State)) + "  " + check.Name +
			": " + check.Summary
		if check.Hint != "" {
			line += "; " + check.Hint
		}

		lines = append(lines, line)

		for _, item := range check.Items[:min(len(check.Items), shownItems)] {
			lines = append(lines, "               "+item)
		}

		if left := len(check.Items) - shownItems; left > 0 {
			lines = append(lines, "               … "+strconv.Itoa(left)+" more (glus "+command+" --json)")
		}
	}

	return strings.Join(lines, "\n") + "\n"
}

// ago words how long ago the time was, in days, or hours within a day.
func ago(since time.Duration) string {
	switch {
	case since < time.Hour:
		return "less than an hour ago"
	case since < day:
		return cli.Plural(int(since/time.Hour), "hour", "hours") + " ago"
	default:
		return cli.Plural(int(since/day), "day", "days") + " ago"
	}
}
