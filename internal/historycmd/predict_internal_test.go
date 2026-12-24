package historycmd

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	runningFlag = "--running"
	predictFlag = "--predict"
)

// buildsLog builds gcc 13.1.0 in 1h, 14.1.0 in 2h and 1h30m, 14.1.0-r1 in 1h40m, merges 14.1.0 from its binary
// package in 1m, and builds go 1.25.0 in 10s and 1.25.1 in 21s. A merge of stale was left long before, and a
// first try of go 1.25.2 failed and its run ended. Then a run with three jobs builds gcc 14.1.0-r2 and go 1.25.2,
// and unmerges old.
const buildsLog = `1699000000:  >>> emerge (1 of 1) app-misc/stale-1 to /
1700000000:  *** emerge --update world
1700000010:  >>> emerge (1 of 1) sys-devel/gcc-13.1.0 to /
1700000010:  === (1 of 1) Compiling/Merging (sys-devel/gcc-13.1.0::/r/sys-devel/gcc/gcc-13.1.0.ebuild)
1700003610:  ::: completed emerge (1 of 1) sys-devel/gcc-13.1.0 to /
1700100010:  >>> emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700107210:  ::: completed emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700200010:  >>> emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700205410:  ::: completed emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700300010:  >>> emerge (1 of 1) sys-devel/gcc-14.1.0-r1 to /
1700306010:  ::: completed emerge (1 of 1) sys-devel/gcc-14.1.0-r1 to /
1700400010:  >>> emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700400010:  === (1 of 1) Merging Binary (sys-devel/gcc-14.1.0::/var/cache/binpkgs/sys-devel/gcc-14.1.0.tbz2)
1700400070:  ::: completed emerge (1 of 1) sys-devel/gcc-14.1.0 to /
1700500000:  >>> emerge (1 of 2) dev-lang/go-1.25.0 to /
1700500010:  ::: completed emerge (1 of 2) dev-lang/go-1.25.0 to /
1700500010:  >>> emerge (2 of 2) dev-lang/go-1.25.1 to /
1700500031:  ::: completed emerge (2 of 2) dev-lang/go-1.25.1 to /
1700590000:  *** emerge --oneshot dev-lang/go
1700590000:  >>> emerge (1 of 1) dev-lang/go-1.25.2 to /
1700590001:  *** exiting unsuccessfully with status '1'.
1700590001:  *** terminating.
1700600000:  *** emerge --jobs=3 --update world
1700600010:  >>> emerge (1 of 3) sys-devel/gcc-14.1.0-r2 to /
1700600020:  >>> emerge (2 of 3) dev-lang/go-1.25.2 to /
1700600030: === Unmerging... (app-misc/old-1)
`

// builds is a system with buildsLog, at 1h48m20s after gcc 14.1.0-r2 began, whose builds show in proc, if not
// empty, to the privileged.
func builds(t *testing.T, stdin, proc string, privileged bool) host {
	t.Helper()

	return host{
		now: time.Unix(1700606510, 0).UTC(), stdin: strings.NewReader(stdin), proc: proc, privileged: privileged,
	}
}

func buildsTree(t *testing.T) string {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(logFile, buildsLog)

	return tree.Dir
}

