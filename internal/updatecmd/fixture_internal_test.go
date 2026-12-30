package updatecmd

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"

	"github.com/inode64/glus/distro"
)

// fakeScript is every fake program of the tests: it records its call and runs what the test wrote for its name.
// Tests write those behaviors, which the fake only reads, and never an executable: a file written while another
// test forks may not run (ETXTBSY). TestMain writes the one executable before any test starts.
const fakeScript = `#!/bin/bash
name=${0##*/}
printf '%s\n' "$name${*:+ $*}" >>"$FAKES/calls"
if [ -f "$FAKES/$name.sh" ]; then
	. "$FAKES/$name.sh"
fi
exit 0
`

const (
	webhook          = "https://hooks.slack.com/services/T0/B0/TESTSECRET"
	secret           = "TESTSECRET"
	quietFlag        = "--quiet"
	colorOff         = "--color=false"
	noSync           = "--no-sync"
	noSec            = "--no-security"
	planFlag         = "--plan"
	pretendFlag      = "--pretend"
	fetchFlag        = "--fetch"
	packagesOnlyFlag = "--packages-only"
	noMountFlag      = "--no-mount"
	emergeFn         = "emerge"
	mountFn          = "mount"
	umountFn         = "umount"
	bashFn           = "bash"
	revdepFn         = "revdep-rebuild"
	revdepCall       = glusFn + " revdep"
	envUpdateFn      = "env-update"
	perlCall         = glusFn + " perl-cleaner"
	glusFn           = "glus"
	etcUpdateFn      = "etc-update"
	summaryTx        = "summary.txt"
	ecleanCall       = glusFn + " eclean"
	sendmailFn       = "sendmail"
	worldFlag        = "--world"
	sshdFn           = "sshd"
	aptGetFn         = "apt-get"
	dpkgFn           = "dpkg"
	aptConfigFn      = "apt-config"
)

// fakeDir holds fakeScript, for the tests of this process.
func fakeDir() string {
	return filepath.Join(os.TempDir(), "glus-update-test-"+strconv.Itoa(os.Getpid()))
}

func fakeProgram() string {
	return filepath.Join(fakeDir(), "fake")
}

// fakeNames are the programs that every test fakes.
func fakeNames() []string {
	return []string{
		"emaint", "portageq", mountFn, umountFn, etcUpdateFn,
		"binutils-config", "gcc-config", envUpdateFn, "systemctl", sendmailFn, glusFn, aptGetFn, dpkgFn,
		aptConfigFn,
	}
}

func TestMain(m *testing.M) {
	os.Exit(testMain(m))
}

func testMain(m *testing.M) int {
	err := os.Mkdir(fakeDir(), 0o700)
	if err != nil {
		return setupFailed(err)
	}

	defer func() {
		removeErr := os.RemoveAll(fakeDir())
		if removeErr != nil {
			setupFailed(removeErr)
		}
	}()

	err = os.WriteFile(fakeProgram(), []byte(fakeScript), 0o700) //nolint:gosec // The fake must run.
	if err != nil {
		return setupFailed(err)
	}

	return m.Run()
}

// setupFailed reports a failure to prepare or clean up the tests, and returns the status of the test binary.
func setupFailed(err error) int {
	_, printErr := fmt.Fprintln(os.Stderr, err)
	if printErr != nil {
		return 1
	}

	return 1
}

// fixture is a system of fakes for one test: its own PATH, glus.yml, logs and Slack. Its runs are those of
// command, update unless the test sets another.
type fixture struct {
	sys     *system
	slack   *slackServer
	dir     string
	command string
	env     []string
}

