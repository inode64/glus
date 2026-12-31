package historycmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	dateOrderUsage = "glus history: the end date must be after"
	dateUsage      = "glus history: use one or two nonempty --date"
	rootFlag       = "--root"
	jsonFlag       = "--json"
	sinceFlag      = "--since"
	untilFlag      = "--until"
	lastFlag       = "--last"
	timesFlag      = "--time"
	logFile        = "/var/log/emerge.log"
	// The actions of the log, as the text tells them.
	fooFirst = "Tue Nov 14 22:15:10 2023 (1/2) 45 app-misc/foo 1 -> 2\n"
	bar      = "Tue Nov 14 22:15:55 2023 (2/2) 3600 app-misc/bar - -> 2\n"
	qux      = "Thu Nov 16 22:13:25 2023 (-/-) 2 app-misc/qux 3 -> delete\n"
	fooLast  = "Fri Nov 17 22:13:30 2023 (1/1) 30 app-misc/foo 2 -> 2\n"
)

// log merges foo, replacing foo-1, and bar on 2023-11-14 from 22:15 UTC, and unmerges qux on 2023-11-16.
const log = `1700000100: Started emerge on: Nov 14, 2023 22:15:00
1700000100:  *** emerge --update world
1700000110:  >>> emerge (1 of 2) app-misc/foo-2 to /
1700000150:  >>> AUTOCLEAN: app-misc/foo:0
1700000150:  === Unmerging... (app-misc/foo-1)
1700000152:  >>> unmerge success: app-misc/foo-1
1700000155:  ::: completed emerge (1 of 2) app-misc/foo-2 to /
1700000155:  >>> emerge (2 of 2) app-misc/bar-2 to /
1700003755:  ::: completed emerge (2 of 2) app-misc/bar-2 to /
1700003756:  *** terminating.
1700172800: Started emerge on: Nov 16, 2023 22:13:20
1700172800:  *** emerge --depclean app-misc/qux
1700172805: === Unmerging... (app-misc/qux-3)
1700172807:  >>> unmerge success: app-misc/qux-3
1700259200: Started emerge on: Nov 17, 2023 22:13:20
1700259200:  *** emerge --update app-misc/foo
1700259210:  >>> emerge (1 of 1) app-misc/foo-2 to /
1700259237:  === Unmerging... (app-misc/foo-2)
1700259239:  >>> unmerge success: app-misc/foo-2
1700259240:  ::: completed emerge (1 of 1) app-misc/foo-2 to /
`

// now is a day after the last run.
func now() time.Time {
	return time.Date(2023, 11, 18, 22, 13, 20, 0, time.UTC)
}

func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(logFile, log)

	return tree
}

func runAt(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runOn(t, host{now: now(), stdin: strings.NewReader(""), proc: t.TempDir(), privileged: true}, args...)
}

