package updatecmd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

// parsed is what a command line set, as the words that glus.sh held.
func parsed(t *testing.T, vars map[string]string, args ...string) (*settings, error) {
	t.Helper()

	set := newSettings(vars)
	err := set.parse(args)

	return set, err
}

func TestParseReadsOptionsAsGlusShDoes(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		check func(*settings) string
		want  string
		args  []string
	}{
		{func(s *settings) string { return s.color }, no, []string{"-xfalse"}},
		{func(s *settings) string { return s.color }, auto, []string{"-x", auto}},
		{func(s *settings) string { return s.color }, auto, []string{"--color=auto"}},
		{func(s *settings) string { return s.email }, "mail", []string{"-email"}},
		{func(s *settings) string { return s.exclude }, "a/b  c/d", []string{"--exclude=a/b  c/d"}},
		{func(s *settings) string { return s.sync + s.quiet + s.clean }, yes + yes + yes, []string{"-SqC"}},
		{func(s *settings) string { return s.sync }, no, []string{"--sync", "--no-sync"}},
		{func(s *settings) string { return s.mount }, no, []string{noMountFlag}},
		{func(s *settings) string { return s.mount }, auto, []string{noMountFlag, "--mount"}},
		{func(s *settings) string { return s.binary }, no, []string{"-b", "only", "--no-binary"}},
		{func(s *settings) string { return s.slackWebhook }, "", []string{"--slack-webhook", webhook, "--no-slack"}},
		{func(s *settings) string { return s.world }, no, []string{"--", worldFlag, "--bogus"}},
		{func(s *settings) string { return s.debug + s.quiet }, yes + no, []string{"-q", "--plan"}},
		{func(s *settings) string { return s.packages }, "e/f", []string{packagesOnlyFlag, "a/b c/d", "-p", "e/f"}},
	} {
		set, err := parsed(t, nil, test.args...)
		if err != nil {
			t.Fatalf("%q: %v", test.args, err)
		}

		if got := test.check(set); got != test.want {
			t.Errorf("%q: got %q, want %q", test.args, got, test.want)
		}
	}
}

func TestPackagesOnlyStaysSet(t *testing.T) {
	t.Parallel()

	set, err := parsed(t, nil, packagesOnlyFlag, "a/b", "-p", "c/d")
	if err != nil {
		t.Fatal(err)
	}

	if !set.packagesOnly || set.packages != "c/d" {
		t.Fatalf("got %v, %q", set.packagesOnly, set.packages)
	}
}

func TestParseRejectsWhatGlusShRejects(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]string{
		"-z": "Illegal option -z", "--foo": "Illegal option --foo", "foo": "Illegal option foo",
		"--foo=bar": "Illegal option --foo", "-a=b": "Illegal option -a", "": "Illegal option ",
		"-e": "No argument for -e option", "-e -x": "Non a valid argument for -e option",
		"-efoo": "Non a valid argument for -e option", packagesOnlyFlag: "No argument for --packages-only option",
		"--color=-x": "Non a valid argument for --color option", "--sync=x": "Illegal option x",
	} {
		_, err := parsed(t, nil, strings.Split(args, " ")...)

		var usage usageError
		if !errors.As(err, &usage) || usage.text != want {
			t.Errorf("%q: got %v, want %q", args, err, want)
		}
	}
}

func TestHelpAndVersionStopTheParse(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]error{
		"-q -h --bogus": errHelp, "--help": errHelp, "-v --bogus": errVersion, "--version": errVersion,
	} {
		_, err := parsed(t, nil, strings.Split(args, " ")...)
		if !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", args, err, want)
		}
	}
}

func TestDefaultsComeFromTheEnvironmentAndGlusConf(t *testing.T) {
	t.Parallel()

	set := newSettings(map[string]string{syncVariable: "", "GLUS_LOG_DIR": "", "GLUS_NOTIFY": never})
	if set.sync != "" || set.logDir != "/var/log/glus" || set.notify != never || set.check != yes {
		t.Fatalf("got sync %q, log dir %q, notify %q, check %q", set.sync, set.logDir, set.notify, set.check)
	}
}

func TestSettingsAddToTheEmergeOptionsAsTheShellDid(t *testing.T) {
	t.Parallel()

	const opts = "${EMERGE_OPTS:+${EMERGE_OPTS} }--usepkg=n --getbinpkg=n"

	for _, legacy := range []bool{false, true} {
		for env, want := range map[string]string{
			"":   " --color n --usepkg=n --getbinpkg=n @preserved-rebuild",
			"-v": " --color n -v --usepkg=n --getbinpkg=n @preserved-rebuild",
		} {
			fix := newFixture(t, "environment:\n  EMERGE_OPTS: '"+opts+"'\n")
			if legacy {
				fix.legacy(t, `EMERGE_OPTS="`+opts+`"`+"\n")
			}

			if env != "" {
				fix.setenv("EMERGE_OPTS", env)
			}

			got := fix.run(t, planFlag, colorOff, noSec)
			assertStatus(t, got, 0)
			assertContains(t, got.stdout, want)
			assertLacks(t, got.stdout, "}")

			if deprecated := strings.Contains(got.stderr, "glus.conf is deprecated"); deprecated != legacy {
				t.Errorf("legacy %v: stderr %q", legacy, got.stderr)
			}
		}
	}

	// What the file cannot expand stops the run instead of reaching emerge.
	fix := newFixture(t, "environment:\n  EMERGE_OPTS: ${EMERGE_OPTS#-}\n")

	got := fix.run(t, planFlag, colorOff, noSec)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus.yml:2: ", "unsupported expansion of EMERGE_OPTS")

	fix.legacy(t, `EMERGE_OPTS="${EMERGE_OPTS#-}"`+"\n")

	got = fix.run(t, planFlag, colorOff, noSec)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "glus.conf: ", "unsupported expansion of EMERGE_OPTS")
}