// fakeSystem names the fakes in bin and the files of dir as the programs and files that a run uses by path.
func fakeSystem(dir, bin string, client *http.Client) *system {
	return &system{
		client:         client,
		pythonExec:     filepath.Join(dir, "python-exec"),
		etcUpdate:      filepath.Join(bin, etcUpdateFn),
		binutilsConfig: filepath.Join(bin, "binutils-config"),
		gccConfig:      filepath.Join(bin, "gcc-config"),
		envUpdate:      filepath.Join(bin, envUpdateFn),
		sendmail:       filepath.Join(bin, sendmailFn),
		profile:        filepath.Join(dir, "profile"),
		cryptHeader:    filepath.Join(dir, "crypt.h"),
		systemd:        filepath.Join(dir, "no-systemd"),
		lockDir:        filepath.Join(dir, "no-lock-dir"),
		glus:           filepath.Join(bin, glusFn),
		root: filepath.Join(
			dir,
			"no-root",
		),
		sshd:      filepath.Join(bin, sshdFn),
		mountInfo: filepath.Join(dir, "mountinfo"),
		release:   distro.Parse(""),
		aptGet:    filepath.Join(bin, aptGetFn),
		dpkg:      filepath.Join(bin, dpkgFn),
		aptConfig: filepath.Join(bin, aptConfigFn),
		owner:     fileOwner,
		show:      nil,
		// No file has capabilities but those that a test gives.
		capability: func(string) ([]byte, error) { return nil, nil },
		// The builds have room, whatever the disk of the tests has.
		freeSpace: func(string) (float64, error) { return 1 << 40, nil },
		mailLimit: 2 * time.Second,
	}
}

func newFixture(t *testing.T, conf string) *fixture {
	t.Helper()

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	slack := &slackServer{mu: sync.Mutex{}, bodies: nil, reply: slackReply, status: http.StatusOK}
	client := new(http.Client)
	client.Transport = slack
	fix := &fixture{
		sys:   fakeSystem(dir, bin, client),
		slack: slack, dir: dir, command: updateCommand,
		env: []string{
			"PATH=" + bin, "FAKES=" + dir, "HOME=" + dir, "ETCDIR=" + filepath.Join(dir, "etc"),
			"GLUS_LOG_DIR=" + filepath.Join(dir, "logs"), "GLUS_LOCK_FILE=" + filepath.Join(dir, "lock"),
			"GLUS_FETCH_DELAY=0", "GLUS_CANCEL_GRACE=1",
		},
	}

	fix.write(t, "etc/portage/"+confFile, conf)
	fix.write(t, "crypt.h", "")
	fix.write(t, "profile", "export GLUS_TEST_PROFILE=loaded\n")
	fix.write(t, "mountinfo", rootTable)
	fix.write(t, "no-root/etc/fstab", "")
	fix.link(t, "python-exec/python3.13/emerge", fakeProgram())

	// The runs need a shell and env, and the fakes cat, chmod and sleep.
	for _, name := range []string{bashFn, envProgram, "cat", "chmod", "sleep"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}

		fix.link(t, "bin/"+name, path)
	}

	for _, name := range fakeNames() {
		fix.fake(t, name)
	}

	fix.behave(t, emergeFn, `printf 'Fake emerge: %s\n' "$*"; exit "${MOCK_EXIT:-0}"`)
	fix.behave(t, "emaint", `printf 'Fake emaint: %s\n' "$*"`)
	fix.write(t, "no-root/etc/portage/make.conf", "EMERGE_DEFAULT_OPTS=\"--defaults\"\n")
	fix.behave(t, mountFn, `printf '40 1 0:42 / %s rw - nfs share rw\n' "$1" >>"$FAKES/mountinfo"`)

	return fix
}

// legacy replaces glus.yml with a glus.conf that holds conf.
func (f *fixture) legacy(t *testing.T, conf string) {
	t.Helper()

	err := os.Remove(filepath.Join(f.dir, "etc", "portage", confFile))
	if err != nil {
		t.Fatal(err)
	}

	f.write(t, "etc/portage/"+legacyConfFile, conf)
}

// fake adds a fake program to the PATH of the run, beside those of every test.
func (f *fixture) fake(t *testing.T, name string) {
	t.Helper()
	f.link(t, "bin/"+name, fakeProgram())
}

// behave sets what the fake program name does, as bash code that runs with its arguments. The fake exits with 0
// unless the code exits.
func (f *fixture) behave(t *testing.T, name, code string) {
	t.Helper()
	f.write(t, name+".sh", code+"\n")
}

func (f *fixture) setenv(name, value string) {
	f.env = setenv(f.env, name, value)
}

