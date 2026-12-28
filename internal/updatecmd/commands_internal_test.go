package updatecmd

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

const (
	hookFn = "hook"
	// hooked sets every hook of glus.yml to the fake program hook, with the hook's place as its argument.
	hooked = `hooks:
  before_sync: hook before-sync
  after_sync: hook after-sync
  before_compile: hook before-compile
  after_compile: hook after-compile
`
	syncCall = "emaint -a sync"
)

// commandFixture is a fixture whose runs are those of command, with the fake program hook.
func commandFixture(t *testing.T, command, conf string) *fixture {
	t.Helper()

	fix := newFixture(t, conf)
	fix.command = command
	fix.fake(t, hookFn)

	return fix
}

// allCalls are the calls of the programs that the steps of the commands run, in order.
func allCalls(t *testing.T, fix *fixture) string {
	t.Helper()

	return strings.Join(
		fix.calls(t, "emaint", emergeFn, hookFn, etcUpdateFn, glusFn), "\n",
	)
}

// runDirs are the log directories of the fixture's runs whose names start with prefix, oldest first.
func runDirs(t *testing.T, fix *fixture, prefix string) []string {
	t.Helper()

	dirs, err := filepath.Glob(filepath.Join(fix.dir, "logs", prefix+"2*"))
	if err != nil {
		t.Fatal(err)
	}

	slices.SortFunc(dirs, func(one, other string) int {
		first, errFirst := os.Stat(one)
		second, errSecond := os.Stat(other)

		if errFirst != nil || errSecond != nil {
			t.Fatal(errFirst, errSecond)
		}

		return first.ModTime().Compare(second.ModTime())
	})

	return dirs
}

func TestEachCommandRunsItsPartOfTheUpdate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		command    string
		args       []string
		want, lack []string
	}{
		{
			command: syncCommand, args: nil,
			want: []string{"hook before-sync\n" + syncCall + "\nhook after-sync"},
			lack: []string{"hook before-compile", emergeFn, ecleanCall, revdepCall},
		},
		{
			command: cleanCommand, args: nil,
			want: []string{"emerge --ask=n --color n --pretend --depclean\n" + cleanDistfiles},
			lack: []string{hookFn, "@preserved-rebuild", syncCall, cleanPackages},
		},
		{
			command: maintainCommand, args: []string{"--qcheck"},
			want: []string{
				"hook before-compile\netc-update --automode -5 /etc/portage\n" + webappsCall +
					"\nemerge -v --keep-going --ask=n --color n @preserved-rebuild\n" + perlCall +
					" -- -v --fail-clean=y --ask=n --color n\n" + revdepCall + " -- -v --fail-clean y --ask=n --color n\n" + glusFn +
					" qcheck\nhook after-compile\nglus world --fix",
			},
			// The clean key of glus.yml is update's: glus maintain removes nothing.
			lack: []string{"hook before-sync", syncCall, "--depclean", ecleanCall, "-u portage", "emaint --fix merges"},
		},
	} {
		fix := commandFixture(t, test.command, hooked+"clean: true\n")

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), 0)

		calls := allCalls(t, fix)
		assertContains(t, calls, test.want...)
		assertLacks(t, calls, test.lack...)
	}
}

func TestCleanRemovesBinaryPackagesOnlyWhereTheHostUsesThem(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, cleanCommand, "")
	withPackages(t, fix, true)

	assertStatus(t, fix.run(t, colorOff, quietFlag, pretendFlag, "--binary", auto), 0)
	assertContains(t, allCalls(t, fix),
		"emerge --ask=n --color n --pretend --depclean\n"+ecleanCall+" -p packages\n"+ecleanCall+" -p distfiles")
}

func TestCleanRemovesTheBuildDependenciesWhenAsked(t *testing.T) {
	t.Parallel()

	// A host that installs binary packages needs no build tools.
	fix := commandFixture(t, cleanCommand, "")

	assertStatus(t, fix.run(t, colorOff, quietFlag, "--with-bdeps=n"), 0)
	assertContains(t, allCalls(t, fix), "emerge --ask=n --color n --with-bdeps=n --pretend --depclean\n")
}

func TestSyncFollowsGlusSync(t *testing.T) {
	t.Parallel()

	// A host that does not sync its tree skips the sync, unless -S asks for it.
	fix := commandFixture(t, syncCommand, "sync: false\n")

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)
	assertLacks(t, allCalls(t, fix), syncCall)

	dirs := runDirs(t, fix, "sync-")
	if len(dirs) != 1 {
		t.Fatalf("want one run of glus sync, got %v", dirs)
	}

	assertContains(t, fix.read(t, filepath.Join(strings.TrimPrefix(dirs[0], fix.dir+"/"), summaryTx)),
		"skipped: Sync portage (Disabled or pretend mode)")

	assertStatus(t, fix.run(t, colorOff, quietFlag, "-S"), 0)
	assertContains(t, allCalls(t, fix), syncCall)
}

func TestGlusYmlSetsOnlyWhatACommandTakes(t *testing.T) {
	t.Parallel()

	// glus sync takes neither --fetch nor --pretend, and glus clean no --fetch: they run, and ping their checks.
	for _, test := range []struct{ command, set string }{
		{syncCommand, "fetch: true"}, {syncCommand, "pretend: true"}, {cleanCommand, "fetch: true"},
	} {
		fix := commandFixture(t, test.command, test.set+"\nsync: true\nhealthchecks:\n  "+test.command+": "+
			pingURL+"\n")

		assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

		if len(fix.pings()) != 2 || test.command == syncCommand && !strings.Contains(allCalls(t, fix), syncCall) {
			t.Errorf("glus %s with %s: pings %q, calls:\n%s", test.command, test.set, fix.pings(), allCalls(t, fix))
		}
	}
}

