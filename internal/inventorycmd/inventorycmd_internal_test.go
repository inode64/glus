package inventorycmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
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

// A make.conf that Portage does not read either leaves no variables to tell.
func TestInventoryTellsAConfigurationItCannotRead(t *testing.T) {
	t.Parallel()

	tree := newSystem(t)
	tree.File(makeConf, "CFLAGS=\"-O2 -pipe\n")

	status, stdout, stderr := runInventory(t, tree.Dir, false)
	if status != cli.ExitIncomplete || !strings.HasPrefix(stderr, "glus inventory: ") ||
		!strings.Contains(stderr, makeConf) || !strings.Contains(stdout, "\nPackages: 2\n") {
		t.Errorf("inventory = %d, stderr %q, stdout:\n%s", status, stderr, stdout)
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

func TestInventoryOnDebian(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\n"+
		"VERSION_CODENAME=noble\nPRETTY_NAME=\"Ubuntu 24.04.3 LTS\"\n")
	vdbtest.File(t, dir, kernels.RunningFile, "6.8.0-90-generic\n")
	vdbtest.File(t, dir, apt.ExtendedStates, "Package: libc6\nArchitecture: i386\nAuto-Installed: 1\n\n"+
		"Package: tzdata\nArchitecture: amd64\nAuto-Installed: 1\n")

	nano := dpkgtest.New("nano", "7.2-2")
	nano.Status = "hold ok installed"
	libc6 := dpkgtest.New("libc6", "2.39-0ubuntu8")
	libc6.Architecture, libc6.MultiArch = "i386", "same"
	tzdata := dpkgtest.New("tzdata", "2025b-0ubuntu0.24.04")
	tzdata.Architecture = "all"
	removed := dpkgtest.New("oldpkg", "1.0-1")
	removed.Status = "deinstall ok config-files"

	for _, pkg := range []dpkgtest.Package{dpkgtest.New("dpkg", "1.22.6ubuntu6"), libc6, nano, removed, tzdata} {
		dpkgtest.Install(t, dir, pkg)
	}

	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := runInventory(t, dir, false)
	want := "Host: " + host + "\nKernel: 6.8.0-90-generic\nDistribution: Ubuntu 24.04.3 LTS\n" +
		"Release: ubuntu 24.04 noble\nArchitecture: amd64\nPackages: 4, 2 asked for, 1 held\n" +
		"  dpkg=1.22.6ubuntu6 [manual]\n  libc6:i386=2.39-0ubuntu8\n  nano=7.2-2 [manual held]\n" +
		"  tzdata=2025b-0ubuntu0.24.04\n"

	if status != cli.ExitOK || stdout != want || stderr != "" {
		t.Fatalf("inventory = %d, stderr %q, stdout:\n%s\nwant:\n%s", status, stderr, stdout, want)
	}

	status, stdout, _ = runInventory(t, dir, true)

	var report dpkgInventory

	err = json.Unmarshal([]byte(stdout), &report)
	if err != nil || status != cli.ExitOK || report.Codename != "noble" || report.Arch != "amd64" ||
		len(report.Packages) != 4 || strings.Contains(stdout, `"profile"`) {
		t.Errorf("inventory --json = %d, %+v, %v", status, report, err)
	}

	if want := `{"package":"nano","version":"7.2-2","architecture":"amd64","manual":true,"held":true}`; !strings.Contains(
		stdout,
		want,
	) {
		t.Errorf("inventory --json lacks %s:\n%s", want, stdout)
	}
}

func TestInventoryHandlesChainedProfileDirectoryAndEmptySlotRepo(t *testing.T) {
	t.Parallel()

	tree := newSystem(t)
	// Replace make.profile with a chained symlink pointing to the profile under /profiles/.
	linkPath := filepath.Join(tree.Dir, "etc", "portage", "make.profile")

	err := os.Remove(linkPath)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, tree.Dir, "/etc/portage/active-profile",
		"../../var/db/repos/gentoo/profiles/"+portagetest.Profile)
	vdbtest.Link(t, tree.Dir, "/etc/portage/make.profile", "active-profile")

	// Package with empty SLOT and empty repository.
	vdbtest.Install(t, tree.Dir, "app-misc/bare-1", "")

	err = os.Remove(filepath.Join(tree.Dir, "var", "db", "pkg", "app-misc", "bare-1", "repository"))
	if err != nil {
		t.Fatal(err)
	}

	status, stdout, stderr := runInventory(t, tree.Dir, false)
	if status != cli.ExitOK || stderr != "" {
		t.Fatalf("inventory = %d, stderr %q", status, stderr)
	}

	if !strings.Contains(stdout, "Profile: "+portagetest.Profile+"\n") {
		t.Errorf("chained profile not resolved:\n%s", stdout)
	}

	if !strings.Contains(stdout, "  app-misc/bare-1\n") || strings.Contains(stdout, "app-misc/bare-1:") {
		t.Errorf("empty slot/repo malformed:\n%s", stdout)
	}
}
