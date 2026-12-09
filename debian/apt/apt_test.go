package apt_test

import (
	"bytes"
	"embed"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// outputs are the outputs of apt-get -s dist-upgrade in the container images of Debian 13, Ubuntu 24.04 and Ubuntu
// 18.04, and of apt-get -s autoremove in Debian 13.
//
//go:embed testdata/*.txt
var outputs embed.FS

func read(t *testing.T, name string) apt.Plan {
	t.Helper()

	output, err := outputs.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	plan, err := apt.ReadSimulation(bytes.NewReader(output))
	if err != nil {
		t.Fatal(err)
	}

	return plan
}

func TestReadSimulationOfTheReleases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		first    string
		upgrades int
		security int
	}{
		{
			name:     "debian-13-dist-upgrade.txt",
			first:    "Inst libc6 2.41-12+deb13u5 -> 2.41-12+deb13u6 [amd64] Debian-Security:13/stable-security",
			upgrades: 7, security: 7,
		},
		{
			name: "ubuntu-24.04-dist-upgrade.txt",
			first: "Inst bsdutils 1:2.39.3-9ubuntu6.6 -> 1:2.39.3-9ubuntu6.7 [amd64] " +
				"Ubuntu:24.04/noble-updates Ubuntu:24.04/noble-security",
			upgrades: 11, security: 11,
		},
		{
			name:     "ubuntu-18.04-dist-upgrade.txt",
			first:    "Inst base-files 10.1ubuntu2.11 -> 10.1ubuntu2.12 [amd64] Ubuntu:18.04/bionic-updates",
			upgrades: 1, security: 0,
		},
	}

	for _, test := range tests {
		plan := read(t, test.name)
		upgrades := plan.Upgrades()

		security := 0

		for _, upgrade := range upgrades {
			if upgrade.Security() {
				security++
			}
		}

		if len(upgrades) != test.upgrades || security != test.security {
			t.Fatalf("%s: %d upgrades, %d of security; want %d, %d", test.name, len(upgrades), security,
				test.upgrades, test.security)
		}

		if first := describe(upgrades[0]); first != test.first {
			t.Errorf("%s: the first upgrade is %q; want %q", test.name, first, test.first)
		}

		if len(plan.Actions) != 2*test.upgrades {
			t.Errorf("%s: %d actions; want %d", test.name, len(plan.Actions), 2*test.upgrades)
		}
	}
}

func describe(action apt.Action) string {
	return action.Kind + " " + action.Name + " " + action.Old + " -> " + action.New + " [" + action.Architecture + "] " +
		strings.Join(
			action.Archives,
			" ",
		)
}

func TestReadSimulationOfARemoval(t *testing.T) {
	t.Parallel()

	plan := read(t, "debian-13-autoremove.txt")

	if len(plan.Actions) != 7 || len(plan.Upgrades()) != 0 ||
		describe(plan.Actions[0]) != "Remv cowsay 3.03+dfsg2-8 ->  [] " {
		t.Fatalf("ReadSimulation() = %+v", plan)
	}
}

func TestReadSimulationListsWhatItLeaves(t *testing.T) {
	t.Parallel()

	output := `The following packages have been kept back:
  linux-image-generic linux-headers-generic
  linux-generic
The following upgrades have been deferred due to phasing:
  update-manager-core
The following packages will be upgraded:
  libc6
1 upgraded, 0 newly installed, 0 to remove and 4 not upgraded.
Inst libc6 [2.39-0ubuntu8.12] (2.39-0ubuntu8.13 Ubuntu:24.04/noble-updates [amd64]) []
Inst newpkg (1.0-1 Ubuntu:24.04/noble [all])
`

	plan, err := apt.ReadSimulation(strings.NewReader(output))
	if err != nil {
		t.Fatal(err)
	}

	kept := []string{"linux-image-generic", "linux-headers-generic", "linux-generic"}
	if !slices.Equal(plan.KeptBack, kept) || !slices.Equal(plan.Deferred, []string{"update-manager-core"}) {
		t.Errorf("ReadSimulation() kept back %q and deferred %q", plan.KeptBack, plan.Deferred)
	}

	if len(plan.Actions) != 2 || describe(plan.Actions[1]) != "Inst newpkg  -> 1.0-1 [all] Ubuntu:24.04/noble" ||
		plan.Actions[0].Security() {
		t.Errorf("ReadSimulation() actions = %+v", plan.Actions)
	}
}

