package qcheckcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// debianTree is a Debian system: bash with an edited configuration file and a manual that the filters of dpkg kept
// out, coreutils with a changed program, libc6 for two architectures, and a package without checksums.
func debianTree(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg.d/excludes", "path-exclude=/usr/share/man/*\n")
	vdbtest.File(t, dir, "/usr/bin/bash", "bash\n")
	vdbtest.File(t, dir, "/etc/bash.bashrc", "shipped\n")
	vdbtest.File(t, dir, "/usr/bin/ls", "ls\n")
	vdbtest.File(t, dir, "/usr/lib/x86_64-linux-gnu/libc.so.6", "libc amd64\n")
	vdbtest.File(t, dir, "/usr/lib/i386-linux-gnu/libc.so.6", "libc i386\n")
	vdbtest.File(t, dir, "/usr/bin/plain", "plain\n")

	bash := dpkgtest.New("bash", "5.2.37-2")
	bash.Conffiles = []string{"/etc/bash.bashrc"}
	dpkgtest.Install(t, dir, bash, "/usr/bin/bash", "/etc/bash.bashrc", "/usr/share/man/man1/bash.1.gz")
	dpkgtest.Install(t, dir, dpkgtest.New("coreutils", "9.7-3"), "/usr/bin/ls")

	for _, arch := range []string{"amd64", "i386"} {
		libc := dpkgtest.New("libc6", "2.41-12")
		libc.Architecture, libc.MultiArch = arch, "same"
		dpkgtest.Install(t, dir, libc, map[string]string{
			"amd64": "/usr/lib/x86_64-linux-gnu/libc.so.6", "i386": "/usr/lib/i386-linux-gnu/libc.so.6",
		}[arch])
	}

	dpkgtest.Install(t, dir, dpkgtest.New("plain", "1.0-1"), "/usr/bin/plain")

	err := os.Remove(filepath.Join(dir, "var", "lib", "dpkg", "info", "plain.md5sums"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, dir, "/etc/bash.bashrc", "edited\n")
	vdbtest.File(t, dir, "/usr/bin/ls", "changed\n")

	return dir
}

func TestQcheckComparesTheChecksumsOfDpkg(t *testing.T) {
	t.Parallel()

	dir := debianTree(t)

	tests := []struct {
		stdout, stderr string
		args           []string
		status         int
	}{
		{
			args:   nil,
			stdout: "coreutils=9.7-3: /usr/bin/ls: content changed\n",
			stderr: "5 paths of 5 packages checked, 1 path of 1 package differs, 2 paths of configuration files " +
				"or filtered out by dpkg left out, 1 file of 1 package without a recorded checksum\n",
			status: cli.ExitFound,
		},
		{
			args:   []string{protectedFlag, "bash"},
			stdout: "bash=5.2.37-2: /etc/bash.bashrc: content changed\n",
			stderr: "2 paths of 1 package checked, 1 path of 1 package differs, 1 path of configuration files " +
				"or filtered out by dpkg left out\n",
			status: cli.ExitFound,
		},
		{
			args: []string{"libc6:i386", "plai?"}, stdout: "",
			stderr: "2 paths of 2 packages checked, 1 file of 1 package without a recorded checksum\n",
			status: cli.ExitOK,
		},
		{
			args:   []string{"nothere"},
			stdout: "",
			stderr: "no installed package matches nothere\n",
			status: cli.ExitUsage,
		},
		{args: []string{"libc6:arm64"}, stdout: "", stderr: "no installed package matches libc6:arm64\n", status: 2},
	}

	for _, test := range tests {
		var stdout, stderr bytes.Buffer

		status := Run(t.Context(), append([]string{rootFlag, dir}, test.args...), &stdout, &stderr)
		if status != test.status || stdout.String() != test.stdout ||
			stderr.String() != command+": "+strings.TrimPrefix(test.stderr, command+": ") {
			t.Errorf("glus qcheck %q = %d, %q, %q; want %d, %q, %q", test.args, status, stdout.String(),
				stderr.String(), test.status, test.stdout, command+": "+test.stderr)
		}
	}
}

// The administrator edited the configuration file of conf1, and then moved it away for one of their own: it stays
// a configuration file.
func TestQcheckLeavesOutADivertedConfigurationFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")
	vdbtest.File(t, dir, "/etc/conf1/a.conf", "shipped\n")

	conf := dpkgtest.New("conf1", "1.0")
	conf.Conffiles = []string{"/etc/conf1/a.conf"}
	dpkgtest.Install(t, dir, conf, "/etc/conf1/a.conf")
	vdbtest.File(t, dir, "/etc/conf1/a.conf.orig", "edited\n")
	vdbtest.File(t, dir, "/etc/conf1/a.conf", "local\n")
	dpkgtest.Divert(t, dir, "/etc/conf1/a.conf", "/etc/conf1/a.conf.orig", ":")

	for _, test := range []struct {
		stdout string
		args   []string
	}{
		{args: nil, stdout: ""},
		{args: []string{protectedFlag}, stdout: "conf1=1.0: /etc/conf1/a.conf.orig: content changed\n"},
	} {
		var stdout, stderr bytes.Buffer

		Run(t.Context(), append([]string{rootFlag, dir}, test.args...), &stdout, &stderr)

		if stdout.String() != test.stdout {
			t.Errorf("glus qcheck %q = %q, %q; want %q", test.args, stdout.String(), stderr.String(), test.stdout)
		}
	}
}
