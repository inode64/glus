package querycmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	coreutils  = "coreutils"
	libcPath   = "/usr/lib/x86_64-linux-gnu/libc.so.6"
	lsPath     = "/usr/bin/ls"
	lsReal     = "/usr/bin/ls.real"
	oldConf    = "/etc/old.conf"
	listAnswer = "coreutils=9.4-3ubuntu6\nlibc6:amd64=2.39-0ubuntu8\nmytool=1.0\nold=1.0 (config-files)\n"
)

// ubuntu is an Ubuntu 24.04 whose mytool diverts the ls of coreutils, and that keeps the configuration of a
// removed package.
func ubuntu(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n")
	vdbtest.File(t, dir, libcPath, "libc")
	vdbtest.File(t, dir, lsReal, "coreutils ls")
	vdbtest.File(t, dir, lsPath, "mytool ls")
	vdbtest.File(t, dir, oldConf, "kept\n")

	libc := dpkgtest.New("libc6", "2.39-0ubuntu8")
	libc.MultiArch, libc.InstalledSize = "same", 13000
	dpkgtest.Install(t, dir, libc, "/usr", "/usr/lib", "/usr/lib/x86_64-linux-gnu", libcPath)

	tools := dpkgtest.New(coreutils, "9.4-3ubuntu6")
	tools.Depends, tools.InstalledSize = "libc6 (>= 2.34)", 7000
	dpkgtest.Install(t, dir, tools, "/usr", "/usr/bin", lsPath)

	mytool := dpkgtest.New("mytool", "1.0")
	mytool.Depends, mytool.InstalledSize = "coreutils | busybox, libc6:any", 20
	dpkgtest.Install(t, dir, mytool, "/usr", "/usr/bin", lsPath)
	dpkgtest.Divert(t, dir, lsPath, lsReal, "mytool")

	old := dpkgtest.New("old", "1.0")
	old.Status, old.Conffiles, old.InstalledSize = "deinstall ok config-files", []string{oldConf}, 900
	dpkgtest.Install(t, dir, old, oldConf)

	return dir
}

func TestQueryOnDebian(t *testing.T) {
	t.Parallel()

	dir := ubuntu(t)

	tests := []struct {
		name   string
		want   string
		errors string
		args   []string
		status int
	}{
		{name: listQuestion, args: []string{listQuestion}, want: listAnswer, errors: "", status: cli.ExitOK},
		{
			name: "list by name", args: []string{listQuestion, "lib*:amd64", "nothere"}, status: cli.ExitFound,
			want: "libc6:amd64=2.39-0ubuntu8\n", errors: command + ": no installed package matches nothere\n",
		},
		{
			name: belongsQuestion, args: []string{belongsQuestion, lsPath, lsReal}, status: cli.ExitOK, errors: "",
			want: "mytool=1.0: " + lsPath + "\ncoreutils=9.4-3ubuntu6: " + lsReal + "\n",
		},
		{
			name: filesQuestion, args: []string{filesQuestion, typeFlag, "obj", coreutils}, status: cli.ExitOK,
			want: lsReal + "\n", errors: "",
		},
		{
			name: sizeQuestion, args: []string{sizeQuestion}, status: cli.ExitOK, errors: "",
			want: "  12.7M  libc6:amd64=2.39-0ubuntu8 (1 file)\n   6.8M  coreutils=9.4-3ubuntu6 (1 file)\n" +
				"  20.0K  mytool=1.0 (1 file)\n      5  old=1.0 (1 file)\n4 packages, 19.6M\n",
		},
		{
			name: dependsQuestion, args: []string{dependsQuestion, "libc6", coreutils, "old"}, status: cli.ExitFound,
			want: "coreutils=9.4-3ubuntu6: libc6 (>= 2.34) (Depends)\n" +
				"mytool=1.0: coreutils (Depends, among alternatives)\nmytool=1.0: libc6:any (Depends)\n",
			errors: command + ": no installed package depends on old\n",
		},
		{
			name: usesQuestion, args: []string{usesQuestion, coreutils}, status: cli.ExitUsage, want: "",
			errors: command + ": " + errUsesOnDebian.Error() + "\n",
		},
	}

	for _, test := range tests {
		status, stdout, stderr := query(t, append([]string{rootFlag, dir}, test.args...)...)
		if test.status == cli.ExitUsage {
			stderr, _, _ = strings.Cut(stderr, "\n")
			stderr += "\n"
		}

		if status != test.status || stdout != test.want || stderr != test.errors {
			t.Errorf("%s = %d, %q, %q; want %d, %q, %q", test.name, status, stdout, stderr, test.status,
				test.want, test.errors)
		}
	}
}

func TestQueryOnDebianAsJSON(t *testing.T) {
	t.Parallel()

	status, stdout, stderr := query(t, rootFlag, ubuntu(t), jsonFlag, listQuestion, "mytool")

	var answer struct {
		Packages []packageReport `json:"packages"`
	}

	err := json.Unmarshal([]byte(stdout), &answer)
	if err != nil || status != cli.ExitOK || stderr != "" || len(answer.Packages) != 1 ||
		answer.Packages[0].Package != "mytool=1.0" {
		t.Errorf("list --json = %d, %q, %q, %v", status, stdout, stderr, err)
	}
}
