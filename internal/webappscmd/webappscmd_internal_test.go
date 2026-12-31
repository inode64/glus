package webappscmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/healthchecks"
	"github.com/inode64/glus/portage/vdb/vdbtest"
	"github.com/inode64/glus/webapps"
)

const (
	cloudDir     = "/var/www/cloud/htdocs"
	mailDir      = "/var/www/mail/htdocs"
	erpDir       = "/var/www/erp/htdocs"
	pretendArg   = "--pretend"
	configDirArg = "--config-dir"
	occUpgrade   = "php occ upgrade || [ $? -eq 2 ]"
	// maintenanceOff ends the maintenance mode that occ upgrade keeps when it found it on.
	maintenanceOff = "php occ maintenance:mode --off"
	stopCmd        = "rc-service listmonk stop"
	configCmd      = "emerge --ask=n --config =www-apps/listmonk-bin-6.2.0"
	startCmd       = "rc-service listmonk start"
	statusCmd      = "rc-service --quiet listmonk status"
)

// fakeExecutor records the commands instead of running them.
type fakeExecutor struct {
	// status is the exit status of a command, by its line; 0 when it is not there.
	status map[string]int
	// running are the status commands that succeed.
	running []string
	ran     []string
}

func (f *fakeExecutor) run(_ context.Context, cmd *command, _, _ io.Writer) (int, error) {
	line := cmd.String()
	if cmd.as != nil {
		line += " (as " + cmd.as.name + ")"
	}

	f.ran = append(f.ran, line)

	return f.status[cmd.String()], nil
}

func (f *fakeExecutor) succeeds(cmd *command) bool {
	return slices.Contains(f.running, cmd.String())
}

func webappFile(app, version string) string {
	return "# .webapp\nWEB_PN=\"" + app + "\"\nWEB_PVR=\"" + version + "\"\nWEB_INSTALLEDFOR=\"0:0\"\n" +
		"WEB_HOSTNAME=\"" + app + "\"\nWEB_INSTALLDIR=\"/\"\n"
}

// fixture is a system with a Nextcloud that has to wait for a major version, a Roundcube to upgrade, a Dolibarr
// without a definition, a stale record, a listmonk whose database has to be upgraded, and a Redmine that only
// builds here.
func fixture(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{
		webapps.DatabaseDir + "/nextcloud/31.0.9/installs":   "1 0 0 " + cloudDir + "\n",
		webapps.DatabaseDir + "/roundcube/1.6.14/installs":   "1 0 0 " + mailDir + "\n",
		webapps.DatabaseDir + "/dolibarr/24.0.4/installs":    "1 0 0 " + erpDir + "\n",
		webapps.DatabaseDir + "/owncloud/10.5.0/installs":    "1 0 0 " + cloudDir + "\n",
		cloudDir + "/.webapp":                                webappFile("nextcloud", "31.0.9"),
		cloudDir + "/config/config.php":                      "<?php\n",
		mailDir + "/.webapp":                                 webappFile("roundcube", "1.6.14"),
		mailDir + "/config/._cfg0000_defaults.inc.php":       "",
		erpDir + "/.webapp":                                  webappFile("dolibarr", "24.0.4"),
		webapps.SharedDir + "/roundcube/1.6.22/config-files": "htdocs/config/defaults.inc.php\n",
		"/etc/runlevels/default/listmonk":                    "",
	}

	for name, content := range files {
		vdbtest.File(t, dir, name, content)
	}

	for _, version := range []string{"nextcloud/32.0.6", "nextcloud/33.0.5", "nextcloud/35.0.1", "dolibarr/25.0.1"} {
		vdbtest.Dir(t, dir, webapps.SharedDir+"/"+version)
	}

	vdbtest.Install(t, dir, "www-apps/listmonk-bin-6.2.0", "0")
	vdbtest.Install(t, dir, "www-apps/redmine-7.0.3", "0")

	return dir
}

type result struct {
	stdout, stderr string
	ran            []string
	status         int
}

func runFixture(ctx context.Context, t *testing.T, dir string, exec *fakeExecutor, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	args = append([]string{configDirArg, dir + webapps.DefaultConfigDir}, args...)
	status := run(ctx, args, &stdout, &stderr, system{exec: exec, client: nil, root: dir, env: nil})

	return result{stdout: stdout.String(), stderr: stderr.String(), ran: exec.ran, status: status}
}

func currentUser(t *testing.T) string {
	t.Helper()

	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}

	return current.Username
}