func TestValidateReportsEveryProblemInGlusShOrder(t *testing.T) {
	t.Parallel()

	set, err := parsed(t, map[string]string{
		syncVariable: "maybe", "GLUS_MOUNT": yes, "GLUS_FETCH": "yes", "GLUS_EMAIL": "nobody",
		"GLUS_LOG_DIR": "relative", afterSync: "echo a; rm", beforeCompile: `echo "a`, afterCompile: "no-such-xyz",
	}, packagesOnlyFlag, " ", "--system", "-b", "always", "--log-rotations", "100001", "--fetch-attempts", "0",
		"--log-retention-days", "01", "--slack-webhook", "https://example.com/"+secret, "--min-free-gb", "2G")
	if err != nil {
		t.Fatal(err)
	}

	got := set.validate(func(name string) bool { return name == "echo" })
	want := []string{
		"Invalid GLUS_SYNC: maybe. Expected one of: true|false|auto.",
		"Invalid GLUS_MOUNT: true. Expected one of: auto|false.",
		"Invalid GLUS_FETCH: yes. Expected true or false.",
		"--packages-only requires at least one package",
		"--packages-only cannot be combined with --system, --world or --full",
		"Invalid GLUS_BINARY: always. Expected one of: false|true|only|auto|autoonly.",
		"Invalid GLUS_EMAIL: nobody. Expected an email address.",
		"Invalid GLUS_LOG_RETENTION_DAYS: expected an integer from 0 to 36500",
		"Invalid GLUS_LOG_ROTATIONS: expected an integer from 0 to 100000",
		"Invalid GLUS_FETCH_ATTEMPTS: expected an integer from 1 to 100",
		"Invalid GLUS_MIN_FREE_GB: expected an integer from 0 to 1000000",
		"GLUS_LOG_DIR must be an absolute path without control whitespace",
		"Invalid Slack incoming webhook URL (value hidden)",
		"Invalid GLUS_AFTER_SYNC: shell operators are not supported. Use a wrapper script instead.",
		`Invalid GLUS_BEFORE_COMPILE: unbalanced quotes or unparseable value: echo "a`,
		"Invalid GLUS_AFTER_COMPILE: command not found: no-such-xyz",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestValidateTakesTheLargestMinimumFreeSpace(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]int{"1000000": 1000000, "1000001": 0, "10000000": 0} {
		set, err := parsed(t, nil, "--min-free-gb", value)
		if err != nil {
			t.Fatal(err)
		}

		problems := set.validate(func(string) bool { return true })
		if set.minFreeGB != want || (len(problems) == 0) != (want != 0) {
			t.Errorf("%s: got %d and %q", value, set.minFreeGB, problems)
		}
	}
}

func TestValidateFillsInTheNumbers(t *testing.T) {
	t.Parallel()

	set, err := parsed(t, nil, "--log-rotations", "0", "--fetch-attempts", "100", "--cancel-grace=300",
		"--fetch-delay", "86400", "--log-retention-days", "36500", "--email", "a.b@example.org", "--min-free-gb", "0")
	if err != nil {
		t.Fatal(err)
	}

	problems := set.validate(func(string) bool { return true })
	if len(problems) > 0 || set.rotations != 0 || set.attempts != 100 || set.grace != 300 || set.delay != 86400 ||
		set.retention != 36500 || set.minFreeGB != 0 {
		t.Fatalf("got %q and %+v", problems, set)
	}
}

func TestHelpShowsTheCurrentValues(t *testing.T) {
	t.Parallel()

	set, err := parsed(t, map[string]string{afterCompile: "/hook"}, "--color", "false", "-e", "x/y")
	if err != nil {
		t.Fatal(err)
	}

	assertContains(t, set.help("/etc/portage/glus.yml"), "Usage: glus update ", `(default: "x/y")`,
		"Colorize the output.\n        (default: false)", `GLUS_AFTER_COMPILE: "/hook"`,
		"Configuration file: /etc/portage/glus.yml")
}

// FuzzParseOptions checks that any command line ends in settings or in one of the errors that glus.sh reported, and
// that the settings it leaves can be validated.
func FuzzParseOptions(f *testing.F) {
	for _, seed := range []string{
		"-SqC", "--color=auto\x00-xfalse", "-e\x00x/y", "--packages-only\x00a b\x00--\x00z", "-email", "--=x", "-a=b",
		"--log-rotations\x0012\x00--plan",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, line string) {
		set := newSettings(nil)

		err := set.parse(strings.Split(line, "\x00"))

		var usage usageError
		if err != nil && !errors.As(err, &usage) && !errors.Is(err, errHelp) && !errors.Is(err, errVersion) {
			t.Fatalf("%q: %v", line, err)
		}

		if err == nil {
			set.validate(func(string) bool { return false })
		}
	})
}
