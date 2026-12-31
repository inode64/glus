package webappscmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/webapps"
)

// What the summary tells of a copy or a package. The ones that need attention make the run exit with 1.
const (
	upgradedNote   = "upgraded"
	configuredNote = "configured"
	failedNote     = "failed"
	heldNote       = "held"
	manualNote     = "manual"
	staleNote      = "stale"
	mergeNote      = "merge"
)

type note struct {
	kind, text string
}

// session is a run of "glus webapps": what it reads and runs, and what it found.
type session struct {
	exec        executor
	out, errOut io.Writer
	writeErr    error
	root        *fsroot.Root
	definitions map[string]*webapps.Definition
	init        string
	apps        []string
	notes       []note
	pretend     bool
	stopped     bool
}

func newSession(root *fsroot.Root, exec executor, out, errOut io.Writer, opts options,
	definitions []webapps.Definition,
) *session {
	byName := map[string]*webapps.Definition{}
	for index := range definitions {
		byName[definitions[index].Name()] = &definitions[index]
	}

	return &session{
		root: root, exec: exec, out: out, errOut: errOut, definitions: byName,
		init: webapps.InitSystem(root), apps: opts.apps, notes: nil, writeErr: nil, pretend: opts.pretend,
		stopped: false,
	}
}

// selected tells whether the run covers the application name of package pkg.
func (s *session) selected(name, pkg string) bool {
	return len(s.apps) == 0 || slices.Contains(s.apps, name) || pkg != "" && slices.Contains(s.apps, pkg)
}

func (s *session) notef(kind, format string, args ...any) {
	s.notes = append(s.notes, note{kind: kind, text: fmt.Sprintf(format, args...)})
}

// failed notes that what subject names failed, for err.
func (s *session) failed(subject string, err error) {
	s.notef(failedNote, "%s: %v", subject, err)
}

// printf writes to the output; a write that fails makes the run exit as incomplete.
func (s *session) printf(format string, args ...any) {
	_, err := fmt.Fprintf(s.out, format, args...)
	if err != nil && s.writeErr == nil {
		s.writeErr = err
	}
}

// needsAttention tells whether a note of kind makes the run exit with 1.
func needsAttention(kind string) bool {
	return kind == failedNote || kind == heldNote || kind == manualNote
}

// upgradeAll upgrades the copies that have a newer version, as their definitions tell.
func (s *session) upgradeAll(ctx context.Context, installs []webapps.Install) {
	for index := range installs {
		install := &installs[index]
		definition := s.definitions[install.App]

		pkg := ""
		if definition != nil {
			pkg = definition.Package
		}

		if s.stopped || !s.selected(install.App, pkg) {
			continue
		}

		switch {
		case install.Unread != nil:
			s.failed(install.String(), install.Unread)
		case install.Stale != "":
			s.notef(staleNote, "%s: %s", install, install.Stale)
		default:
			s.upgradeCopy(ctx, install, definition)
		}
	}
}

func (s *session) upgradeCopy(ctx context.Context, install *webapps.Install, definition *webapps.Definition) {
	available, err := webapps.Available(s.root, install.App)
	if err != nil {
		s.failed(install.String(), err)

		return
	}

	if definition == nil {
		steps, _ := webapps.Path(install.Version, available, webapps.StepAny)
		if len(steps) > 0 {
			s.notef(manualNote, "%s: %s is installed, and no definition tells how to upgrade %s", install, steps[0],
				install.App)
		}

		return
	}

	unfinished, err := install.Unfinished(s.root)
	if err != nil {
		s.failed(install.String(), err)

		return
	}

	steps, blocked := webapps.Path(install.Version, available, definition.Step)
	reached := install.Version

	if len(steps) > 0 || unfinished != "" {
		reached = s.upgrade(ctx, install, definition, unfinished, steps)
	}

	// A failed step has its note; the copy waits for a version only once it reached the last one it could.
	if blocked != "" && (len(steps) == 0 || reached == steps[len(steps)-1]) {
		next := webapps.NextMajor(reached)
		if next == 0 {
			s.notef(heldNote, "%s %s in %s: cannot determine the next major version", install.App, reached, install.Dir)
		} else {
			s.notef(heldNote, "%s %s in %s: %s is installed, but %s upgrades one major version at a time; "+
				"install %d first: emerge --oneshot '=%s-%d*'", install.App, reached, install.Dir, blocked, install.App,
				next, definition.Package, next)
		}
	}

	s.checkConfig(install, reached)
}