func TestPretendRunsNothing(t *testing.T) {
	t.Parallel()

	exec := &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil}
	got := runFixture(t.Context(), t, fixture(t), exec, pretendArg)

	if got.status != cli.ExitFound || len(got.ran) != 0 || got.stderr != "" {
		t.Fatalf("status %d, ran %v, stderr %q", got.status, got.ran, got.stderr)
	}

	for _, want := range []string{
		">>> nextcloud 31.0.9 in " + cloudDir + ": upgrade to 32.0.6, then 33.0.5\n" +
			"  $ php occ maintenance:mode --on    (as " + currentUser(t) + ")\n" +
			"  $ webapp-config -U nextcloud 32.0.6 -h nextcloud -d / -u root -g root\n",
		">>> www-apps/listmonk-bin-6.2.0: emerge --config\n  $ " + stopCmd +
			"\n  $ emerge --ask=n --config =www-apps/listmonk-bin-6.2.0\n  $ " + startCmd + "\n",
		"would be upgraded: nextcloud in " + cloudDir + ": 32.0.6 → 33.0.5\n",
		"held: nextcloud 33.0.5 in " + cloudDir + ": 35.0.1 is installed, but nextcloud upgrades one major version " +
			"at a time; install 34 first: emerge --oneshot '=www-apps/nextcloud-34*'\n",
		"manual: dolibarr 24.0.4 in " + erpDir + ": 25.0.1 is installed, and no definition tells how to upgrade",
		"stale: owncloud 10.5.0 in " + cloudDir + ": the directory holds nextcloud 31.0.9\n",
		"would be configured: www-apps/listmonk-bin-6.2.0\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, got.stdout)
		}
	}

	if strings.Contains(got.stdout, "redmine") || strings.Contains(got.stdout, "merge:") {
		t.Errorf("Redmine has no database.yml here, and pretend merges nothing:\n%s", got.stdout)
	}
}

func TestRunUpgradesAndConfigures(t *testing.T) {
	t.Parallel()

	dir := fixture(t)
	exec := &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil}
	got := runFixture(t.Context(), t, dir, exec)
	owner := " (as " + currentUser(t) + ")"

	want := []string{
		"php occ maintenance:mode --on" + owner,
		"webapp-config -U nextcloud 32.0.6 -h nextcloud -d / -u root -g root",
		occUpgrade + owner,
		maintenanceOff + owner,
		"php occ db:add-missing-columns" + owner,
		"php occ db:add-missing-indices" + owner,
		"php occ db:add-missing-primary-keys" + owner,
		"php occ maintenance:mode --on" + owner,
		"webapp-config -U nextcloud 33.0.5 -h nextcloud -d / -u root -g root",
		occUpgrade + owner,
		maintenanceOff + owner,
		"php occ db:add-missing-columns" + owner,
		"php occ db:add-missing-indices" + owner,
		"php occ db:add-missing-primary-keys" + owner,
		"webapp-config -U roundcube 1.6.22 -h roundcube -d / -u root -g root",
		`php bin/update.sh --version="$WEBAPP_FROM" -y`,
		"php bin/indexcontacts.sh",
		stopCmd,
		configCmd,
		startCmd,
	}
	if !slices.Equal(got.ran, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(got.ran, "\n"), strings.Join(want, "\n"))
	}

	for _, line := range []string{
		"upgraded: nextcloud in " + cloudDir + ": 31.0.9 → 32.0.6\n",
		"upgraded: roundcube in " + mailDir + ": 1.6.14 → 1.6.22\n",
		"merge: " + mailDir + ": webapp-config set aside " + mailDir + "/config/._cfg0000_defaults.inc.php; " +
			"merge them with: glus etc-update " + mailDir + "\n",
		"configured: www-apps/listmonk-bin-6.2.0\n",
	} {
		if !strings.Contains(got.stdout, line) {
			t.Errorf("output lacks %q:\n%s", line, got.stdout)
		}
	}

	root := vdbtest.Root(t, dir)

	state, err := webapps.Configured(root, "www-apps/listmonk-bin")
	if err != nil || state != (webapps.State{Version: "6.2.0", Merge: 0}) {
		t.Errorf("state = %+v, %v", state, err)
	}

	again := runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil},
		"listmonk-bin")
	if len(again.ran) != 0 || again.status != cli.ExitOK {
		t.Errorf("listmonk is configured for 6.2.0, yet ran %v, status %d", again.ran, again.status)
	}
}

