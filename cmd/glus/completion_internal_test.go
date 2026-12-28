package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/completioncmd"
	"github.com/inode64/glus/portage/portagetest"
)

// complete is what glus offers for the last word of line, separated by spaces.
func complete(t *testing.T, family distro.Family, line string) string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(
		t.Context(),
		family,
		append([]string{completioncmd.Hidden}, strings.Split(line, " ")...),
		&stdout,
		&stderr,
	)
	if status != cli.ExitOK || stderr.Len() != 0 {
		t.Fatalf("completing %q = %d, stderr %q", line, status, stderr.String())
	}

	return strings.Join(strings.Fields(stdout.String()), " ")
}

// TestCompletionReadsTheHelp completes with the help of the commands, so that a help whose layout the completion
// cannot read fails here.
func TestCompletionReadsTheHelp(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ line, want string }{
		{"q", "qcheck query queue"},
		{"-", "--help --version"},
		{"nothing ", ""},
		{"eclean ", "distfiles packages"},
		{"eclean --pretend p", "packages"},
		{"query ", "belongs depends files list size uses"},
		{"kernel ", "clean list modules"},
		{"completion ", "bash"},
		{"completion bash ", "--help"},
		{"mcp ", "--client --help --sudo"},
		// Its help lists what it checks in lines that begin with a dash.
		{"audit ", "--help --json --quick"},
		{"update --col", "--color"},
		{"update --color ", "auto false true"},
		{"update --color=a", "--color=auto"},
		// The help of update is that of the host, so these are options that it has on Debian too.
		{"update --no-q", "--no-qcheck --no-quiet"},
		{"update --color auto --q", "--qcheck --quiet"},
		{"emerge --with-bdeps ", "n y"},
		{"emerge @", "@profile @selected @system @world"},
		{"rc2systemd --dry", "--dry-run"},
		{"cron2systemd --cr", "--cron"},
		{"systemd2cron --sk", "--skip"},
		{"rc2systemd -- --", ""},
	} {
		if got := complete(t, distro.Gentoo, test.line); got != test.want {
			t.Errorf("completing %q = %q; want %q", test.line, got, test.want)
		}
	}
}

func TestCompletionOffersTheInstalledPackages(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Installed("dev-libs/openssl-3.5.4", "0/3", nil)
	tree.Installed("net-misc/openssh-10.2", "0", nil)

	for _, test := range []struct{ line, want string }{
		{"query files --root " + tree.Dir + " ", "dev-libs/openssl net-misc/openssh"},
		{"query files --root=" + tree.Dir + " op", "openssh openssl"},
		{"qcheck --root " + tree.Dir + " net-misc/openssh dev", "dev-libs/openssl"},
		{"qcheck --root " + tree.Dir + "/none ", ""},
	} {
		if got := complete(t, distro.Gentoo, test.line); got != test.want {
			t.Errorf("completing %q = %q; want %q", test.line, got, test.want)
		}
	}
}

func TestCompletionOnDebian(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dpkgtest.Install(t, dir, dpkgtest.New("openssl", "3.5.4-1"))

	if got := complete(t, distro.Debian, "e"); got != "etc-update" {
		t.Errorf("the commands with e on Debian = %q; want only etc-update", got)
	}

	if got := complete(t, distro.Debian, "eclean "); got != "" {
		t.Errorf("eclean, which is only for Gentoo, offers %q on Debian", got)
	}

	if got := complete(t, distro.Debian, "query files --root "+dir+" open"); got != "openssl" {
		t.Errorf("the packages of Debian = %q; want openssl", got)
	}
}
