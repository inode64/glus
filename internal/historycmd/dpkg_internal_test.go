package historycmd

import (
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// dpkgLog removes then purges vim-tiny, and two days later, in one run of apt that unpacks and configures in
// turns, upgrades libc6 for both architectures and installs nano and tzdata.
const dpkgLog = `2023-11-12 22:13:20 startup packages remove
2023-11-12 22:13:21 remove vim-tiny:amd64 2:9.1-1 <none>
2023-11-12 22:13:22 status config-files vim-tiny:amd64 2:9.1-1
2023-11-12 22:13:23 purge vim-tiny:amd64 2:9.1-1 <none>
2023-11-12 22:13:24 status not-installed vim-tiny:amd64 <none>
2023-11-14 22:15:00 startup archives unpack
2023-11-14 22:15:01 upgrade libc6:amd64 2.41-12 2.41-13
2023-11-14 22:15:02 upgrade libc6:i386 2.41-12 2.41-13
2023-11-14 22:15:03 startup packages configure
2023-11-14 22:15:04 status installed libc6:amd64 2.41-13
2023-11-14 22:15:04 status installed libc6:i386 2.41-13
2023-11-14 22:16:00 startup archives unpack
2023-11-14 22:16:01 install nano:amd64 <none> 8.4-1
2023-11-14 22:16:02 install tzdata:all <none> 2025b-1
2023-11-14 22:16:03 status installed nano:amd64 8.4-1
2023-11-14 22:16:03 status installed tzdata:all 2025b-1
`

const (
	vimRemove  = "Sun Nov 12 22:13:21 2023 vim-tiny 2:9.1-1 -> remove\n"
	vimPurge   = "Sun Nov 12 22:13:23 2023 vim-tiny 2:9.1-1 -> purge\n"
	libc6Amd64 = "Tue Nov 14 22:15:01 2023 libc6 2.41-12 -> 2.41-13\n"
	libc6I386  = "Tue Nov 14 22:15:02 2023 libc6:i386 2.41-12 -> 2.41-13\n"
	nanoNew    = "Tue Nov 14 22:16:01 2023 nano - -> 8.4-1\n"
	tzdata     = "Tue Nov 14 22:16:02 2023 tzdata - -> 2025b-1\n"
)

// debianSystem is an Ubuntu for amd64 with dpkgLog.
func debianSystem(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log", dpkgLog)
	dpkgtest.Install(t, dir, dpkgtest.New("dpkg", "1.22.6"))

	return dir
}

func TestHistoryOnDebian(t *testing.T) {
	t.Parallel()

	dir := debianSystem(t)

	for _, test := range []struct {
		want   string
		args   []string
		status int
	}{
		{args: nil, want: vimRemove + vimPurge + libc6Amd64 + libc6I386 + nanoNew + tzdata, status: cli.ExitOK},
		{args: []string{"vim-tiny"}, want: vimRemove + vimPurge, status: cli.ExitOK},
		{args: []string{"libc*:i386", "tz*"}, want: libc6I386 + tzdata, status: cli.ExitOK},
		// The two runs of dpkg of one upgrade make one.
		{args: []string{lastFlag}, want: libc6Amd64 + libc6I386 + nanoNew + tzdata, status: cli.ExitOK},
		{args: []string{untilFlag, "2023-11-13"}, want: vimRemove + vimPurge, status: cli.ExitOK},
		{args: []string{"--reverse", "--limit", "2"}, want: tzdata + nanoNew, status: cli.ExitOK},
		{args: []string{"vim", "nano"}, want: nanoNew, status: cli.ExitFound},
	} {
		status, stdout, stderr := runAt(t, append([]string{rootFlag, dir}, test.args...)...)
		if status != test.status || stdout != test.want {
			t.Errorf("history %q = %d\n%s\nwant %d\n%s\nstderr %q", test.args, status, stdout, test.status, test.want,
				stderr)
		}
	}

	_, _, stderr := runAt(t, rootFlag, dir, "vim")
	if stderr != "glus history: nothing installed, upgraded or removed matches vim\n" {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestHistoryOnDebianAsJSON(t *testing.T) {
	t.Parallel()

	status, stdout, stderr := runAt(t, rootFlag, debianSystem(t), jsonFlag, "vim-tiny", "nano")

	want := `{"actions":[{"action":"remove","package":"vim-tiny","architecture":"amd64","previous":"2:9.1-1",` +
		`"started":"2023-11-12T22:13:21Z"},{"action":"purge","package":"vim-tiny","architecture":"amd64",` +
		`"previous":"2:9.1-1","started":"2023-11-12T22:13:23Z"},{"action":"install","package":"nano",` +
		`"architecture":"amd64","version":"8.4-1","started":"2023-11-14T22:16:01Z"}]}`
	if status != cli.ExitOK || strings.TrimSpace(stdout) != want || stderr != "" {
		t.Errorf("history --json = %d\n%s\nwant\n%s\nstderr %q", status, stdout, want, stderr)
	}
}

func TestHistoryOnDebianRefusesWhatDpkgDoesNotLog(t *testing.T) {
	t.Parallel()

	dir := debianSystem(t)

	for _, args := range [][]string{
		{timesFlag}, {"--average"}, {"--running"}, {"--predict", "nano"}, {"--autoclean"}, {"nano["},
	} {
		status, _, stderr := runAt(t, append([]string{rootFlag, dir}, args...)...)
		if status != cli.ExitUsage || !strings.Contains(stderr, "usage: glus history") {
			t.Errorf("history %q = %d, stderr %q", args, status, stderr)
		}
	}

	// Names of Debian that are no atoms of Gentoo.
	status, stdout, _ := runAt(t, rootFlag, dir, "g++-14", "libc6:amd64")
	if status != cli.ExitFound || stdout != libc6Amd64 {
		t.Errorf("history g++-14 libc6:amd64 = %d, %q", status, stdout)
	}
}