func TestAFailedCommandStopsItsCopy(t *testing.T) {
	t.Parallel()

	exec := &fakeExecutor{
		status:  map[string]int{occUpgrade: 1, configCmd: 1},
		running: []string{statusCmd},
		ran:     nil,
	}
	got := runFixture(t.Context(), t, fixture(t), exec, "nextcloud", "www-apps/listmonk-bin")

	want := []string{
		"php occ maintenance:mode --on", "webapp-config -U nextcloud 32.0.6 -h nextcloud -d / -u root -g root",
		occUpgrade, stopCmd, configCmd, startCmd,
	}
	if len(got.ran) != len(want) || got.status != cli.ExitFound {
		t.Fatalf("status %d, ran\n%s", got.status, strings.Join(got.ran, "\n"))
	}

	for index, line := range want {
		if !strings.HasPrefix(got.ran[index], line) {
			t.Errorf("ran %q, want %q", got.ran[index], line)
		}
	}

	for _, line := range []string{
		"failed: nextcloud 31.0.9 in " + cloudDir + " → 32.0.6: " + occUpgrade + " exited with 1\n",
		"failed: www-apps/listmonk-bin-6.2.0: emerge --ask=n --config =www-apps/listmonk-bin-6.2.0 exited with 1\n",
	} {
		if !strings.Contains(got.stdout, line) {
			t.Errorf("output lacks %q:\n%s", line, got.stdout)
		}
	}

	if strings.Contains(got.stdout, "held:") || strings.Contains(got.stdout, "roundcube") {
		t.Errorf("a failed copy is not held, and roundcube is not selected:\n%s", got.stdout)
	}
}

// recordUpgrade records the copy of app at dir as webapp-config -U does when it upgrades it from one version to
// another.
func recordUpgrade(t *testing.T, dir, app, copyDir, from, to string) {
	t.Helper()

	vdbtest.File(t, dir, copyDir+"/.webapp", webappFile(app, to))
	vdbtest.File(t, dir, webapps.DatabaseDir+"/"+app+"/"+to+"/installs", "1 0 0 "+copyDir+"\n")
	vdbtest.File(t, dir, webapps.DatabaseDir+"/"+app+"/"+from+"/installs", "")
}

func TestAFailedUpgradeIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()

	// bin/update.sh fails after webapp-config -U recorded Roundcube 1.6.22: the database is still that of 1.6.14.
	const update = `php bin/update.sh --version="$WEBAPP_FROM" -y`

	dir := fixture(t)
	got := runFixture(t.Context(), t, dir, &fakeExecutor{status: map[string]int{update: 1}, running: nil, ran: nil},
		"roundcube")
	recordUpgrade(t, dir, "roundcube", mailDir, "1.6.14", "1.6.22")

	exec := &fakeExecutor{status: nil, running: nil, ran: nil}
	again := runFixture(t.Context(), t, dir, exec, "roundcube")

	if got.status != cli.ExitFound || again.status != cli.ExitOK ||
		!slices.Equal(again.ran, []string{update, "php bin/indexcontacts.sh"}) ||
		!strings.Contains(again.stdout, ">>> roundcube 1.6.22 in "+mailDir+": finish the upgrade from 1.6.14\n") ||
		!strings.Contains(again.stdout, "upgraded: roundcube in "+mailDir+": 1.6.14 → 1.6.22\n") {
		t.Errorf("status %d, then %d, ran %v:\n%s", got.status, again.status, again.ran, again.stdout)
	}

	again = runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "roundcube")
	if len(again.ran) != 0 || again.status != cli.ExitOK {
		t.Errorf("a finished upgrade ran %v again, status %d", again.ran, again.status)
	}

	// occ upgrade of Nextcloud 32 fails twice: the copy takes no step to 33 over a database of 31.
	dir = fixture(t)
	failing := &fakeExecutor{status: map[string]int{occUpgrade: 1}, running: nil, ran: nil}
	runFixture(t.Context(), t, dir, failing, "nextcloud")
	recordUpgrade(t, dir, "nextcloud", cloudDir, "31.0.9", "32.0.6")

	failing = &fakeExecutor{status: map[string]int{occUpgrade: 1}, running: nil, ran: nil}
	got = runFixture(t.Context(), t, dir, failing, "nextcloud")

	if got.status != cli.ExitFound || len(got.ran) != 1 || !strings.HasPrefix(got.ran[0], occUpgrade) ||
		!strings.Contains(got.stdout, "failed: nextcloud 31.0.9 in "+cloudDir+" → 32.0.6: "+occUpgrade+" exited") {
		t.Errorf("status %d, ran %v:\n%s", got.status, got.ran, got.stdout)
	}
}