func TestParseActionRejectsMalformedLines(t *testing.T) {
	t.Parallel()

	for _, line := range []string{"Inst", "Inst foo [1.0", "Inst foo [1.0] (2.0 Debian:13/stable [amd64]"} {
		_, err := apt.ParseAction(line)
		if !errors.Is(err, apt.ErrMalformed) {
			t.Errorf("ParseAction(%q) error = %v; want ErrMalformed", line, err)
		}
	}
}

func TestLockBusy(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)\n":        true,
		"E: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?": true,
		"E: Could not get lock /var/lib/dpkg/lock - open (11: Resource temporarily unavailable)\n" +
			"E: Unable to lock the administration directory (/var/lib/dpkg/), is another process using it?": true,
		"E: Unable to lock directory /var/lib/apt/lists/":                            true,
		"dpkg: error: dpkg frontend lock was locked by another process with pid 812": true,
		"E: Unable to locate package nothere":                                        false,
		"W: Could not get lock, only a warning":                                      false,
		// apt-get run without root.
		"E: Could not open lock file /var/lib/dpkg/lock-frontend - open (13: Permission denied)\n" +
			"E: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), are you root?\n": false,
		"E: Could not open lock file /var/lib/apt/lists/lock - open (13: Permission denied)\n" +
			"E: Unable to lock directory /var/lib/apt/lists/\n": false,
	}

	for output, want := range tests {
		if got := apt.LockBusy(output); got != want {
			t.Errorf("LockBusy(%q) = %v; want %v", output, got, want)
		}
	}

	errs := apt.Errors("Reading package lists...\nE: Unable to locate package nothere\nE: second  \n")
	if !slices.Equal(errs, []string{"Unable to locate package nothere", "second"}) {
		t.Errorf("Errors() = %q", errs)
	}
}

func TestListsFailed(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		// apt-get update without a network: it exits 0.
		"Reading package lists...\n" +
			"W: Failed to fetch http://deb.debian.org/debian/dists/trixie/InRelease  Temporary failure resolving\n" +
			"W: Some index files failed to download. They have been ignored, or old ones used instead.\n": true,
		"Hit:1 http://deb.debian.org/debian trixie InRelease\nReading package lists...\n": false,
		"W: Target Packages (main/binary-amd64/Packages) is configured multiple times\n":  false,
	}

	for output, want := range tests {
		if got := apt.ListsFailed(output); got != want {
			t.Errorf("ListsFailed(%q) = %v; want %v", output, got, want)
		}
	}
}

func FuzzParseAction(f *testing.F) {
	f.Add("Inst libc6 [2.41-12+deb13u5] (2.41-12+deb13u6 Debian-Security:13/stable-security [amd64])")
	f.Add("Remv cowsay [3.03+dfsg2-8]")
	f.Add("Inst newpkg (1.0-1 Ubuntu:24.04/noble, Ubuntu:24.04/noble-security [all]) []")

	f.Fuzz(func(t *testing.T, line string) {
		action, err := apt.ParseAction(line)
		if err != nil {
			return
		}

		if !strings.HasPrefix(line, action.Kind+" "+action.Name) {
			t.Fatalf("ParseAction(%q) = %+v", line, action)
		}
	})
}

func TestAutoInstalledReadsTheExtendedStates(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	auto, err := apt.AutoInstalled(vdbtest.Root(t, dir))
	if err != nil || len(auto) != 0 {
		t.Errorf("AutoInstalled() without the file = %v, %v", auto, err)
	}

	vdbtest.File(t, dir, apt.ExtendedStates, "Package: libgdbm6t64\nArchitecture: amd64\nAuto-Installed: 1\n\n"+
		"Package: nano\nArchitecture: amd64\nAuto-Installed: 0\n\n"+
		"Package: libc6\nArchitecture: i386\nAuto-Installed: 1\n")

	auto, err = apt.AutoInstalled(vdbtest.Root(t, dir))
	if want := map[string]bool{"libgdbm6t64:amd64": true, "libc6:i386": true}; err != nil || !maps.Equal(auto, want) {
		t.Errorf("AutoInstalled() = %v, %v; want %v", auto, err, want)
	}

	vdbtest.File(t, dir, apt.ExtendedStates, "Package: nano\nnot a field\n")

	_, err = apt.AutoInstalled(vdbtest.Root(t, dir))
	if err == nil || !strings.Contains(err.Error(), apt.ExtendedStates) {
		t.Errorf("AutoInstalled() of a malformed file = %v", err)
	}
}
