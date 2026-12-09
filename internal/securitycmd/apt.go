package securitycmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

// errRootOnDebian refuses --root on Debian and Ubuntu, where apt-get tells the upgrades of the running system.
var errRootOnDebian = errors.New("--root is only for Gentoo: apt-get tells the upgrades of the running system")

// aptReport is what glus security tells on Debian and Ubuntu.
type aptReport struct {
	Packages []aptPackage `json:"packages"`
	// Others are the origins of the archives without security archives, such as Proxmox's, that offer upgrades.
	Others []string `json:"others"`
	// Upgradable counts the installed packages that have upgrades.
	Upgradable int `json:"upgradable"`
}

// aptPackage is an installed package that a security archive offers an upgrade of.
type aptPackage struct {
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Upgrade   string `json:"upgrade"`
	// Archive is the security archive, as origin:version/suite.
	Archive string `json:"archive"`
	// Held tells that the administrator holds the package at its version, which glus update does not upgrade.
	Held bool `json:"held"`
}

// runApt tells the security upgrades of the system at root, a Debian or Ubuntu that apt-get runs.
func runApt(ctx context.Context, root *fsroot.Root, asJSON bool, stdout, stderr io.Writer) int {
	plan, err := simulate(ctx)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	held, err := heldPackages(ctx, root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	checked := securityUpgrades(plan, held)
	status := cli.CheckStatus(false, len(checked.Packages) > 0)

	if asJSON {
		return cli.WriteJSON(stdout, stderr, command, checked, status)
	}

	return cli.Report(stdout, stderr, describeApt(checked), summaryApt(checked), status)
}

// simulate asks apt-get what an upgrade of every package would do, those that are held or that Ubuntu phases in
// too. It takes no lock, as it changes nothing, and runs in the C locale, whose words ReadSimulation reads.
func simulate(ctx context.Context) (apt.Plan, error) {
	var none apt.Plan

	program := exec.CommandContext(ctx, "apt-get", "-s", "-q", "-o", "Debug::NoLocking=1",
		"-o", "APT::Get::Always-Include-Phased-Updates=1", "--ignore-hold", "dist-upgrade")

	var errOut bytes.Buffer

	program.Env = append(os.Environ(), "LC_ALL=C")
	program.Stderr = &errOut

	output, err := program.Output()
	if err != nil {
		if errs := apt.Errors(errOut.String()); len(errs) > 0 {
			return none, fmt.Errorf("apt-get -s dist-upgrade: %w: %s", err, errs[0])
		}

		return none, fmt.Errorf("apt-get -s dist-upgrade: %w", err)
	}

	plan, err := apt.ReadSimulation(bytes.NewReader(output))
	if err != nil {
		return none, fmt.Errorf("read apt-get -s dist-upgrade: %w", err)
	}

	return plan, nil
}

// heldPackages are the packages that the administrator holds, by name and by name:architecture, as apt-get names
// those of other architectures.
func heldPackages(ctx context.Context, root *fsroot.Root) (map[string]bool, error) {
	database, err := dpkg.Open(root)
	if err != nil {
		return nil, err
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	held := map[string]bool{}

	for _, pkg := range packages {
		if pkg.Held() {
			held[pkg.Name], held[pkg.Name+":"+pkg.Architecture] = true, true
		}
	}

	return held, nil
}

// securityUpgrades are the upgrades of plan that a security archive offers, and the origins of the other archives
// that tell no security fixes.
func securityUpgrades(plan apt.Plan, held map[string]bool) aptReport {
	checked := aptReport{Packages: []aptPackage{}, Others: []string{}, Upgradable: 0}

	for _, action := range plan.Upgrades() {
		// A package installed anew, as the kernel of a new ABI, comes with the upgrade of another.
		if action.Old == "" {
			continue
		}

		checked.Upgradable++

		archive, found := securityArchive(action)
		if found {
			checked.Packages = append(checked.Packages, aptPackage{
				Package: action.Name, Installed: action.Old, Upgrade: action.New, Archive: archive,
				Held: held[action.Name],
			})

			continue
		}

		for _, archive := range action.Archives {
			origin, _, _ := strings.Cut(archive, ":")
			if !distribution(origin) && !slices.Contains(checked.Others, origin) {
				checked.Others = append(checked.Others, origin)
			}
		}
	}

	return checked
}

// securityArchive is the first of the archives of action that is a security archive.
func securityArchive(action apt.Action) (string, bool) {
	for _, archive := range action.Archives {
		single := action
		single.Archives = []string{archive}

		if single.Security() {
			return archive, true
		}
	}

	return "", false
}

// distribution tells whether origin is an archive of Debian or Ubuntu, which have security archives.
func distribution(origin string) bool {
	return strings.HasPrefix(origin, "Debian") || strings.HasPrefix(origin, "Ubuntu")
}

// describeApt is a line for each package that a security archive offers an upgrade of.
func describeApt(checked aptReport) string {
	lines := make([]string, 0, len(checked.Packages))

	for _, pkg := range checked.Packages {
		line := pkg.Package + ": " + pkg.Installed + ": upgrade to " + pkg.Upgrade + " of " + pkg.Archive
		if pkg.Held {
			line += "; held at its version, which glus update keeps"
		}

		lines = append(lines, line+"\n")
	}

	return strings.Join(lines, "")
}

// summaryApt tells how many of the upgradable packages have security upgrades, and the other archives that tell
// none.
func summaryApt(checked aptReport) string {
	verb := " have security upgrades\n"
	if len(checked.Packages) == 1 {
		verb = " has a security upgrade\n"
	}

	text := command + ": " + strconv.Itoa(len(checked.Packages)) + " of " +
		cli.Plural(checked.Upgradable, "upgradable package", "upgradable packages") + verb

	if len(checked.Others) > 0 {
		text += command + ": the archives of " + strings.Join(checked.Others, ", ") + " tell no security upgrades: " +
			"glus update installs theirs with the rest\n"
	}

	return text
}