func TestServicesThatDoNotRunStayStopped(t *testing.T) {
	t.Parallel()

	exec := &fakeExecutor{status: nil, running: nil, ran: nil}
	got := runFixture(t.Context(), t, fixture(t), exec, "listmonk-bin")

	if !slices.Equal(got.ran, []string{configCmd}) {
		t.Errorf("ran %v", got.ran)
	}

	// A name that no definition and no copy has is misspelt, not one with nothing to do.
	got = runFixture(t.Context(), t, fixture(t), &fakeExecutor{status: nil, running: nil, ran: nil}, "nextcloud",
		"nextclod")
	if got.status != cli.ExitUsage || len(got.ran) != 0 || !strings.Contains(got.stderr, "nextclod names no") {
		t.Errorf("a misspelt application: status %d, ran %v, stderr %q", got.status, got.ran, got.stderr)
	}
}

func TestLocalDefinitions(t *testing.T) {
	t.Parallel()

	dir := fixture(t)
	vdbtest.File(t, dir, "/etc/portage/webapps.d/www-apps/dolibarr.yml", "after:\n  - echo done\n")
	vdbtest.File(t, dir, "/etc/portage/webapps.d/www-apps/redmine.yml", "if_exists: /etc/runlevels\n")

	got := runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "dolibarr",
		"redmine")

	want := []string{
		"webapp-config -U dolibarr 25.0.1 -h dolibarr -d / -u root -g root", "echo done",
		"emerge --ask=n --config =www-apps/redmine-7.0.3",
	}
	if !slices.Equal(got.ran, want) || got.status != cli.ExitOK {
		t.Errorf("status %d, ran %v", got.status, got.ran)
	}

	bad := fixture(t)
	vdbtest.File(t, bad, "/etc/portage/webapps.d/www-apps/dolibarr.yml", "step: minor\n")

	got = runFixture(t.Context(), t, bad, &fakeExecutor{status: nil, running: nil, ran: nil})
	if got.status != cli.ExitUsage || !strings.Contains(got.stderr, "dolibarr.yml:1: invalid definition") {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}
}

// pathExecutor records the commands, and the PATH with which each one runs.
type pathExecutor struct {
	fakeExecutor

	paths []string
}

func (p *pathExecutor) run(ctx context.Context, cmd *command, out, errOut io.Writer) (int, error) {
	found := ""

	for _, variable := range cmd.env {
		if value, ok := strings.CutPrefix(variable, "PATH="); ok {
			found = value
		}
	}

	p.paths = append(p.paths, found)

	return p.fakeExecutor.run(ctx, cmd, out, errOut)
}

func TestAPathIsSearchedFirstForThePrograms(t *testing.T) {
	t.Parallel()

	const phpDir = "/usr/lib64/php8.4/bin"

	dir := fixture(t)
	vdbtest.File(t, dir, "/etc/portage/webapps.d/www-apps/nextcloud.yml", "path: "+phpDir+"\n")

	for app, want := range map[string]bool{"nextcloud": true, "roundcube": false} {
		exec := new(pathExecutor)

		var stdout, stderr bytes.Buffer

		run(t.Context(), []string{"--" + configDirFlag, dir + webapps.DefaultConfigDir, app}, &stdout, &stderr,
			system{exec: exec, client: nil, root: dir, env: nil})

		if len(exec.paths) == 0 {
			t.Fatalf("%s ran nothing: %s", app, stderr.String())
		}

		for index, got := range exec.paths {
			if strings.HasPrefix(got, phpDir+":") != want {
				t.Errorf("%s: %s runs with PATH %q", app, exec.ran[index], got)
			}
		}
	}
}

func TestInterruptedRunStops(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	got := runFixture(ctx, t, fixture(t), &fakeExecutor{status: nil, running: nil, ran: nil})
	if got.status != cli.ExitIncomplete || len(got.ran) != 0 || !strings.Contains(got.stdout, "interrupted") {
		t.Errorf("status %d, ran %v:\n%s", got.status, got.ran, got.stdout)
	}
}

// hookedExecutor calls hook when it runs the command hookAt.
type hookedExecutor struct {
	hook   func()
	fake   *fakeExecutor
	hookAt string
}

func (h *hookedExecutor) run(ctx context.Context, cmd *command, out, errOut io.Writer) (int, error) {
	if cmd.String() == h.hookAt {
		h.hook()
	}

	return h.fake.run(ctx, cmd, out, errOut)
}

func (h *hookedExecutor) succeeds(cmd *command) bool {
	return h.fake.succeeds(cmd)
}

