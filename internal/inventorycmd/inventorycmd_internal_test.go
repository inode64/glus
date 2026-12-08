package inventorycmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	makeConf = "/etc/portage/make.conf"
	openssl  = "dev-libs/openssl-3.5.4"
)

// newSystem is a system with the amd64 profile of portagetest, flags in make.conf, a world file with a set, and two
// installed packages, one of them built with some of its USE flags.
func newSystem(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(makeConf, "CFLAGS=\"-O2 -pipe\"\nCXXFLAGS=\"${CFLAGS}\"\nLDFLAGS=\"-Wl,-O1\"\n")
	tree.File(config.WorldFile, "# kept by hand\napp-editors/vim\n\nnet-misc/openssh\n")
	tree.File(config.WorldSetsFile, "@kernels\n")
	tree.File(kernels.RunningFile, "6.12.58-gentoo\n")
	tree.Installed(openssl, "0/3", map[string]string{
		"IUSE": "+asm -fips test ktls", "USE": "abi_x86_64 amd64 asm ktls", "BUILD_TIME": "1765000000",
		"CHOST": "x86_64-pc-linux-gnu",
	})
	tree.Installed("app-editors/vim-9.1", "0", nil)

	return tree
}

func runInventory(t *testing.T, dir string, asJSON bool) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), options{root: dir, asJSON: asJSON}, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestInventoryTellsTheSystemAndItsPackages(t *testing.T) {
	t.Parallel()

	tree := newSystem(t)

	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := runInventory(t, tree.Dir, false)
	want := "Host: " + host + "\nKernel: 6.12.58-gentoo\nProfile: " + portagetest.Profile + "\n" +
		"CHOST: x86_64-pc-linux-gnu\nARCH: amd64\nCFLAGS: -O2 -pipe\nCXXFLAGS: -O2 -pipe\nLDFLAGS: -Wl,-O1\n" +
		"ACCEPT_KEYWORDS: amd64\nWorld: 2 packages, 1 set\nPackages: 2\n" +
		"  app-editors/vim-9.1:0::gentoo\n  " + openssl + ":0/3::gentoo\n"

	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("inventory = %d, stderr %q, stdout:\n%s\nwant:\n%s", status, stderr, stdout, want)
	}

	status, stdout, _ = runInventory(t, tree.Dir, true)

	var report inventory

	world := []string{"app-editors/vim", "net-misc/openssh"}

	err = json.Unmarshal([]byte(stdout), &report)
	if err != nil || status != cli.ExitOK || !slices.Equal(report.World, world) ||
		!slices.Equal(report.WorldSets, []string{"@kernels"}) || len(report.Packages) != 2 {
		t.Fatalf("inventory --json = %d, %+v, %v", status, report, err)
	}

	if got := report.Packages[1]; got.Package != openssl || got.Slot != "0/3" || got.BuildTime != 1765000000 ||
		!slices.Equal(got.USE, []string{"asm", "ktls"}) || report.Packages[0].USE == nil {
		t.Errorf("packages %+v", report.Packages)
	}
}

// Without the repositories, as when they are not mounted, the profile is where its link leads, and the variables
// are those of make.conf, with the CHOST of the packages.
func TestInventoryWithoutTheRepositories(t *testing.T) {
	t.Parallel()

	tree := newSystem(t)

	err := os.RemoveAll(filepath.Join(tree.Dir, portagetest.MainLocation))
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := runInventory(t, tree.Dir, false)
	if status != cli.ExitOK || stderr != "" || !strings.Contains(stdout, "\nProfile: "+portagetest.Profile+"\n") ||
		!strings.Contains(stdout, "\nCHOST: x86_64-pc-linux-gnu\nARCH: \nCFLAGS: -O2 -pipe\n") {
		t.Errorf("inventory = %d, stderr %q, stdout:\n%s", status, stderr, stdout)
	}

	err = os.Chmod(filepath.Join(tree.Dir, config.WorldFile), 0)
	if err != nil {
		t.Fatal(err)
	}

	if os.Getuid() == 0 {
		return
	}

	status, _, stderr = runInventory(t, tree.Dir, true)
	if status != cli.ExitIncomplete || !strings.Contains(stderr, "glus inventory: ") ||
		!strings.Contains(stderr, "permission denied") {
		t.Errorf("an unreadable world: %d, %q", status, stderr)
	}
}

func TestInventoryArguments(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	if status := Run(t.Context(), []string{"extra"}, &stdout, &stderr); status != cli.ExitUsage {
		t.Errorf("extra: %d", status)
	}

	stdout.Reset()

	if status := Run(t.Context(), []string{"--help"}, &stdout, &stderr); status != cli.ExitOK ||
		!strings.HasPrefix(stdout.String(), "usage: glus inventory [--json]\n") {
		t.Errorf("--help: %d %q", status, stdout.String())
	}
}