// fakeProc is a proc where gcc builds in a sandbox, go writes its build log and old writes a compressed log of
// PORT_LOGDIR, booted before them.
func fakeProc(t *testing.T) string {
	t.Helper()

	proc := t.TempDir()
	files := map[string]string{
		"stat":         "cpu  1 2 3 4\nbtime 1700500000\nprocesses 100\n",
		"100/cmdline":  "[sys-devel/gcc-14.1.0-r2] sandbox\x00/usr/lib/portage/bin/ebuild.sh\x00compile\x00",
		"200/cmdline":  "python3\x00",
		"300/cmdline":  "[not a package] sandbox\x00",
		"self/cmdline": "[app-misc/self-1] sandbox\x00",
	}
	links := map[string]string{
		"200/fd/1": "/var/tmp/portage/dev-lang/go-1.25.2/temp/build.log",
		"200/fd/2": "/dev/null",
		"300/fd/3": "/var/log/portage/app-misc:old-1:20231121-211350.log.gz",
		"300/fd/4": "/var/log/portage/unparsed.log",
	}

	for name, content := range files {
		err := os.MkdirAll(filepath.Join(proc, filepath.Dir(name)), 0o750)
		if err == nil {
			err = os.WriteFile(filepath.Join(proc, name), []byte(content), 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	for name, target := range links {
		err := os.MkdirAll(filepath.Join(proc, filepath.Dir(name)), 0o750)
		if err == nil {
			err = os.Symlink(target, filepath.Join(proc, name))
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	return proc
}

func TestPredict(t *testing.T) {
	t.Parallel()

	dir := buildsTree(t)
	pretend := `These are the packages that would be merged, in order:

[ebuild     U  ] sys-devel/gcc-14.1.0-r2:14::gentoo [14.1.0-r1:14::gentoo] USE="cxx fortran" 86.435 KiB
[ebuild  NS    ] sys-devel/gcc-15.0.0:15::gentoo  USE="cxx" 90 KiB
[ebuild  N     ] sys-devel/gcc-12.0.0:12::gentoo
[binary   R    ] sys-devel/gcc-14.1.0-1::gentoo  0 KiB
[binary  N     ] app-misc/new-1::gentoo
[uninstall     ] app-misc/old-1
[blocks B      ] app-misc/blocked ("app-misc/blocked" is soft blocking app-misc/new-1)

Total: 5 packages (1 upgrade, 3 new, 1 reinstall, 2 binaries), Size of downloads: 176 KiB
`

	status, stdout, stderr := runOn(t, builds(t, pretend, "", false), rootFlag, dir, predictFlag, "go", "gcc", "-")
	want := `dev-lang/go: about 16s, the median of its last 2 merges
sys-devel/gcc (binary): about 1m0s, its last binary merge
sys-devel/gcc-14.1.0-r2: about 1h40m0s, the median of its last 3 merges of 14.1.0
sys-devel/gcc-15.0.0: about 1h40m0s, the median of its last 3 merges of older versions
sys-devel/gcc-12.0.0: about 1h40m0s, the median of its last 3 merges
sys-devel/gcc-14.1.0 (binary): about 1m0s, its last binary merge of 14.1.0
app-misc/new-1 (binary): unknown, it never merged
total: about 5h2m16s for 6 of 7 packages, merged one after another
`

	if status != cli.ExitFound || stdout != want || stderr != "" {
		t.Fatalf("history --predict = %d, stdout\n%s\nstderr %q", status, stdout, stderr)
	}

	status, stdout, _ = runOn(t, builds(t, "", "", false), rootFlag, dir, predictFlag, "=dev-lang/go-1.25.1-r3")
	if status != cli.ExitOK || stdout != "dev-lang/go-1.25.1-r3: about 21s, its last merge of 1.25.1\n" {
		t.Fatalf("history --predict of a version = %d, stdout %q", status, stdout)
	}
}

func TestPredictGoesByTheVersionsThatAnOperatorTakes(t *testing.T) {
	t.Parallel()

	// go 1.25.0 built in 10s and 1.25.1 in 21s.
	status, stdout, _ := runOn(t, builds(t, "", "", false), rootFlag, buildsTree(t), predictFlag,
		"<dev-lang/go-1.25.1", ">dev-lang/go-1.25.0", "=dev-lang/go-1.25*")
	want := `dev-lang/go-1.25.1: about 10s, its last merge of <1.25.1
dev-lang/go-1.25.0: about 21s, its last merge of >1.25.0
dev-lang/go-1.25*: about 16s, the median of its last 2 merges of 1.25*
total: about 47s for 3 packages, merged one after another
`

	if status != cli.ExitOK || stdout != want {
		t.Fatalf("history --predict with operators = %d, stdout\n%s", status, stdout)
	}
}

func TestPredictTellsWhatItCannot(t *testing.T) {
	t.Parallel()

	dir := buildsTree(t)

	// Since 2023-11-19, gcc only merged from its binary package.
	status, stdout, _ := runOn(t, builds(t, "[ebuild  N ] sys-devel/gcc-14.1.0\n", "", false), rootFlag, dir,
		sinceFlag, "2023-11-19", predictFlag, "-")
	if status != cli.ExitFound || stdout != "sys-devel/gcc-14.1.0: unknown, it never merged built from its ebuild\n" {
		t.Fatalf("history --predict of a package that only merged as a binary = %d, stdout %q", status, stdout)
	}

	status, _, stderr := runOn(t, builds(t, "Nothing to merge; quitting.\n", "", false), rootFlag, dir, predictFlag,
		"-")
	if status != cli.ExitOK || stderr != "glus history: emerge --pretend lists nothing to merge\n" {
		t.Fatalf("history --predict of nothing = %d, stderr %q", status, stderr)
	}

	status, stdout, stderr = runOn(t, builds(t, "Nothing to merge; quitting.\n", "", false), rootFlag, dir,
		jsonFlag, predictFlag, "-")
	if status != cli.ExitOK || stdout != `{"packages":[],"total_seconds":0,"unknown":0}`+"\n" || stderr != "" {
		t.Fatalf("history --predict --json of nothing = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	broken := builds(t, "", "", false)
	broken.stdin = iotest.ErrReader(io.ErrClosedPipe)

	status, _, stderr = runOn(t, broken, rootFlag, dir, predictFlag, "-")
	if status != cli.ExitUsage || !strings.HasPrefix(stderr, "glus history: read what emerge --pretend lists: ") {
		t.Fatalf("history --predict of a list that cannot be read = %d, stderr %q", status, stderr)
	}
}

func TestPredictAsJSON(t *testing.T) {
	t.Parallel()

	status, stdout, _ := runOn(t, builds(t, "", "", false), rootFlag, buildsTree(t), predictFlag, jsonFlag, "go",
		"app-misc/new")

	var got predictionsReport

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitFound || err != nil || got.Total != 16 || got.Unknown != 1 || len(got.Packages) != 2 ||
		got.Packages[0].Seconds == nil || *got.Packages[0].Seconds != 16 || got.Packages[1].Seconds != nil ||
		got.Packages[1].Basis != "it never merged" {
		t.Fatalf("history --predict --json = %d, stdout %q: %v", status, stdout, err)
	}
}