func TestAnInterruptStartsTheStoppedServices(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	fake := &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil}
	exec := &hookedExecutor{hook: cancel, fake: fake, hookAt: stopCmd}

	var stdout bytes.Buffer

	dir := fixture(t)
	status := run(ctx, []string{configDirArg, dir + webapps.DefaultConfigDir, "listmonk-bin"}, &stdout, io.Discard,
		system{exec: exec, client: nil, root: dir, env: nil})

	if status != cli.ExitIncomplete || !slices.Equal(fake.ran, []string{stopCmd, startCmd}) {
		t.Errorf("status %d, ran %v:\n%s", status, fake.ran, stdout.String())
	}
}

func TestAServiceThatAFailedStopEndedStartsAgain(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		// after are the status commands that succeed after the failed stop.
		after, ran []string
	}{
		{after: nil, ran: []string{stopCmd, startCmd}},
		{after: []string{statusCmd}, ran: []string{stopCmd}},
	} {
		fake := &fakeExecutor{status: map[string]int{stopCmd: 1}, running: []string{statusCmd}, ran: nil}
		exec := &hookedExecutor{hook: func() { fake.running = test.after }, fake: fake, hookAt: stopCmd}

		var stdout bytes.Buffer

		dir := fixture(t)
		status := run(t.Context(), []string{configDirArg, dir + webapps.DefaultConfigDir, "listmonk-bin"}, &stdout,
			io.Discard, system{exec: exec, client: nil, root: dir, env: nil})

		if status != cli.ExitFound || !slices.Equal(fake.ran, test.ran) ||
			!strings.Contains(stdout.String(), stopCmd+" exited with 1\n") {
			t.Errorf("status %d, ran %q; want %q:\n%s", status, fake.ran, test.ran, stdout.String())
		}
	}
}

func TestCheckAndUsage(t *testing.T) {
	t.Parallel()

	dir := fixture(t)

	got := runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "--check")
	if got.status != cli.ExitOK ||
		!strings.Contains(got.stdout, "www-apps/nextcloud: webapp-config -U, one major version at a time, "+
			"before: 1, after: 5\n  www-apps/nextcloud.yml\n") ||
		!strings.Contains(got.stdout, "www-apps/listmonk-bin: emerge --config, services: 1\n") {
		t.Errorf("status %d:\n%s", got.status, got.stdout)
	}

	for _, args := range [][]string{{"--nope"}, {"--config-dir="}, {"--", "-x"}} {
		var stderr bytes.Buffer

		status := run(t.Context(), args, io.Discard, &stderr, system{exec: nil, client: nil, root: dir, env: nil})
		if status != cli.ExitUsage || !strings.Contains(stderr.String(), "usage: glus webapps") {
			t.Errorf("%v: status %d, stderr %q", args, status, stderr.String())
		}
	}

	none := system{exec: nil, client: nil, root: dir, env: nil}

	for _, help := range []string{"-h", "--help"} {
		var stdout bytes.Buffer

		if status := run(t.Context(), []string{help}, &stdout, io.Discard, none); status != 0 ||
			!strings.HasPrefix(stdout.String(), "usage: glus webapps") {
			t.Errorf("%s: status %d, stdout %q", help, status, stdout.String())
		}
	}
}

func TestCommandLines(t *testing.T) {
	t.Parallel()

	quoted := command{as: nil, dir: "/", args: []string{"emerge", "--config", "=a/b-1", "it's here"}, env: nil}
	if got := quoted.String(); got != `emerge --config =a/b-1 'it'\''s here'` {
		t.Errorf("quoted = %s", got)
	}

	for init, want := range map[string][]string{
		webapps.OpenRC:  {"rc-service --quiet x status", "rc-service x stop"},
		webapps.Systemd: {"systemctl --quiet is-active x", "systemctl stop x"},
	} {
		status, stop := serviceCommand(init, "x", "status"), serviceCommand(init, "x", "stop")
		if status.String() != want[0] || stop.String() != want[1] {
			t.Errorf("%s: %s, %s", init, status.String(), stop.String())
		}
	}
}