func TestCommandsRefuseTheOptionsThatDoNotApply(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ command, option string }{
		{syncCommand, worldFlag},
		{syncCommand, pretendFlag},
		{cleanCommand, "--system"},
		{cleanCommand, "--qcheck"},
		{maintainCommand, "--clean"},
		{maintainCommand, "--with-bdeps"},
		{maintainCommand, fetchFlag},
		{maintainCommand, "-S"},
	} {
		fix := commandFixture(t, test.command, "")

		got := fix.run(t, test.option)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, "Illegal option "+test.option, "Try 'glus "+test.command+" --help'")

		if fix.exists("calls") {
			t.Errorf("glus %s %s ran: %s", test.command, test.option, fix.read(t, "calls"))
		}
	}
}

func TestCommandsCheckOnlyTheHooksTheyRun(t *testing.T) {
	t.Parallel()

	broken := "hooks:\n  before_sync: no-such-sync\n  after_compile: no-such-compile\n"

	for _, test := range []struct {
		command, want, lack string
		status              int
	}{
		{syncCommand, "Invalid GLUS_BEFORE_SYNC", "GLUS_AFTER_COMPILE", cli.ExitUsage},
		{maintainCommand, "Invalid GLUS_AFTER_COMPILE", "GLUS_BEFORE_SYNC", cli.ExitUsage},
		{cleanCommand, "", "Invalid", 0},
	} {
		fix := commandFixture(t, test.command, broken)

		got := fix.run(t, colorOff, quietFlag)
		assertStatus(t, got, test.status)
		assertContains(t, got.stderr, test.want)
		assertLacks(t, got.stderr, test.lack)
	}
}

func TestEachCommandKeepsItsOwnLogsAndNamesItself(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, updateCommand,
		"log_rotations: 1\nemail: admin@example.com\nnotify: always\n")
	// The fakes have no grep: the shell picks the subjects out.
	fix.behave(t, sendmailFn,
		`while IFS= read -r line; do case $line in "Subject: "*) echo "$line" >>"$FAKES/subjects";; esac; done`)

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)

	// The syncs rotate among themselves: the run of update stays.
	fix.command = syncCommand
	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)
	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	for prefix, title := range map[string]string{"run-": "GLUS on ", "sync-": "GLUS sync on "} {
		dirs := runDirs(t, fix, prefix)
		if len(dirs) != 1 {
			t.Fatalf("want one run named %s*, got %v", prefix, dirs)
		}

		text := fix.read(t, filepath.Join(strings.TrimPrefix(dirs[0], fix.dir+"/"), summaryTx))
		if !strings.HasPrefix(text, title) {
			t.Errorf("summary of %s* does not start with %q:\n%s", prefix, title, text)
		}
	}

	subjects := strings.Split(strings.TrimSuffix(fix.read(t, "subjects"), "\n"), "\n")
	if len(subjects) != 3 {
		t.Fatalf("want three mails, got %q", subjects)
	}

	assertContains(t, subjects[0], "Subject: GLUS result on ")
	assertContains(t, subjects[2], "Subject: GLUS sync result on ")
}

func TestEachCommandDescribesTheOptionsItTakes(t *testing.T) {
	t.Parallel()

	for _, command := range []string{syncCommand, cleanCommand, maintainCommand, clientsCommand} {
		set := newSettings(map[string]string{beforeSync: "/before", afterCompile: "/after", clientPrepare: "/prepare"})
		set.restrict(command)

		help := set.help("/etc/portage/glus.yml")
		assertContains(t, help, "Usage: glus "+command+" ", "     -h, --help\n",
			"    Configuration file: /etc/portage/glus.yml\n")
		assertLacks(t, help, worldFlag, "--packages-only", "--rebuild", "--fetch-attempts")

		if word := regexp.MustCompile(`[^$]\{\w+\}`).FindString(help); word != "" {
			t.Errorf("the help of glus %s keeps %s:\n%s", command, word, help)
		}

		for name := range set.options() {
			negated := strings.Replace(name, "--no-", "--[no-]", 1)
			if !strings.Contains(help, name) && !strings.Contains(help, negated) &&
				!strings.Contains(help, strings.Replace(name, "--", "--[no-]", 1)) {
				t.Errorf("the help of glus %s does not describe %s:\n%s", command, name, help)
			}
		}

		for _, hook := range append([]string{beforeSync, afterSync, beforeCompile, afterCompile}, clientHooks()...) {
			if slices.Contains(set.hooks(), hook) != strings.Contains(help, hook+":") {
				t.Errorf("the help of glus %s and its hooks disagree on %s:\n%s", command, hook, help)
			}
		}
	}
}

// TestReadmeTellsTheHelpOfUpdate checks that the block of the README is what glus update --help tells by default.
func TestReadmeTellsTheHelpOfUpdate(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}

	_, block, _ := strings.Cut(string(readme), "\n## Help\n\n```text\n")
	block, _, _ = strings.Cut(block, "```\n")

	_, options, _ := strings.Cut(newSettings(nil).help("/etc/portage/glus.yml"), "and check that it is correct.\n\n")
	if block != options {
		t.Errorf("the block under Help of README.md is not the help of glus update, which is:\n%s", options)
	}
}