// checkConfig notes the configuration files that webapp-config set aside in the copy, at version.
func (s *session) checkConfig(install *webapps.Install, version string) {
	pending := install.PendingConfig(s.root, version)
	if len(pending) > 0 && !s.pretend {
		s.notef(mergeNote, "%s: webapp-config set aside %s; merge them with: glus etc-update %s", install.Dir,
			strings.Join(pending, ", "), install.Dir)
	}
}

// upgrade finishes the upgrade of the copy from unfinished, when it is not empty, then upgrades the copy through
// steps, and returns the version that it reached.
func (s *session) upgrade(
	ctx context.Context,
	install *webapps.Install,
	definition *webapps.Definition,
	unfinished string,
	steps []string,
) string {
	s.printf(">>> %s: %s\n", install, upgradePlan(unfinished, steps))

	owner, err := s.runAs(install, definition)
	if err != nil {
		s.failed(install.String(), err)

		return install.Version
	}

	webappArgs, err := ownerArgs(install.Owner)
	if err != nil {
		s.failed(install.String(), err)

		return install.Version
	}

	stopped, ok := s.stopServices(ctx, install.String(), definition.Services)
	defer s.startServices(ctx, install.String(), stopped)

	if !ok {
		return install.Version
	}

	// webapp-config recorded the version of an upgrade whose commands after it failed in an earlier run: they run
	// again before any other step.
	if unfinished != "" {
		env := upgradeEnv(owner, definition, install, unfinished, install.Version)
		if !s.runAll(ctx, install.App+" "+unfinished+" in "+install.Dir+" → "+install.Version,
			shell(definition.After, install.Dir, env, owner)) || !s.finished(install, unfinished, install.Version) {
			return install.Version
		}
	}

	from := install.Version

	for _, target := range steps {
		if !s.upgradeTo(ctx, install, definition, owner, webappArgs, from, target) {
			return from
		}

		from = target
	}

	return from
}

// upgradePlan words what upgrade does: it finishes the upgrade from unfinished, when it is not empty, then upgrades
// through steps.
func upgradePlan(unfinished string, steps []string) string {
	var plan []string
	if unfinished != "" {
		plan = append(plan, "finish the upgrade from "+unfinished)
	}

	if len(steps) > 0 {
		plan = append(plan, "upgrade to "+strings.Join(steps, ", then "))
	}

	return strings.Join(plan, ", then ")
}

// upgradeTo upgrades the copy from a version to target, and tells whether it did. The mark of the upgrade keeps it
// unfinished until the commands after it succeed, as webapp-config records target before they run.
func (s *session) upgradeTo(
	ctx context.Context,
	install *webapps.Install,
	definition *webapps.Definition,
	owner *account,
	webappArgs []string,
	from, target string,
) bool {
	env := upgradeEnv(owner, definition, install, from, target)

	upgrade := command{args: slices.Concat([]string{
		"webapp-config", "-U", install.App, target, "-h", install.Host, "-d", install.InstallDir,
	}, webappArgs), dir: "/", env: env, as: nil}

	if !s.pretend {
		err := webapps.MarkUnfinished(s.root, install.Dir, from, target)
		if err != nil {
			s.failed(install.String(), err)

			return false
		}
	}

	return s.runAll(
		ctx,
		install.String()+" → "+target,
		slices.Concat(shell(definition.Before, install.Dir, env, owner),
			[]command{upgrade}, shell(definition.After, install.Dir, env, owner)),
	) && s.finished(install, from, target)
}

// finished notes the copy upgraded from a version to target, once the commands after the upgrade succeeded, and
// tells whether it could record it.
func (s *session) finished(install *webapps.Install, from, target string) bool {
	if !s.pretend {
		err := webapps.MarkFinished(s.root, install.Dir)
		if err != nil {
			s.failed(install.String(), err)

			return false
		}
	}

	s.notef(upgradedNote, "%s in %s: %s → %s", install.App, install.Dir, from, target)

	return true
}