func TestHostExecutor(t *testing.T) {
	t.Parallel()

	host := hostExecutor{}

	status, err := host.run(
		t.Context(),
		&command{as: nil, dir: "/", args: []string{"/bin/sh", "-c", "exit 3"}, env: nil},
		io.Discard,
		io.Discard,
	)
	if err != nil || status != 3 {
		t.Errorf("exit 3: %d, %v", status, err)
	}

	_, err = host.run(
		t.Context(),
		&command{as: nil, dir: "/", args: []string{"/nonexistent/program"}, env: nil},
		io.Discard,
		io.Discard,
	)
	if err == nil {
		t.Error("a missing program ran")
	}

	if !host.succeeds(&command{as: nil, dir: "/", args: []string{"/bin/sh", "-c", "true"}, env: nil}) {
		t.Error("true failed")
	}

	// A command leads a process group of its own, which a signal to that of glus does not reach.
	var group bytes.Buffer

	_, err = host.run(t.Context(), &command{
		as: nil, dir: "/", args: []string{shellProgram, "-c", `echo $$ $(cut -d ' ' -f 5 /proc/$$/stat)`}, env: nil,
	}, &group, io.Discard)

	pid, pgid, _ := strings.Cut(strings.TrimSpace(group.String()), " ")
	if err != nil || pid == "" || pgid != pid {
		t.Errorf("a command runs as pid %q in the process group %q, %v", pid, pgid, err)
	}

	file := filepath.Join(t.TempDir(), "config.php")
	vdbtest.File(t, filepath.Dir(file), "/config.php", "")

	owner, err := ownerOf(file)
	if err != nil || owner.name != currentUser(t) ||
		strconv.FormatUint(uint64(owner.uid), 10) != strconv.Itoa(os.Getuid()) {
		t.Errorf("owner = %+v, %v", owner, err)
	}

	args, err := ownerArgs("0:apache")
	if err != nil || !slices.Equal(args, []string{"-u", "root", "-g", "apache"}) {
		t.Errorf("owner args = %v, %v", args, err)
	}

	_, err = ownerArgs("0")
	if err == nil {
		t.Error("WEB_INSTALLEDFOR without a group")
	}
}

func TestOwnerRunsWithItsOwnGroup(t *testing.T) {
	t.Parallel()

	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}

	other := slices.IndexFunc(groups, func(gid int) bool { return gid != os.Getgid() })
	if other < 0 {
		t.Skip("the user has no group besides its own")
	}

	// The file's group is another one of the owner's: the commands still run with the owner's primary group, as
	// they would when the owner ran them.
	file := filepath.Join(t.TempDir(), "config.php")
	vdbtest.File(t, filepath.Dir(file), "/config.php", "")

	err = os.Chown(file, -1, groups[other])
	if err != nil {
		t.Fatal(err)
	}

	owner, err := ownerOf(file)
	if err != nil || int(owner.gid) != os.Getgid() {
		t.Errorf("owner = %+v, %v; want gid %d", owner, err, os.Getgid())
	}
}

// A web server that owns config/ may put a link to a file of root in place of config.php, and would so have root run
// the commands, in a directory where it chooses the code.
func TestALinkOfTheOwnerDoesNotChooseAnotherAccount(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("the links that root makes are trusted")
	}

	dir := t.TempDir()
	link := filepath.Join(dir, "config.php")
	vdbtest.Link(t, dir, "/config.php", "/")

	owner, err := ownerOf(link)
	if !errors.Is(err, errCopy) {
		t.Errorf("owner = %+v, %v; want an error", owner, err)
	}

	vdbtest.File(t, dir, "/real.php", "")
	vdbtest.Link(t, dir, "/own.php", "real.php")

	owner, err = ownerOf(filepath.Join(dir, "own.php"))
	if err != nil || owner.name != currentUser(t) {
		t.Errorf("owner of a link to a file of its own = %+v, %v", owner, err)
	}
}

// The account that owns config/, or the directory that holds it, may put a file of root there without a link in its
// place.
func TestADirectoryOfAnotherAccountDoesNotChooseRoot(t *testing.T) {
	t.Parallel()

	if os.Getuid() == 0 {
		t.Skip("the directories of root are trusted")
	}

	// A file of root in a directory of root, which the test only looks at.
	owner, err := ownerOf("/etc/passwd")
	if err != nil || owner.uid != 0 {
		t.Errorf("owner of a file of root in a directory of root = %+v, %v; want root", owner, err)
	}

	dir := fixture(t)
	vdbtest.Link(t, dir, erpDir+"/config", "/etc")
	vdbtest.File(t, dir, webapps.DefaultConfigDir+"/www-apps/dolibarr.yml",
		"run_as_owner_of: config/passwd\nservices:\n  - listmonk\nbefore:\n  - php before\n")

	exec := &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil}

	got := runFixture(t.Context(), t, dir, exec, "dolibarr")
	if got.status != cli.ExitFound || len(got.ran) != 0 || !strings.Contains(got.stdout, "/config to another account") {
		t.Errorf("status %d, ran %v, stdout %q; want the directory to correct, and nothing run", got.status, got.ran,
			got.stdout)
	}
}

const checkPath = "the-check-of-the-webapps"

