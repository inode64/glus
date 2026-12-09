package lostfilescmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rootFlag    = "--root"
	explainFlag = "--explain"
	// atOnceFlag turns the question before a deletion off.
	atOnceFlag     = "--confirm-delete=false"
	noDefaultsFlag = "--no-default-rules"
	// otherTree is a system mounted elsewhere, whose processes are not those of the running system.
	otherTree = "/mnt/gentoo"
)

type result struct {
	stdout string
	stderr string
	status int
}

// runTree runs the command on a fresh fixture tree whose rules are lostfilestest.Rules.
func runTree(t *testing.T, args ...string) result {
	t.Helper()

	dir, mountinfo := lostfilestest.Tree(t)

	rules := filepath.Join(t.TempDir(), "test.conf")

	err := os.WriteFile(rules, []byte(lostfilestest.Rules), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	args = append([]string{rootFlag, dir, noDefaultsFlag, "-E", rules}, args...)

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), args, &stdout, &stderr, mountinfo)

	return result{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

func TestPlainOutputListsLostPaths(t *testing.T) {
	t.Parallel()

	got := runTree(t)

	want := strings.Join([]string{
		"/etc/fifo",
		"/usr/bin/dangling",
		"/usr/bin/stray",
		`$'/usr/bin/\xffname'`,
		"/usr/lib/modules/5.0.0-old/",
		"/usr/share/foo/._cfg0000_a b.txt",
		"/usr/share/foo/leftover/",
		"/usr/src/linux-6.6.2-gentoo/",
		"/var/cache/old/",
	}, "\n") + "\n"
	if got.status != cli.ExitFound || got.stdout != want {
		t.Fatalf("status %d, stdout:\n%s\nwant:\n%s\nstderr:\n%s", got.status, got.stdout, want, got.stderr)
	}

	for _, note := range []string{"skipped /usr/portage (nfs4 mount)", "skipped /var/auto (autofs mount)"} {
		if !strings.Contains(got.stderr, note) {
			t.Fatalf("stderr does not say %q:\n%s", note, got.stderr)
		}
	}
}

func TestNullOutputKeepsRawBytes(t *testing.T) {
	t.Parallel()

	got := runTree(t, "-0", "/usr/bin")

	want := "/usr/bin/dangling\x00/usr/bin/stray\x00/usr/bin/\xffname\x00"
	if got.status != cli.ExitFound || got.stdout != want {
		t.Fatalf("status %d, stdout %q; want %q", got.status, got.stdout, want)
	}
}

func TestLongOutputShowsDetails(t *testing.T) {
	t.Parallel()

	got := runTree(t, "--long", "--human", "--age", "--dir-sizes", "--summary", "/usr/share", "/usr/bin")

	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if got.status != cli.ExitFound || len(lines) != 5 {
		t.Fatalf("status %d, stdout:\n%s", got.status, got.stdout)
	}

	kinds := make([]string, 0, len(lines))
	for _, line := range lines {
		kinds = append(kinds, strings.Fields(line)[0])
	}

	if strings.Join(kinds, ",") != "broken,file,file,file,dir" {
		t.Fatalf("kinds = %q", kinds)
	}

	checks := map[int]string{
		0: "-> missing",
		3: "# config_protect_pending",
		4: "/usr/share/foo/leftover/  (3 entries)",
	}
	for position, want := range checks {
		if !strings.Contains(lines[position], want) {
			t.Fatalf("line %d = %q; want %q", position, lines[position], want)
		}
	}

	if !strings.Contains(got.stderr, "lost: 1 file") && !strings.Contains(got.stderr, "lost: 3 file") {
		t.Fatalf("stderr has no summary:\n%s", got.stderr)
	}
}

func TestJSONOutput(t *testing.T) {
	t.Parallel()

	got := runTree(t, "--json", "--report-pruned", "--dir-sizes", "/usr/bin", "/usr/portage", "/var/lib")
	if got.status != cli.ExitFound {
		t.Fatalf("status %d, stderr:\n%s", got.status, got.stderr)
	}

	var lines []string

	for line := range strings.SplitSeq(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var entry record

		err := json.Unmarshal([]byte(line), &entry)
		if err != nil {
			t.Fatalf("line %q: %v", line, err)
		}

		lines = append(lines, describe(&entry))
	}

	want := []string{
		"header packages=5 merged_usr=true " +
			"installed=app-misc/foo,app-shells/bash,sys-apps/baselayout,sys-kernel/gentoo-sources",
		"lost broken /usr/bin/dangling -> missing",
		"pruned /usr/bin/eselected link to /usr/bin/bash",
		"lost file /usr/bin/stray size=1",
		"lost file /usr/bin/\uFFFDname size=2 base64=L3Vzci9iaW4v/25hbWU=",
		"skipped_mount /usr/portage nfs4",
		"pruned /var/lib/foo state directory of app-misc/foo-1",
		"summary lost=1 broken, 2 file",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("records:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func describe(entry *record) string {
	parts := []string{entry.Type}

	for _, value := range []string{entry.Kind, entry.Path, entry.Reason, entry.FSType} {
		if value != "" {
			parts = append(parts, value)
		}
	}

	if entry.Target != "" {
		parts = append(parts, "-> "+entry.Target)
	}

	if entry.Size != nil {
		parts = append(parts, "size="+strconv.FormatInt(*entry.Size, 10))
	}

	if entry.PathBytes != "" {
		parts = append(parts, "base64="+entry.PathBytes)
	}

	if entry.Packages != nil && entry.MergedUsr != nil {
		parts = append(
			parts,
			"packages="+strconv.Itoa(*entry.Packages),
			"merged_usr="+strconv.FormatBool(*entry.MergedUsr),
			"installed="+strings.Join(entry.Installed, ","),
		)
	}

	if entry.Lost != nil {
		counts := make([]string, 0, len(entry.Lost))
		for kind, count := range entry.Lost {
			counts = append(counts, strconv.Itoa(count)+" "+kind)
		}

		slices.Sort(counts)
		parts = append(parts, "lost="+strings.Join(counts, ", "))
	}

	return strings.Join(parts, " ")
}

func TestTools(t *testing.T) {
	t.Parallel()

	got := runTree(t, explainFlag, "/bin/bash")
	if got.status != cli.ExitOK ||
		!strings.Contains(got.stdout, "recorded by: app-shells/bash-5.2_p37 (obj /bin/bash)") {
		t.Fatalf("--explain bash: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	got = runTree(t, explainFlag, "/usr/bin/stray")
	if got.status != cli.ExitFound || !strings.HasSuffix(got.stdout, "verdict: lost\n") {
		t.Fatalf("--explain stray: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	got = runTree(t, explainFlag, "/usr/bin/dangling")
	if got.status != cli.ExitFound || !strings.Contains(got.stdout, "broken link to: missing\n") {
		t.Fatalf("--explain dangling: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	// The scan reports the build outputs of a recorded tree that no installed kernel uses.
	got = runTree(t, explainFlag, "/usr/src/linux-6.6.2-gentoo")
	if got.status != cli.ExitFound || !strings.HasSuffix(got.stdout,
		"kernel build outputs: no installed kernel builds from this tree\nverdict: lost\n") {
		t.Fatalf("--explain an unused kernel tree: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	// A "dir" rule makes the directory itself count as recorded.
	got = runTree(t, explainFlag, "/var/cache")
	if got.status != cli.ExitOK || !strings.HasSuffix(got.stdout, "verdict: not reported\n") {
		t.Fatalf("--explain /var/cache: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	got = runTree(t, "--list-rules")
	if got.status != cli.ExitOK || !strings.Contains(got.stdout, "inactive [app-misc/absent]") {
		t.Fatalf("--list-rules: %d\n%s%s", got.status, got.stdout, got.stderr)
	}

	got = runTree(t, "--check-rules")
	if got.status != cli.ExitOK || got.stdout != "1 rule files are valid\n" {
		t.Fatalf("--check-rules: %d\n%s%s", got.status, got.stdout, got.stderr)
	}
}

func TestRulesTestWithAnotherHostsPackages(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	paths := filepath.Join(dir, "paths")
	installed := filepath.Join(dir, "installed")

	for name, content := range map[string]string{
		paths:     "# garbage candidates\n/usr/bin/stray\n/var/old\n/var/cache/\n",
		installed: "app-misc/absent\n",
	} {
		err := os.WriteFile(name, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	got := runTree(t, "--rules-test", paths, "--installed", installed)

	covered := strings.HasPrefix(got.stdout, "covered  /usr/bin/stray  # ") &&
		strings.Contains(got.stdout, "test.conf:6:")
	expected := strings.Contains(got.stdout, "expected /var/cache/  # ")

	if got.status != cli.ExitFound || !covered || !expected || !strings.Contains(got.stdout, "visible  /var/old") {
		t.Fatalf("--rules-test: %d\n%s%s", got.status, got.stdout, got.stderr)
	}
}

// TestInitChoosesTheShippedRules checks that --init overrides detection: the fixture tree has no init system.
func TestInitChoosesTheShippedRules(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, "/var/log/journal/system.journal", "")

	for init, want := range map[string]int{"systemd": cli.ExitOK, "openrc": cli.ExitFound, "auto": cli.ExitFound} {
		var stdout, stderr bytes.Buffer

		args := []string{rootFlag, dir, "--init", init, explainFlag, "/var/log/journal/system.journal"}
		if status := run(t.Context(), args, &stdout, &stderr, mountinfo); status != want {
			t.Fatalf("--init %s --explain: %d; want %d\n%s%s", init, status, want, stdout.String(), stderr.String())
		}
	}

	got := runTree(t, "--json", "--init", "openrc", "/usr/bin")
	header, _, _ := strings.Cut(got.stdout, "\n")

	if !strings.Contains(header, `"type":"header"`) || !strings.Contains(header, `"init":"openrc"`) {
		t.Fatalf("--json --init openrc: %d\n%s%s", got.status, got.stdout, got.stderr)
	}
}

func TestTmpfilesEntriesAreExplained(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Install(t, dir, "app-misc/bar-1", "0", "obj /usr/lib/tmpfiles.d/bar.conf 0 1")
	vdbtest.File(t, dir, "/usr/lib/tmpfiles.d/bar.conf", "f /var/log/bar.log\n")
	vdbtest.File(t, dir, "/var/log/bar.log", "")

	for _, test := range []struct {
		want    string
		options []string
		status  int
	}{
		{
			want:    "expected: tmpfiles.d /usr/lib/tmpfiles.d/bar.conf:1 of app-misc/bar-1\n",
			options: nil,
			status:  cli.ExitOK,
		},
		{want: "verdict: lost\n", options: []string{"--no-tmpfiles"}, status: cli.ExitFound},
	} {
		var stdout, stderr bytes.Buffer

		args := append([]string{rootFlag, dir, noDefaultsFlag, explainFlag, "/var/log/bar.log"}, test.options...)
		status := run(t.Context(), args, &stdout, &stderr, mountinfo)

		if status != test.status || !strings.Contains(stdout.String(), test.want) {
			t.Fatalf("%q --explain: %d\n%s%s", test.options, status, stdout.String(), stderr.String())
		}
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"--json", "--long"},
		{explainFlag, "/a", "--list-rules"},
		{"--list-rules", "/usr"},
		{"--heartbeat", "1s"},
		{"--installed", "x"},
		{"--init", "runit"},
		{"--in-use", rootFlag, otherTree},
		{"--accept-open", rootFlag, otherTree},
		{atOnceFlag},
		{"--no-such-flag"},
	} {
		var stdout, stderr bytes.Buffer

		status := run(t.Context(), args, &stdout, &stderr, "")
		if status != cli.ExitUsage || !strings.Contains(stderr.String(), "usage: glus lostfiles") {
			t.Fatalf("run(%q) = %d, stderr:\n%s", args, status, stderr.String())
		}
	}

	got := runTree(t, "-e", "relative")
	if got.status != cli.ExitUsage || !strings.Contains(got.stderr, "command line #1") {
		t.Fatalf("bad -e: %d\n%s", got.status, got.stderr)
	}
}

func TestPathsMayFollowOptions(t *testing.T) {
	t.Parallel()

	got := runTree(t, "/usr/bin", "-0", "--", "/etc")

	want := "/etc/fifo\x00/usr/bin/dangling\x00/usr/bin/stray\x00/usr/bin/\xffname\x00"
	if got.status != cli.ExitFound || got.stdout != want {
		t.Fatalf("status %d, stdout %q; want %q", got.status, got.stdout, want)
	}
}

func TestHelpers(t *testing.T) {
	t.Parallel()

	for size, want := range map[int64]string{0: "0", 1023: "1023", 1024: "1.0K", 5 << 20: "5.0M"} {
		if got := cli.Human(size); got != want {
			t.Fatalf("cli.Human(%d) = %q; want %q", size, got, want)
		}
	}

	if cli.Quote("a\nb'") != `$'a\x0ab\''` || cli.Quote("plain name") != "plain name" {
		t.Fatalf("Quote() = %q, %q", cli.Quote("a\nb'"), cli.Quote("plain name"))
	}
}

// TestRulesTestTakesVersions checks that --installed gives the versions that the shipped Python rules use: only the
// bytecode of an installed version is expected, and without one the rules with macros apply nowhere.
func TestRulesTestTakesVersions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	paths := filepath.Join(dir, "paths")

	const current, old = "/usr/lib/python3.14/x/__pycache__/m.cpython-314.opt-1.pyc",
		"/usr/lib/python3.14/x/__pycache__/m.cpython-38.pyc"

	for list, want := range map[string]string{
		"dev-lang/python-3.14.10_p1\n": "covered  " + current + "  # dev-lang/python.conf:10: ",
		"dev-lang/python\n":            "visible  " + current + "\n",
	} {
		installed := filepath.Join(t.TempDir(), "installed")

		for name, content := range map[string]string{paths: current + "\n" + old + "\n", installed: list} {
			err := os.WriteFile(name, []byte(content), 0o600)
			if err != nil {
				t.Fatal(err)
			}
		}

		var stdout, stderr bytes.Buffer

		status := run(t.Context(), []string{"--rules-test", paths, "--installed", installed}, &stdout, &stderr, "")
		if status > cli.ExitFound || !strings.HasPrefix(stdout.String(), want) ||
			!strings.Contains(stdout.String(), "visible  "+old+"\n") {
			t.Errorf("--installed %q: %d\n%s%s", list, status, stdout.String(), stderr.String())
		}
	}
}