func runOn(t *testing.T, sys host, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), args, sys, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestHistory(t *testing.T) {
	t.Parallel()

	dir := system(t).Dir

	for _, test := range []struct {
		want string
		args []string
	}{
		{args: nil, want: fooFirst + bar + qux + fooLast},
		{args: []string{dateFlag, "3 days ago"}, want: qux + fooLast},
		{args: []string{"--date=2023-11-15", "--date=2023-11-17"}, want: qux},
		{args: []string{dateFlag, "yesterday"}, want: fooLast},
		{args: []string{dateFlag, todayDate}, want: ""},
		{args: []string{dateFlag, "2023-11-14T22:15:10", dateFlag, "2023-11-14T22:15:55", fooName}, want: fooFirst},
		{
			args: []string{"--autoclean", untilFlag, "2023-11-14T22:15:55"},
			want: "Tue Nov 14 22:15:50 2023 (-/-) 2 app-misc/foo 1 -> delete\n" + fooFirst,
		},
		{args: []string{sinceFlag, "2023-11-15", untilFlag, "2023-11-17"}, want: qux},
		{args: []string{sinceFlag, "1d"}, want: fooLast},
		{args: []string{untilFlag, "0001-01-01T00:00:00Z"}, want: ""},
		{args: []string{lastFlag}, want: fooLast},
		{args: []string{barName, "app-misc/qux"}, want: bar + qux},
		{args: []string{averageFlag}, want: "app-misc/bar: 1 merge, 1h0m0s on average, 1h0m0s the last time\n" +
			"app-misc/foo: 2 merges, 37s on average, 30s the last time\n"},
	} {
		status, stdout, stderr := runAt(t, append([]string{rootFlag, dir}, test.args...)...)
		if status != cli.ExitOK || stdout != test.want || stderr != "" {
			t.Errorf("history %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr, test.want)
		}
	}

	status, stdout, stderr := runAt(t, rootFlag, dir, fooName, "app-misc/none")
	if status != cli.ExitFound || strings.Count(stdout, "\n") != 2 ||
		stderr != "glus history: nothing merged or unmerged matches app-misc/none\n" {
		t.Fatalf("history of a package never merged = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestHistoryAsJSON(t *testing.T) {
	t.Parallel()

	dir := system(t).Dir

	status, stdout, _ := runAt(t, rootFlag, dir, jsonFlag, "--last")
	if status != cli.ExitOK || stdout != `{"actions":[{"action":"merge","package":"app-misc/foo-2",`+
		`"started":"2023-11-17T22:13:30Z","seconds":30,"binary":false}]}`+"\n" {
		t.Fatalf("history --json = %d, stdout %q", status, stdout)
	}

	status, stdout, _ = runAt(t, rootFlag, dir, jsonFlag, averageFlag, fooName)

	var got map[string][]averageReport

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitOK || err != nil || len(got["packages"]) != 1 || got["packages"][0] != (averageReport{
		Package: "app-misc/foo", LastStarted: "2023-11-17T22:13:30Z", Merges: 2, Average: 37, Last: 30,
	}) {
		t.Fatalf("history --json --average = %d, stdout %q: %v", status, stdout, err)
	}

	status, stdout, _ = runAt(t, rootFlag, dir, jsonFlag, sinceFlag, "1h")
	if status != cli.ExitOK || stdout != `{"actions":[]}`+"\n" {
		t.Fatalf("history --json of nothing = %d, stdout %q", status, stdout)
	}
}

// The time of a binary package is not a build time: its line says so, and the total leaves it out.
func TestHistoryTellsBuildTimes(t *testing.T) {
	t.Parallel()

	const (
		pip = "Sat Nov 18 02:00:10 2023 (1/1) binary 8s app-misc/pip - -> 1\n"
		// The other actions of the log, as --time tells them.
		foo  = "Tue Nov 14 22:15:10 2023 (1/2) 45s app-misc/foo 1 -> 2\n"
		long = "Tue Nov 14 22:15:55 2023 (2/2) 1h0m0s app-misc/bar - -> 2\n"
		gone = "Thu Nov 16 22:13:25 2023 (-/-) 2s app-misc/qux 3 -> delete\n"
		last = "Fri Nov 17 22:13:30 2023 (1/1) 30s app-misc/foo 2 -> 2\n"
	)

	tree := portagetest.New(t)
	tree.File(logFile, log+`1700272800:  *** emerge --usepkg app-misc/pip
1700272810:  >>> emerge (1 of 1) app-misc/pip-1 to /
1700272811:  === (1 of 1) Merging Binary (app-misc/pip-1::/var/cache/binpkgs/app-misc/pip/pip-1-1.gpkg.tar)
1700272818:  ::: completed emerge (1 of 1) app-misc/pip-1 to /
1700272819:  *** terminating.
`)

	for _, test := range []struct {
		stdout, stderr string
		args           []string
		status         int
	}{
		{
			args: []string{timesFlag}, stdout: foo + long + gone + last + pip,
			stderr: "glus history: build time: 1h1m15s\n", status: cli.ExitOK,
		},
		{args: []string{"-t", fooName}, stdout: foo + last, stderr: "glus history: build time: 1m15s\n", status: cli.ExitOK},
		// The total is of the actions told.
		{
			args: []string{"-t", limitFlag, "1"}, stdout: foo, stderr: "glus history: build time: 45s\n",
			status: cli.ExitOK,
		},
		{args: []string{"-t", "qux", "pip"}, stdout: gone + pip, stderr: "", status: cli.ExitOK},
		{
			args: []string{"-t", barName, "none"}, stdout: long,
			stderr: "glus history: nothing merged or unmerged matches none\nglus history: build time: 1h0m0s\n",
			status: cli.ExitFound,
		},
		// JSON has the seconds already.
		{
			args: []string{"-t", jsonFlag, barName}, stdout: `{"actions":[{"action":"merge","package":"app-misc/bar-2",` +
				`"started":"2023-11-14T22:15:55Z","seconds":3600,"binary":false}]}` + "\n",
			stderr: "", status: cli.ExitOK,
		},
	} {
		status, stdout, stderr := runAt(t, append([]string{rootFlag, tree.Dir}, test.args...)...)
		if status != test.status || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("history %q = %d, stdout\n%s\nstderr %q; want %d,\n%s\n%q", test.args, status, stdout, stderr,
				test.status, test.stdout, test.stderr)
		}
	}
}

func TestHistoryFindsTheLog(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "EMERGE_LOG_DIR=\"/var/log/portage\"\n")
	tree.File("/var/log/portage/emerge.log", log)
	tree.File("/var/log/emerge.log.1", strings.Join(strings.Split(log, "\n")[:7], "\n")+"\n")

	status, stdout, _ := runAt(t, rootFlag, tree.Dir, "--last")
	if status != cli.ExitOK || !strings.HasPrefix(stdout, "Fri Nov 17 22:13:30 2023 ") {
		t.Fatalf("history with EMERGE_LOG_DIR = %d, stdout %q", status, stdout)
	}

	status, stdout, _ = runAt(t, rootFlag, tree.Dir, "--log", "/var/log/emerge.log.1")
	if status != cli.ExitOK || stdout != fooFirst {
		t.Fatalf("history --log = %d, stdout %q", status, stdout)
	}

	status, _, stderr := runAt(t, rootFlag, tree.Dir, "--log", "/var/log/none.log")
	if status != cli.ExitUsage || !strings.HasPrefix(stderr, "glus history: read the log: ") {
		t.Fatalf("history of a missing log = %d, stderr %q", status, stderr)
	}

	tree.File("/etc/portage/make.conf", "EMERGE_LOG_DIR=\"unclosed\n")

	status, _, stderr = runAt(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || !strings.HasPrefix(stderr, "glus history: ") {
		t.Fatalf("history with a broken make.conf = %d, stderr %q", status, stderr)
	}
}

func TestHistoryUsage(t *testing.T) {
	t.Parallel()

	dir := system(t).Dir

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: []string{"--since="}, message: `glus history: invalid value "" for flag -since: expected a date`},
		{args: []string{untilFlag, " "}, message: `glus history: invalid value " " for flag -until: expected a date`},
		{args: []string{dateFlag, "1d", "--until="}, message: `glus history: invalid value "" for flag -until`},
		{args: []string{sinceFlag, "2023-11-14", untilFlag, "0001-01-01"}, message: dateOrderUsage},
		{args: []string{sinceFlag, "not-a-date"}, message: "glus history: --since not-a-date: expected a date"},
		{args: []string{untilFlag, "2023-13-01"}, message: "glus history: --until 2023-13-01: expected a date"},
		{args: []string{sinceFlag, "99999999999999999999d"}, message: "glus history: --since 99999999999999999999d: "},
		{args: []string{"=app-misc/foo"}, message: "glus history: parse arguments: package: "},
		{args: []string{sinceFlag, "100001w"}, message: "glus history: --since 100001w: expected a date"},
		// Some 383 years, beyond what a duration holds.
		{args: []string{sinceFlag, "20000w"}, message: "glus history: --since 20000w: expected a date"},
		{args: []string{dateFlag}, message: "glus history: flag needs an argument: -date"},
		{args: []string{dateFlag, "invalid"}, message: "glus history: --date invalid: expected a date"},
		{args: []string{dateFlag, ""}, message: dateUsage},
		{args: []string{dateFlag, " "}, message: dateUsage},
		{args: []string{dateFlag, "1d", dateFlag, ""}, message: dateUsage},
		{args: []string{dateFlag, "1d", dateFlag, "invalid"}, message: "glus history: --date invalid: expected a date"},
		{args: []string{dateFlag, "1d", dateFlag, "2d"}, message: dateOrderUsage},
		{args: []string{dateFlag, "2d", dateFlag, "1d", dateFlag, dateNow}, message: dateUsage},
		{args: []string{dateFlag, "1d", sinceFlag, "2d"}, message: dateUsage},
		{args: []string{dateFlag, "1d", untilFlag, dateNow}, message: dateUsage},
		{args: []string{"-c", predictFlag, "gcc"}, message: "glus history: --average, --running and --predict"},
		{args: []string{limitFlag, "-1"}, message: "glus history: --limit must be zero or a positive integer"},
		{args: []string{limitFlag}, message: "glus history: flag needs an argument: -limit"},
		{args: []string{limitFlag, "many"}, message: "glus history: invalid value"},
		{args: []string{limitFlag, "99999999999999999999"}, message: "glus history: invalid value"},
		{args: []string{limitFlag, "1", averageFlag}, message: orderUsage},
		{args: []string{reverseFlag, runningFlag}, message: orderUsage},
		{args: []string{reverseFlag, predictFlag, fooName}, message: orderUsage},
		{args: []string{"--bogus"}, message: "glus history: flag provided but not defined: -bogus\n"},
		{args: []string{rootFlag, "/nonexistent/glus"}, message: "glus history: "},
		{args: []string{"--running", averageFlag}, message: "glus history: --average, --running and --predict go "},
		{args: []string{predictFlag}, message: "glus history: --predict needs PACKAGE"},
		{args: []string{predictFlag, "=app-misc/foo"}, message: "glus history: parse arguments: package: "},
		// Each would match nothing, and the package would show as never merged.
		{args: []string{"gcc:14"}, message: "glus history: gcc:14: emerge.log does not tell slots or repositories\n"},
		{args: []string{runningFlag, "sys-devel/gcc::gentoo"}, message: "glus history: sys-devel/gcc::gentoo: emerge"},
		{args: []string{predictFlag, ">=dev-lang/go-1.25:0/1.25"}, message: "glus history: >=dev-lang/go-1.25:0/1.25: "},
		// FILE is of the system at --root, where the current directory is not.
		{args: []string{"--log", "emerge.log.1"}, message: "glus history: --log emerge.log.1: not an absolute path"},
	} {
		// The atoms are Gentoo's: a tree of its own keeps the host's distribution out of the test.
		status, stdout, stderr := runAt(t, append([]string{rootFlag, dir}, test.args...)...)
		if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, test.message) {
			t.Errorf("history %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr,
				test.message)
		}
	}

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{"--help"}, &stdout, &stderr)
	if status != cli.ExitOK || !strings.HasPrefix(stdout.String(), "usage: glus history ") {
		t.Fatalf("history --help = %d, stdout %q", status, stdout.String())
	}
}

