package updatecmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/update"
)

const doctorUsage = `usage: glus doctor [--json] [--log-dir DIR]

Tells what the system needs, without changing anything: a deprecated profile, a repository or an update that is
too old, unread news, configuration updates and preserved libraries that wait, installed packages that no
repository has any more or that have no binary package to install on the clients, services that run replaced
files, a newer kernel to boot, and too little free space for the builds.

Options:
  --json          write one JSON object: the host, how many checks need attention, and each check
  --log-dir DIR   the run logs, instead of log_dir of glus.yml or /var/log/glus

Run it as root, who reads every process and every file of Portage.

Exit status: 0 nothing needs attention, 1 something does, 2 usage errors, 3 nothing needs attention but a check
could not be done.
`

// The states of a check of glus doctor.
const (
	stateOK        = "ok"
	stateAttention = "attention"
	stateSkipped   = "skipped"
	stateUnknown   = "unknown"
	// shownItems are the items of a check that the text names: --json gives them all.
	shownItems = 20
	// staleAge is how old a repository or the last update may get.
	staleAge = 7 * 24 * time.Hour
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
	// portage are the variables of Portage's configuration that portageq tells, or nil.
	portage map[string]string
	// main is the main repository, or nil, and mainProblem why there is none.
	main        *repo.Repo
	mainProblem string
	logDir      string
	// away is the shared tree that holds the main repository, which glus update mounts and is not mounted: below it
	// is no tree, or an old one.
	away string
	env  []string
	// unmounted are the shared trees that glus update mounts and are not mounted.
	unmounted []string
	locked    bool
}

// Doctor runs "glus doctor" with args, the arguments after the command name, and returns the exit status.
func Doctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runDoctor(ctx, args, os.Environ(), stdout, stderr, defaultSystem())
}

func runDoctor(ctx context.Context, args, env []string, stdout, stderr io.Writer, sys *system) int {
	flags := cli.Flags("glus doctor")
	asJSON := flags.Bool("json", false, "")
	logDir := flags.String("log-dir", "", "")

	err := flags.Parse(args)
	if err == nil && flags.NArg() > 0 {
		err = errors.New("unexpected argument " + flags.Arg(0)) //nolint:err113 // Told once, never compared.
	}

	if err != nil {
		return cli.Usage(stdout, stderr, "glus doctor", doctorUsage, err)
	}

	examined, problem := newDoctor(ctx, env, stderr, sys, *logDir)
	if examined == nil {
		return cli.Write(stderr, "glus doctor: "+problem+"\n", cli.ExitUsage)
	}

	return writeReport("doctor", examined.checks(ctx), *asJSON, stdout, stderr)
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
		content, err := json.Marshal(report)
		if err != nil {
			return cli.Write(stderr, "glus "+command+": "+err.Error()+"\n", cli.ExitIncomplete)
		}

		return cli.Write(stdout, string(content)+"\n", status)
	}

	return cli.Write(stdout, wordReport(command, report), status)
}

// newDoctor reads glus.yml, the lock, the variables of Portage and the installed packages. Without glus.yml, it
// tells why.
func newDoctor(ctx context.Context, env []string, stderr io.Writer, sys *system, logDir string) (*doctor, string) {
	vars := variables(env)

	conf, _, err := loadConf(etcDir(vars), vars, func(text string) {
		say(stderr, "glus doctor: "+text+"\n")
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
		portage: portageVars(ctx, env, "FEATURES", "PKGDIR", "DISTDIR", "PORTAGE_TMPDIR", "EMERGE_DEFAULT_OPTS"),
		env:     env, locked: false, away: "", unmounted: nil, main: nil, mainProblem: "",
	}

	examined.main, examined.mainProblem = mainRepository(root)

	holder, err := lockHolder(procLocks, lockPath(sys, vars))
	examined.locked = err == nil && holder != 0

	if set.mount == auto {
		examined.unmounted = unmountedTrees(ctx, env)
		examined.away = examined.awayTree()
	}

	examined.checker, examined.checkErr = update.New(ctx, root)

	return examined, ""
}

// unmountedTrees are the shared trees of fstab, which glus update mounts while it runs, that are not mounted.
func unmountedTrees(ctx context.Context, env []string) []string {
	list, _ := runOutput(ctx, env, "findmnt", "--noheadings", "--output", "TARGET", "--fstab", "--raw")

	var unmounted []string

	for _, target := range sharedTrees(list) {
		if _, mounted := runOutput(ctx, env, "mountpoint", "-q", "--", target); !mounted {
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

// portageVars are the variables of Portage's configuration names, as portageq tells them, or nil when it cannot.
func portageVars(ctx context.Context, env []string, names ...string) map[string]string {
	// portageq exits with 1 when a variable is not set, and writes an empty line for it.
	output, _ := runOutput(ctx, env, portageqProgram, append([]string{"envvar"}, names...)...)

	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) != len(names) {
		return nil
	}

	values := make(map[string]string, len(names))
	for index, name := range names {
		values[name] = lines[index]
	}

	return values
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
	return []finding{
		d.profile(), d.tree(ctx), d.lastUpdate(), d.news(), d.etcUpdates(ctx), d.preservedLibs(), d.merges(ctx),
		d.noEbuild(ctx), d.binaryPackages(), d.restart(), d.kernel(), d.freeSpace(),
	}
}

// wordReport writes the report of glus command as text: a line for each check, with its items below.
func wordReport(command string, report doctorReport) string {
	headline := strconv.Itoa(report.Attention) + " checks need attention"

	switch report.Attention {
	case 0:
		headline = "nothing needs attention"
	case 1:
		headline = "1 check needs attention"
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
	hours := int(since.Hours())

	switch {
	case hours < 1:
		return "less than an hour ago"
	case hours < 24: //nolint:mnd // The hours of a day.
		return cli.Plural(hours, "hour", "hours") + " ago"
	default:
		return cli.Plural(hours/24, "day", "days") + " ago" //nolint:mnd // The hours of a day.
	}
}