// upgradeEnv is the environment of the commands of an upgrade of the copy from a version to target.
func upgradeEnv(
	owner *account, definition *webapps.Definition, install *webapps.Install, from, target string,
) []string {
	return environment(
		owner,
		definition.Path,
		"WEBAPP_NAME="+install.App,
		"WEBAPP_DIR="+install.Dir,
		"WEBAPP_HOST="+install.Host,
		"WEBAPP_FROM="+from,
		"WEBAPP_TO="+target,
	)
}

// runAs is who runs the commands of the definition in the copy: the owner of its file, or root.
func (s *session) runAs(install *webapps.Install, definition *webapps.Definition) (*account, error) {
	if definition.RunAsOwnerOf == "" {
		return nil, nil //nolint:nilnil // No account means root, as glus runs.
	}

	return ownerOf(s.root.Host(path.Join(install.Dir, definition.RunAsOwnerOf)))
}

// ownerArgs are the -u and -g with which webapp-config installs the configuration files, as the copy had them.
func ownerArgs(owner string) ([]string, error) {
	if owner == "" {
		return nil, nil
	}

	uid, gid, found := strings.Cut(owner, ":")
	if !found {
		return nil, fmt.Errorf("%w: WEB_INSTALLEDFOR %q is not user:group", errCopy, owner)
	}

	user, err := userName(uid)
	if err != nil {
		return nil, err
	}

	group, err := groupName(gid)
	if err != nil {
		return nil, err
	}

	return []string{"-u", user, "-g", group}, nil
}

// configureAll runs emerge --config, or the commands, of the packages whose definitions ask for them, after an
// update.
func (s *session) configureAll(ctx context.Context, definitions []webapps.Definition) {
	for index := range definitions {
		definition := &definitions[index]
		if s.stopped || !definition.Updates() || !s.selected(definition.Name(), definition.Package) {
			continue
		}

		installed, err := webapps.Installed(s.root, definition.Package)
		if err != nil {
			s.failed(definition.Package, err)

			continue
		}

		configured, err := webapps.Configured(s.root, definition.Package)
		if err != nil {
			s.failed(definition.Package, err)

			continue
		}

		merge, err := webapps.LastMerge(s.root, definition.Watch)
		if err != nil {
			s.failed(definition.Package, err)

			continue
		}

		if installed == "" || installed == configured.Version && merge <= configured.Merge || !s.inUse(definition) {
			continue
		}

		s.configure(ctx, definition, configured.Version, webapps.State{Version: installed, Merge: merge})
	}
}

// inUse tells whether the application of the package runs here, as the definition tells.
func (s *session) inUse(definition *webapps.Definition) bool {
	if definition.IfExists != "" && !webapps.Exists(s.root, definition.IfExists) {
		return false
	}

	return len(definition.Services) == 0 || slices.ContainsFunc(definition.Services, func(service string) bool {
		return webapps.Enabled(s.root, s.init, service)
	})
}

// configure runs emerge --config, or the commands, of the package, which was configured for the version from, and
// records the state that they ran for.
func (s *session) configure(ctx context.Context, definition *webapps.Definition, from string, state webapps.State) {
	installed := state.Version
	subject := definition.Package + "-" + installed

	action := "after its update"
	if definition.Config {
		action = "emerge --config"
	}

	s.printf(">>> %s: %s\n", subject, action)

	stopped, ok := s.stopServices(ctx, subject, definition.Services)
	defer s.startServices(ctx, subject, stopped)

	if !ok {
		return
	}

	env := environment(nil, definition.Path, "WEBAPP_NAME="+definition.Name(), "WEBAPP_DIR=", "WEBAPP_FROM="+from,
		"WEBAPP_TO="+installed)

	commands := shell(definition.Before, "/", env, nil)
	if definition.Config {
		config := command{args: []string{"emerge", cli.NoAsk, "--config", "=" + subject}, dir: "/", env: env, as: nil}
		commands = append(commands, config)
	}

	if !s.runAll(ctx, subject, slices.Concat(commands, shell(definition.Commands, "/", env, nil),
		shell(definition.After, "/", env, nil))) {
		return
	}

	if !s.pretend {
		err := webapps.MarkConfigured(s.root, definition.Package, state)
		if err != nil {
			s.failed(subject, err)

			return
		}
	}

	s.notef(configuredNote, "%s", subject)
}

