package securitycmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// simulation is what apt-get -s dist-upgrade tells of an Ubuntu 24.04 with a Proxmox archive: openssl and nano
// have security upgrades, curl and pve-manager others, and a new kernel comes from the security archive.
const simulation = `Reading package lists...
Inst openssl [3.0.13-0ubuntu3.4] (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [amd64])
Inst nano [7.2-2build1] (7.2-2ubuntu0.1 Ubuntu:24.04/noble-security [amd64])
Inst curl [8.5.0-2ubuntu10.5] (8.5.0-2ubuntu10.6 Ubuntu:24.04/noble-updates [amd64])
Inst pve-manager [9.0.1] (9.0.2 Proxmox:9/trixie [amd64])
Inst linux-image-6.8.0-90-generic (6.8.0-90.91 Ubuntu:24.04/noble-security [amd64])
Conf openssl (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [amd64])
`

// debianTree is an Ubuntu 24.04 whose administrator holds nano.
func debianTree(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n")

	nano := dpkgtest.New("nano", "7.2-2build1")
	nano.Status = "hold ok installed"
	dpkgtest.Install(t, dir, nano)
	dpkgtest.Install(t, dir, dpkgtest.New("openssl", "3.0.13-0ubuntu3.4"))

	return dir
}

func TestSecurityOnDebianTellsTheUpgradesOfSecurityArchives(t *testing.T) {
	fakes := t.TempDir()
	called := filepath.Join(fakes, "called")
	fakeprogram.Write(t, fakes, "apt-get", `echo "$LC_ALL $*" >`+called+"\ncat <<'EOF'\n"+simulation+"EOF")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := vdbtest.Root(t, debianTree(t))

	var stdout, stderr bytes.Buffer

	status := runApt(t.Context(), root, false, &stdout, &stderr)

	want := "openssl: 3.0.13-0ubuntu3.4: upgrade to 3.0.13-0ubuntu3.5 of Ubuntu:24.04/noble-security\n" +
		"nano: 7.2-2build1: upgrade to 7.2-2ubuntu0.1 of Ubuntu:24.04/noble-security; held at its version, " +
		"which glus update keeps\n"
	notes := command + ": 2 of 4 upgradable packages have security upgrades\n" +
		command + ": the archives of Proxmox tell no security upgrades: glus update installs theirs with the rest\n"

	if status != cli.ExitFound || stdout.String() != want || stderr.String() != notes {
		t.Errorf("glus security = %d, %q, %q; want %d, %q, %q", status, stdout.String(), stderr.String(),
			cli.ExitFound, want, notes)
	}

	content, err := vdbtest.Root(t, fakes).ReadFile("/called")
	if err != nil {
		t.Fatal(err)
	}

	args := "C -s -q -o Debug::NoLocking=1 -o APT::Get::Always-Include-Phased-Updates=1 --ignore-hold dist-upgrade\n"
	if string(content) != args {
		t.Errorf("apt-get ran with %q; want %q", content, args)
	}

	stdout.Reset()

	status = runApt(t.Context(), root, true, &stdout, &stderr)

	var checked aptReport

	err = json.Unmarshal(stdout.Bytes(), &checked)
	if err != nil || status != cli.ExitFound || len(checked.Packages) != 2 || !checked.Packages[1].Held ||
		checked.Upgradable != 4 || strings.Join(checked.Others, " ") != "Proxmox" {
		t.Errorf("glus security --json = %d, %s, %v", status, stdout.String(), err)
	}
}

func TestSecurityOnDebianTellsWhyAptFailed(t *testing.T) {
	fakes := t.TempDir()
	fakeprogram.Write(t, fakes, "apt-get", "echo 'E: The package lists are corrupt' >&2\nexit 100")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))

	var stdout, stderr bytes.Buffer

	status := runApt(t.Context(), vdbtest.Root(t, debianTree(t)), false, &stdout, &stderr)
	if status != cli.ExitIncomplete || !strings.Contains(stderr.String(), "The package lists are corrupt") {
		t.Errorf("glus security = %d, %q; want %d and the error of apt-get", status, stderr.String(),
			cli.ExitIncomplete)
	}
}

func TestSecurityOnDebianRefusesAnotherRoot(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, debianTree(t)}, &stdout, &stderr)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), errRootOnDebian.Error()) {
		t.Errorf("glus security --root = %d, %q; want %d and %q", status, stderr.String(), cli.ExitUsage,
			errRootOnDebian)
	}
}

func TestSecurityOnDebianRefusesTheBuildTimes(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), []string{rootFlag, debianTree(t), "-t"}, &stdout, &stderr)
	if status != cli.ExitUsage || stderr.String() != "glus security: "+errTimesOnDebian.Error()+"\n" {
		t.Errorf("glus security -t = %d, %q; want %d and %q", status, stderr.String(), cli.ExitUsage,
			errTimesOnDebian)
	}
}

func TestSecurityHeldIsScopedByArchitectureAndSkipsEmptyOrigin(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n")

	heldForeign := dpkgtest.New("libssl3", "3.0-1")
	heldForeign.Architecture, heldForeign.MultiArch, heldForeign.Status = "i386", "same", "hold ok installed"
	dpkgtest.Install(t, dir, heldForeign)

	native := dpkgtest.New("libssl3", "3.0-1")
	native.Architecture, native.MultiArch = "amd64", "same"
	dpkgtest.Install(t, dir, native)

	held, err := heldPackages(t.Context(), vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	plan, err := apt.ReadSimulation(strings.NewReader(
		"Inst libssl3 [3.0-1] (3.0-2 Ubuntu:24.04/noble-security [amd64])\n" +
			"Inst libssl3:i386 [3.0-1] (3.0-2 Ubuntu:24.04/noble-security [i386])\n" +
			"Inst custom [1.0] (1.1 :1/custom [amd64])\n",
	))
	if err != nil {
		t.Fatal(err)
	}

	got := securityUpgrades(plan, held)
	if len(got.Packages) != 2 || got.Packages[0].Held || !got.Packages[1].Held || len(got.Others) != 0 {
		t.Fatalf("securityUpgrades = %+v; want amd64 unheld, i386 held, no empty origin", got)
	}
}