func (f *fixture) write(t *testing.T, name, content string) {
	t.Helper()

	path := filepath.Join(f.dir, name)

	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}

	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) link(t *testing.T, name, target string) {
	t.Helper()

	path := filepath.Join(f.dir, name)

	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.Symlink(target, path)
	}

	if err != nil {
		t.Fatal(err)
	}
}

// outcome is how a run ended and what it wrote.
type outcome struct {
	stdout, stderr string
	status         int
}

func (f *fixture) run(t *testing.T, args ...string) outcome {
	t.Helper()

	return f.runWith(t, nil, args...)
}

const rootTable = "1 0 8:1 / / rw - ext4 root rw\n"

func (f *fixture) shares(t *testing.T, targets ...string) {
	t.Helper()

	rows := make([]string, 0, len(targets))
	for _, target := range targets {
		rows = append(rows, "share "+target+" nfs noauto\n")
	}

	vdbtest.File(t, f.sys.root, lostfiles.FstabFile, strings.Join(rows, ""))
}

func (f *fixture) runWith(t *testing.T, signals chan os.Signal, args ...string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	if f.sys.root != "/" && f.sys.root != "" {
		_, err := os.Stat(filepath.Join(f.sys.root, lostfiles.FstabFile))
		if os.IsNotExist(err) {
			f.shares(t)
		}
	}

	status := run(t.Context(), f.command, args, f.env, &stdout, &stderr, signals, f.sys)

	return outcome{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

// calls are the calls of the fake programs named, in order, as "name arguments".
func (f *fixture) calls(t *testing.T, names ...string) []string {
	t.Helper()

	var found []string

	for line := range strings.Lines(f.read(t, "calls")) {
		call := strings.TrimSuffix(line, "\n")
		if name, _, _ := strings.Cut(call, " "); slices.Contains(names, name) {
			found = append(found, call)
		}
	}

	return found
}

// read is the content of a file of the fixture, empty when it does not exist.
func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(f.dir, name)) //nolint:gosec // A file of the test's directory.
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return string(content)
}

func (f *fixture) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(f.dir, name))

	return err == nil
}

// runDir is the log directory of the only run.
func (f *fixture) runDir(t *testing.T) string {
	t.Helper()

	runs, err := filepath.Glob(filepath.Join(f.dir, "logs", "run-2*"))
	if err != nil || len(runs) != 1 {
		t.Fatalf("want one run, got %v (%v)", runs, err)
	}

	return strings.TrimPrefix(runs[0], f.dir+"/")
}

// runFile is the content of a file of the only run's logs.
func (f *fixture) runFile(t *testing.T, name string) string {
	t.Helper()

	return f.read(t, filepath.Join(f.runDir(t), name))
}

// runFiles are the files of the only run's logs that match pattern.
func (f *fixture) runFiles(t *testing.T, pattern string) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(f.dir, f.runDir(t), pattern))
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// slackServer answers the webhook in place of Slack and keeps what it got.
type slackServer struct {
	reply  string
	bodies []string
	mu     sync.Mutex
	status int
}

func (s *slackServer) RoundTrip(request *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, fmt.Errorf("read the request: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.bodies = append(s.bodies, request.URL.String()+"\n"+string(body))

	response := new(http.Response)
	response.StatusCode, response.Body, response.Request = s.status, io.NopCloser(strings.NewReader(s.reply)), request

	return response, nil
}

func (s *slackServer) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.bodies)
}

func assertContains(t *testing.T, text string, parts ...string) {
	t.Helper()

	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in:\n%s", part, text)
		}
	}
}

func assertLacks(t *testing.T, text string, parts ...string) {
	t.Helper()

	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("unexpected %q in:\n%s", part, text)
		}
	}
}

func assertStatus(t *testing.T, got outcome, want int) {
	t.Helper()

	if got.status != want {
		t.Fatalf("status %d, want %d\nstdout:\n%s\nstderr:\n%s", got.status, want, got.stdout, got.stderr)
	}
}

// counted is count when condition holds, else 0: what a test expects to have happened.
func counted(condition bool, count int) int {
	if condition {
		return count
	}

	return 0
}