// pingServer stands for Healthchecks: it answers status and keeps the pings, as "PATH\nBODY".
type pingServer struct {
	got    []string
	mu     sync.Mutex
	status int
}

func (p *pingServer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		writer.WriteHeader(http.StatusBadRequest)

		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.got = append(p.got, request.URL.Path+"\n"+string(body))
	writer.WriteHeader(p.status)
}

func (p *pingServer) received() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.got)
}

// pingFixture is fixture with a Healthchecks that answers status, at the ping URL that it returns.
func pingFixture(t *testing.T, status int) (string, *pingServer, string) {
	t.Helper()

	server := &pingServer{got: nil, mu: sync.Mutex{}, status: status}
	listener := httptest.NewServer(server)
	t.Cleanup(listener.Close)

	return fixture(t), server, listener.URL + "/ping/" + checkPath
}

func runPinged(t *testing.T, dir string, env []string, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	exec := &fakeExecutor{status: nil, running: []string{statusCmd}, ran: nil}

	args = append([]string{"--" + configDirFlag, dir + webapps.DefaultConfigDir}, args...)
	status := run(t.Context(), args, &stdout, &stderr,
		system{exec: exec, client: healthchecks.Client(), root: dir, env: env})

	return result{stdout: stdout.String(), stderr: stderr.String(), ran: exec.ran, status: status}
}

func TestReportsTheRunToItsCheck(t *testing.T) {
	t.Parallel()

	dir, server, pingURL := pingFixture(t, http.StatusOK)
	vdbtest.File(t, dir, "/etc/portage/glus.yml", "healthchecks:\n  update: http://127.0.0.1:1/not-this-one\n"+
		"  webapps: "+pingURL+"\n")

	got := runPinged(t, dir, nil)
	pings := server.received()

	if got.status != cli.ExitFound || len(pings) != 2 || pings[0] != "/ping/"+checkPath+"/start\n" ||
		!strings.HasPrefix(pings[1], "/ping/"+checkPath+"/1\nmanual: dolibarr 24.0.4") ||
		!strings.Contains(pings[1], "\nupgraded: roundcube in "+mailDir+": 1.6.14 → 1.6.22\n") ||
		!strings.HasSuffix(got.stdout, "\n\n"+strings.TrimPrefix(pings[1], "/ping/"+checkPath+"/1\n")) {
		t.Fatalf("status %d, pings %q", got.status, pings)
	}

	if strings.Contains(got.stdout+got.stderr, checkPath) {
		t.Errorf("the ping URL was shown:\n%s%s", got.stdout, got.stderr)
	}
}

func TestReportsNothingForARunThatIsNotTheWatchedOne(t *testing.T) {
	t.Parallel()

	dir, server, pingURL := pingFixture(t, http.StatusOK)
	vdbtest.File(t, dir, "/etc/portage/glus.yml", "healthchecks:\n  webapps: "+pingURL+"\n")

	for _, args := range [][]string{{pretendArg}, {"roundcube"}, {"--no-healthchecks"}, {"--check"}} {
		got := runPinged(t, dir, nil, args...)
		if got.stderr != "" {
			t.Errorf("%v: stderr %q", args, got.stderr)
		}
	}

	if pings := server.received(); len(pings) != 0 {
		t.Errorf("pings %q", pings)
	}
}

func TestTheCommandLineAndTheEnvironmentNameTheCheck(t *testing.T) {
	t.Parallel()

	dir, server, pingURL := pingFixture(t, http.StatusOK)

	runPinged(t, dir, []string{"GLUS_HEALTHCHECKS_WEBAPPS=" + pingURL})
	runPinged(t, dir, []string{"GLUS_HEALTHCHECKS_WEBAPPS=http://127.0.0.1:1/x"}, "--healthchecks", pingURL)

	if pings := server.received(); len(pings) != 4 {
		t.Errorf("pings %q", pings)
	}
}

func TestAnInvalidCheckStopsTheRun(t *testing.T) {
	t.Parallel()

	dir, server, pingURL := pingFixture(t, http.StatusOK)

	for _, conf := range []string{"healthchecks:\n  webapps: " + pingURL + "?x=1\n", "healthchecks:\n  nope: x\n"} {
		vdbtest.File(t, dir, "/etc/portage/glus.yml", conf)

		got := runPinged(t, dir, nil)
		if got.status != cli.ExitUsage || len(got.ran) != 0 || strings.Contains(got.stderr, checkPath) {
			t.Errorf("%q: status %d, ran %v, stderr %q", conf, got.status, got.ran, got.stderr)
		}
	}

	if pings := server.received(); len(pings) != 0 {
		t.Errorf("pings %q", pings)
	}
}