func TestHistoryKeepsRevisions(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(logFile, strings.ReplaceAll(log, "app-misc/foo-2", "app-misc/foo-2-r1"))
	status, stdout, stderr := runAt(t, rootFlag, tree.Dir, "--last", fooName)

	want := "Fri Nov 17 22:13:30 2023 (1/1) 30 app-misc/foo 2-r1 -> 2-r1\n"
	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("history --last = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
	}
}

// A machine that emerged with its clock years ahead, before the clock was put right, has a run later than all the
// ones that follow: --last told it for years, whatever emerge did since.
func TestTheLastRunIsTheLastOfTheLogAfterTheClockWentBack(t *testing.T) {
	t.Parallel()

	const ahead = `2085000000:  *** emerge --oneshot app-misc/bar
2085000001:  >>> emerge (1 of 1) app-misc/bar-1 to /
2085000010:  ::: completed emerge (1 of 1) app-misc/bar-1 to /
2085000011:  *** terminating.
`

	tree := portagetest.New(t)
	tree.File(logFile, ahead+log)

	status, stdout, stderr := runAt(t, rootFlag, tree.Dir, lastFlag)
	if status != cli.ExitOK || stdout != fooLast || stderr != "" {
		t.Errorf("history --last = %d, %q, %q; want %q", status, stdout, stderr, fooLast)
	}
}
