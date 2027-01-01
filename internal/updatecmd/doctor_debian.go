package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/inode64/glus/debian/apt"
	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

// aptLists is where apt keeps the package lists, with the Release file of each archive that it updated.
const aptLists = "/var/lib/apt/lists"

// errSimulation reports that apt-get could not tell what an upgrade would do.
var errSimulation = errors.New("apt-get -s dist-upgrade failed; run it to see why")

// debianChecks are the checks of a system of Debian or Ubuntu, in the order that the report gives them.
func (d *doctor) debianChecks(ctx context.Context) []finding {
	plan, err := d.simulateUpgrade(ctx)
	// apt keeps back a held package that has a new version: glus update would not upgrade it, and held tells it.
	plan.KeptBack = slices.DeleteFunc(plan.KeptBack, d.isHeld)

	return []finding{
		d.support(), d.lists(), d.lastUpdate(), d.updateHooks(), upgrades(plan, err), securityUpgrades(plan, err),
		d.unfinished(), d.dpkgUpdates(ctx), d.held(), d.removedConfig(), d.unattended(ctx), d.restart(),
		d.postgresql(ctx), d.kernel(), d.boot(), d.freeSpace(),
	}
}

// installedDpkg reads the packages that dpkg knows of in the tree of d.
func (d *doctor) installedDpkg(ctx context.Context) {
	d.packages, d.packagesErr = dpkg.OpenPackages(ctx, d.root)
}

// support tells whether the release still gets security updates, as distro-info-data tells.
func (d *doctor) support() finding {
	const name = "release"

	release := d.sys.release

	support, err := distro.ReadSupport(d.root, release)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return found(name, stateSkipped, "no dates of the releases of "+release.ID, "apt-get install distro-info-data",
			nil)
	case err != nil:
		return unknown(name, err)
	}

	words := cmp.Or(release.PrettyName, release.ID+" "+release.VersionID)

	switch {
	case support.Ends.IsZero():
		return found(name, stateOK, words+", without an end of support yet", "", nil)
	case time.Now().Before(support.Ends):
		return found(name, stateOK, words+", supported until "+support.Ends.Format(time.DateOnly), "", nil)
	}

	summary := words + ", past its support since " + support.Ends.Format(time.DateOnly)
	if time.Now().Before(support.Extended) {
		summary += ", but for the paid one until " + support.Extended.Format(time.DateOnly)
	}

	return found(name, stateAttention, summary, "upgrade to a supported release", nil)
}

// lists tells how old the package lists are, by the newest Release file: apt dates each one as its archive
// published it, as timestamp.chk dates the tree of Portage.
func (d *doctor) lists() finding {
	const name = "lists"

	updated, err := listsTime(d.root)
	if err != nil {
		return unknown(name, err)
	}

	if updated.IsZero() {
		return found(name, stateAttention, "apt has no package lists", syncHint, nil)
	}

	summary := "published " + updated.Format(cli.DateForm) + ", " + ago(time.Since(updated))
	if time.Since(updated) > staleAge {
		return found(name, stateAttention, summary, syncHint, nil)
	}

	return found(name, stateOK, summary, "", nil)
}

// listsTime is when the newest package list was published, in the time of the host, which its administrator reads:
// the zero time without lists.
func listsTime(root *fsroot.Root) (time.Time, error) {
	entries, err := root.ReadDir(aptLists)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, err
	}

	var updated time.Time

	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), "Release") {
			continue
		}

		info, err := entry.Info()
		if err == nil && info.ModTime().After(updated) {
			updated = info.ModTime()
		}
	}

	return updated, nil
}

// simulateUpgrade asks apt-get what glus update would upgrade. It takes no lock, as it changes nothing, and runs in
// the C locale, whose words ReadSimulation reads.
func (d *doctor) simulateUpgrade(ctx context.Context) (apt.Plan, error) {
	env := setenv(d.env, "LC_ALL", "C")

	output, succeeded := runOutput(ctx, env, d.sys.aptGet, "-s", "-q", "-o", "Debug::NoLocking=1", "dist-upgrade")
	if !succeeded {
		return apt.Plan{Actions: nil, KeptBack: nil, Deferred: nil}, errSimulation
	}

	return apt.ReadSimulation(strings.NewReader(output))
}

// upgrades tells the packages that glus update would upgrade, install or remove, and those that apt keeps back or
// whose upgrade Ubuntu phases in.
func upgrades(plan apt.Plan, err error) finding {
	const name = "upgrades"

	if err != nil {
		return unknown(name, err)
	}

	var items, words []string

	upgrades, removals := 0, 0

	for _, action := range plan.Actions {
		switch action.Kind {
		case apt.Install:
			upgrades++

			items = append(items, actionWords(action))
		case apt.Remove, apt.Purge:
			removals++

			items = append(items, action.Name+": removed")
		}
	}

	for _, kept := range plan.KeptBack {
		items = append(items, kept+": kept back")
	}

	words = appendCount(words, upgrades, "package to upgrade or install", "packages to upgrade or install")
	words = appendCount(words, removals, "to remove", "to remove")
	words = appendCount(words, len(plan.KeptBack), "kept back", "kept back")

	if len(words) == 0 {
		summary := "none waits"
		if len(plan.Deferred) > 0 {
			summary += ", but for " + cli.Plural(len(plan.Deferred), "package", "packages") + " that Ubuntu phases in"
		}

		return found(name, stateOK, summary, "", nil)
	}

	return found(name, stateAttention, strings.Join(words, ", "), updateHint, items)
}