func TestAFailedPingKeepsTheExitStatus(t *testing.T) {
	t.Parallel()

	dir, server, pingURL := pingFixture(t, http.StatusNotFound)

	got := runPinged(t, dir, nil, "--healthchecks", pingURL)
	if got.status != cli.ExitFound || len(server.received()) != 2 ||
		!strings.Contains(got.stderr, "the Healthchecks start ping failed: the Healthchecks server answered 404") ||
		!strings.Contains(got.stderr, "the Healthchecks end ping failed") {
		t.Errorf("status %d, stderr %q", got.status, got.stderr)
	}
}

func TestAnIncompleteWebappIdentityIsNotStale(t *testing.T) {
	t.Parallel()

	for _, record := range []string{
		"WEB_PN=\"roundcube\"\n", "WEB_PVR=\"1.6.14\"\n",
		"WEB_PN=\"roundcube\"\nWEB_PVR=\"1.6", "WEB_PN=\"roundcube\nWEB_PVR=\"1.6.14\"\n",
	} {
		dir := fixture(t)
		vdbtest.File(t, dir, mailDir+"/.webapp", record)

		exec := &fakeExecutor{status: nil, running: nil, ran: nil}
		got := runFixture(t.Context(), t, dir, exec, "roundcube")
		want := "\nfailed: roundcube 1.6.14 in " + mailDir + ": .webapp has an incomplete WEB_PN or WEB_PVR\n"

		if got.status != cli.ExitFound || got.stdout != want || got.stderr != "" || len(got.ran) != 0 {
			t.Errorf("record %q: %+v", record, got)
		}
	}
}

func TestAMajorUpgradeCannotSkipToAnOversizedVersion(t *testing.T) {
	t.Parallel()

	const newest = "999999999999999999999.0"

	last := strconv.Itoa(math.MaxInt)

	steps, blocked := webapps.Path(last+".0", []string{last + ".1", newest}, webapps.StepMajor)
	if !slices.Equal(steps, []string{last + ".1"}) || blocked != newest || webapps.NextMajor(last) != 0 {
		t.Errorf("last major: steps %v, blocked %q, next %d", steps, blocked, webapps.NextMajor(last))
	}

	for _, current := range []string{"30.0", last + ".0", "999999999999999999999.0_rc1"} {
		dir := t.TempDir()
		vdbtest.File(t, dir, webapps.DatabaseDir+"/nextcloud/"+current+"/installs", "1 0 0 "+cloudDir+"\n")
		vdbtest.File(t, dir, cloudDir+"/.webapp", webappFile("nextcloud", current))
		vdbtest.File(t, dir, cloudDir+"/config/config.php", "<?php\n")
		vdbtest.Dir(t, dir, webapps.SharedDir+"/nextcloud/"+newest)

		exec := &fakeExecutor{status: nil, running: nil, ran: nil}
		got := runFixture(t.Context(), t, dir, exec, "nextcloud")
		want := "\nheld: nextcloud " + current + " in " + cloudDir + ": " + newest + " is installed, but " +
			"nextcloud upgrades one major version at a time; install 31 first: " +
			"emerge --oneshot '=www-apps/nextcloud-31*'\n"

		if current != "30.0" {
			want = "\nheld: nextcloud " + current + " in " + cloudDir + ": cannot determine the next major version\n"
		}

		if got.status != cli.ExitFound || got.stdout != want || got.stderr != "" || len(got.ran) != 0 {
			t.Errorf("version %s: %+v", current, got)
		}
	}
}

// The .webapp of a copy cannot be read, as on a share that keeps root out: the copy is there, and may wait for an
// upgrade. It is no record to prune, and the run did not look at everything.
func TestACopyThatCannotBeReadIsNotStale(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	dir := fixture(t)

	err := os.Chmod(filepath.Join(dir, mailDir, ".webapp"), 0)
	if err != nil {
		t.Fatal(err)
	}

	exec := &fakeExecutor{status: nil, running: nil, ran: nil}
	got := runFixture(t.Context(), t, dir, exec, "roundcube")

	if got.status != cli.ExitFound || len(got.ran) != 0 || strings.Contains(got.stdout, "stale") ||
		!strings.Contains(got.stdout, "failed: roundcube 1.6.14 in "+mailDir+": ") ||
		!strings.Contains(got.stdout, "permission denied") {
		t.Errorf("status %d, ran %v, output:\n%s", got.status, got.ran, got.stdout)
	}
}
