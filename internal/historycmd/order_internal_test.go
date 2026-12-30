package historycmd

import (
	"encoding/json"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	todayDate   = "today"
	fooName     = "foo"
	barName     = "bar"
	averageFlag = "--average"
	orderUsage  = "glus history: --limit and --reverse cannot be combined"

	limitFlag   = "--limit"
	reverseFlag = "--reverse"
)

func TestHistoryLimitAndReverse(t *testing.T) {
	t.Parallel()

	dir := system(t).Dir
	for _, test := range []struct {
		want string
		args []string
	}{
		{args: []string{limitFlag, "2"}, want: fooFirst + bar},
		{args: []string{limitFlag, "0"}, want: fooFirst + bar + qux + fooLast},
		{args: []string{limitFlag, "20"}, want: fooFirst + bar + qux + fooLast},
		{args: []string{reverseFlag}, want: fooLast + qux + bar + fooFirst},
		{args: []string{limitFlag, "2", reverseFlag}, want: fooLast + qux},
		{args: []string{limitFlag, "1", reverseFlag, fooName}, want: fooLast},
		{args: []string{limitFlag, "1", reverseFlag, fooName, barName}, want: fooLast},
		{args: []string{limitFlag, "1", reverseFlag, untilFlag, "2023-11-17"}, want: qux},
		{args: []string{limitFlag, "1", reverseFlag, dateFlag, todayDate}, want: ""},
		{args: []string{limitFlag, "20", reverseFlag, lastFlag}, want: fooLast},
	} {
		status, stdout, stderr := runAt(t, append([]string{rootFlag, dir}, test.args...)...)
		if status != cli.ExitOK || stdout != test.want || stderr != "" {
			t.Errorf("history %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr, test.want)
		}
	}

	status, stdout, stderr := runAt(t, rootFlag, dir, reverseFlag, limitFlag, "1", fooName, "absent")
	if status != cli.ExitFound || stdout != fooLast ||
		stderr != "glus history: nothing merged or unmerged matches absent\n" {
		t.Fatalf("limited history with an unmatched package = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestHistoryLimitedJSON(t *testing.T) {
	t.Parallel()

	dir := system(t).Dir
	status, stdout, stderr := runAt(t, rootFlag, dir, jsonFlag, limitFlag, "2", reverseFlag)

	var report map[string][]actionReport

	err := json.Unmarshal([]byte(stdout), &report)
	if status != cli.ExitOK || stderr != "" || err != nil || len(report["actions"]) != 2 {
		t.Fatalf("history --json --limit 2 --reverse = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	if report["actions"][0].Started != "2023-11-17T22:13:30Z" || report["actions"][1].Package != "app-misc/qux-3" {
		t.Fatalf("history --json actions = %+v", report["actions"])
	}
}

func TestHistoryReverseCompletionOrder(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(logFile, `1700000010:  >>> emerge (1 of 2) app-misc/long-1 to /
1700000020:  >>> emerge (2 of 2) app-misc/short-1 to /
1700000030:  ::: completed emerge (2 of 2) app-misc/short-1 to /
1700000070:  ::: completed emerge (1 of 2) app-misc/long-1 to /
`)
	status, stdout, stderr := runAt(t, rootFlag, tree.Dir, limitFlag, "1", reverseFlag)

	want := "Tue Nov 14 22:13:30 2023 (1/2) 60 app-misc/long - -> 1\n"
	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("history of parallel builds = %d, stdout %q, stderr %q; want %q", status, stdout, stderr, want)
	}
}