// appendCount appends to words the count of what n counts, unless it is 0.
func appendCount(words []string, n int, singular, plural string) []string {
	if n == 0 {
		return words
	}

	return append(words, cli.Plural(n, singular, plural))
}

// actionWords names a package that apt-get would install, with its versions.
func actionWords(action apt.Action) string {
	if action.Old == "" {
		return action.Name + ": " + action.New + ", new"
	}

	return action.Name + ": " + action.Old + " → " + action.New
}

// securityUpgrades tells the upgrades that come from the security archive of the release.
func securityUpgrades(plan apt.Plan, err error) finding {
	const name = "security"

	if err != nil {
		return unknown(name, err)
	}

	var items []string

	for _, action := range plan.Upgrades() {
		if action.Security() {
			items = append(items, actionWords(action))
		}
	}

	return tally(name, "no security upgrade waits", "security upgrade waits", "security upgrades wait", updateHint,
		items)
}

// unfinished tells the packages that dpkg left between two states, as an upgrade that was interrupted does.
func (d *doctor) unfinished() finding {
	const name = "unfinished"

	if d.packagesErr != nil {
		return unknown(name, d.packagesErr)
	}

	var items []string

	for _, pkg := range d.packages {
		if pkg.Unfinished() {
			items = append(items, pkg.ID()+": "+pkg.State)
		}
	}

	return tally(name, "dpkg left no package unfinished", "package left unfinished by dpkg",
		"packages left unfinished by dpkg", maintainHint, items)
}

// dpkgUpdates tells the configuration files with updates that dpkg and ucf set aside.
func (d *doctor) dpkgUpdates(ctx context.Context) finding {
	const name = "etc-update"

	if d.packagesErr != nil {
		return unknown(name, d.packagesErr)
	}

	return pendingUpdates(ctx, name, etcupdate.NewDpkg(d.root, d.packages))
}

// held tells the packages that the administrator holds at their versions, which no upgrade changes.
func (d *doctor) held() finding {
	const name = "held"

	if d.packagesErr != nil {
		return unknown(name, d.packagesErr)
	}

	var items []string

	for _, pkg := range d.packages {
		if pkg.Held() && pkg.Present() {
			items = append(items, pkg.ID())
		}
	}

	if len(items) == 0 {
		return found(name, stateOK, "no package is held", "", nil)
	}

	summary := cli.Plural(len(items), "package is held at its version", "packages are held at their versions")

	return found(name, stateOK, summary, "apt-mark unhold releases a package", items)
}

// isHeld tells whether the package that apt names name, with its architecture when it is not the native one, is
// held.
func (d *doctor) isHeld(name string) bool {
	return slices.ContainsFunc(d.packages, func(pkg dpkg.Package) bool {
		return pkg.Held() && (pkg.Name == name || pkg.Name+":"+pkg.Architecture == name)
	})
}

// removedConfig tells the packages that were removed, as glus clean removes them, but keep their configuration
// files.
func (d *doctor) removedConfig() finding {
	const name = "removed"

	if d.packagesErr != nil {
		return unknown(name, d.packagesErr)
	}

	var items []string

	for _, pkg := range d.packages {
		if pkg.State == dpkg.ConfigFiles {
			items = append(items, pkg.Name)
		}
	}

	if len(items) == 0 {
		return found(name, stateOK, "no removed package keeps its configuration", "", nil)
	}

	summary := cli.Plural(len(items), "removed package keeps its configuration files",
		"removed packages keep their configuration files")

	return found(name, stateOK, summary, "apt-get purge removes them", items)
}

// unattended tells whether unattended-upgrades upgrades the system by itself, besides glus update, which then waits
// for its lock.
func (d *doctor) unattended(ctx context.Context) finding {
	const name = "unattended-upgrades"

	if d.packagesErr != nil {
		return unknown(name, d.packagesErr)
	}

	if !slices.ContainsFunc(d.packages, func(pkg dpkg.Package) bool {
		return pkg.Name == name && pkg.State == dpkg.Installed
	}) {
		return found(name, stateOK, "not installed: only glus update upgrades the system", "", nil)
	}

	output, succeeded := runOutput(ctx, d.env, d.sys.aptConfig, "shell", "DAILY", "APT::Periodic::Enable", "ENABLED",
		"APT::Periodic::Unattended-Upgrade")
	if !succeeded {
		return found(name, stateUnknown, "apt-config failed", "", nil)
	}

	// apt-config shell writes ENABLED='1' for a value, and nothing without one. The daily run of apt starts
	// unattended-upgrades, unless its own setting is 0.
	settings := strings.Fields(output)
	if slices.Contains(settings, "DAILY='0'") || !slices.ContainsFunc(settings, func(setting string) bool {
		value, found := strings.CutPrefix(setting, "ENABLED=")

		return found && value != "'0'" && value != "''"
	}) {
		return found(name, stateOK, "not enabled: only glus update upgrades the system", "", nil)
	}

	return found(name, stateOK, "enabled: it upgrades the system too, and glus update waits for its lock", "", nil)
}