// stopServices stops the services that run, and returns them; false tells that the command of one failed. That one is
// among them when it runs no longer, as after a stop that ran out of time.
func (s *session) stopServices(ctx context.Context, subject string, services []string) ([]string, bool) {
	var stopped []string

	for _, service := range services {
		status := serviceCommand(s.init, service, statusAction)
		if !s.exec.succeeds(&status) {
			continue
		}

		if !s.runAll(ctx, subject, []command{serviceCommand(s.init, service, stopAction)}) {
			if !s.exec.succeeds(&status) {
				stopped = append(stopped, service)
			}

			return stopped, false
		}

		stopped = append(stopped, service)
	}

	return stopped, true
}

// startServices starts again the services that stopServices stopped, whatever happened meanwhile, an interrupt
// included: they ran before.
func (s *session) startServices(ctx context.Context, subject string, stopped []string) {
	for _, service := range slices.Backward(stopped) {
		s.runAll(context.WithoutCancel(ctx), subject, []command{serviceCommand(s.init, service, startAction)})
	}
}

// runAll runs the commands in order, and stops at the first that fails, which it notes.
func (s *session) runAll(ctx context.Context, subject string, commands []command) bool {
	for index := range commands {
		cmd := &commands[index]

		if ctx.Err() != nil {
			s.stopped = true
			s.notef(failedNote, "%s: interrupted before %s", subject, cmd)

			return false
		}

		s.printf("  %s\n", cmd.describe())

		if s.pretend {
			continue
		}

		// An interrupt stops the run between commands, never within one: a half-done upgrade is worse.
		status, err := s.exec.run(context.WithoutCancel(ctx), cmd, s.out, s.errOut)
		if err != nil || status != 0 {
			s.notef(failedNote, "%s: %s %s", subject, cmd, failure(status, err))

			return false
		}
	}

	return true
}

func failure(status int, err error) string {
	if err != nil {
		return "did not run: " + err.Error()
	}

	if status < 0 {
		return "was killed"
	}

	return "exited with " + strconv.Itoa(status)
}

// shellProgram runs the commands of a definition, as shellProgram -c LINE.
const shellProgram = "/bin/sh"

// shell turns the commands of a definition into commands of shellProgram, run in dir with env as owner.
func shell(lines []string, dir string, env []string, owner *account) []command {
	commands := make([]command, 0, len(lines))
	for _, line := range lines {
		commands = append(commands, command{args: []string{shellProgram, "-c", line}, dir: dir, env: env, as: owner})
	}

	return commands
}

// environment is the environment of the commands: the one of glus with vars, the home of owner, and dir, if any,
// searched first for their programs.
func environment(owner *account, dir string, vars ...string) []string {
	// os.Environ returns a copy, which the appends below cannot share with another caller.
	env := os.Environ()
	if owner != nil {
		env = append(env, "HOME="+owner.home, "USER="+owner.name, "LOGNAME="+owner.name)
	}

	// A process takes the last value of a variable that its environment repeats. An empty PATH gets no separator,
	// which would search the directory of the command too.
	if dir != "" {
		env = append(env, "PATH="+strings.Join(slices.DeleteFunc([]string{dir, os.Getenv("PATH")},
			func(part string) bool { return part == "" }), string(os.PathListSeparator)))
	}

	return append(env, vars...)
}

// finish prints the summary of the run, and returns its exit status with the summary, which its check gets.
func (s *session) finish() (int, string) {
	status := cli.ExitOK

	lines := make([]string, 0, len(s.notes))

	for _, found := range s.notes {
		kind := found.kind
		if s.pretend && (kind == upgradedNote || kind == configuredNote) {
			kind = "would be " + kind
		}

		lines = append(lines, kind+": "+found.text+"\n")

		if needsAttention(found.kind) {
			status = cli.ExitFound
		}
	}

	summary := strings.Join(lines, "")
	if summary != "" {
		s.printf("\n%s", summary)
	}

	if s.stopped || s.writeErr != nil {
		status = cli.ExitIncomplete
	}

	return status, summary
}
