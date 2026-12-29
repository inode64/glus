package lostfiles_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	notStarted = ", but stray is neither started nor in a runlevel"
	noStarter  = " and inactive, and the units that start it do not run"
	// States of systemd units, as systemctl show gives them.
	unitLoaded   = "loaded"
	unitInactive = "inactive"
	unitStatic   = "static"
)

var errNoUnit = errors.New("no such unit")

// units are the properties of systemd units, as systemctl show gives them.
type units map[string]map[string]string

// unitOf has the properties of a unit in the load, active and unit file states, and the starters, pairs of a
// property such as TriggeredBy and the units that it names.
func unitOf(load, active, file string, starters ...string) map[string]string {
	properties := map[string]string{"LoadState": load, "ActiveState": active, "UnitFileState": file}
	for pair := range slices.Chunk(starters, 2) {
		properties[pair[0]] = pair[1]
	}

	return properties
}

func (u units) show(_ context.Context, unit string) (map[string]string, error) {
	properties, found := u[unit]
	if !found {
		return nil, fmt.Errorf("%s: %w", unit, errNoUnit)
	}

	return properties, nil
}

// removedDespite checks that Remove deletes name, which the scan saw as info, and tells unused: what names it in
// services that do not run.
func removedDespite(t *testing.T, scanner *lostfiles.Scanner, root *fsroot.Root, name string, info fs.FileInfo,
	unused ...string,
) {
	t.Helper()

	got, err := scanner.Remove(t.Context(), name, info)
	if err != nil || !slices.Equal(got, unused) {
		t.Errorf("Remove(%s) = %q, %v; want %q", name, got, err, unused)
	}

	if exists(t, root, name) {
		t.Errorf("%s was not removed", name)
	}
}

func removeFiles(t *testing.T, root *fsroot.Root, names ...string) {
	t.Helper()

	for _, name := range names {
		err := os.Remove(root.Host(name))
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemoveRefusesWhatTheNFSServerExports(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	// The kernel lists an export once for each of its clients, which may be hundreds.
	vdbtest.File(t, tree.root.Dir(), "/proc/fs/nfs/exports", "# Version 1.1\n# Path Client(Flags) # IPs\n"+
		strings.Repeat("/srv/shared\tclient(rw,no_root_squash,sync,wdelay,no_subtree_check,sec=1)\n", 1000)+
		leftover+"/sub\tclient1(rw,sync)\n"+leftover+"/sub\tclient2(ro)\n")

	refusedAsUsed(
		t,
		scanner,
		tree.root,
		leftover,
		seen[leftover],
		leftover+"/sub below it is exported by the NFS server",
	)
	removedDespite(t, scanner, tree.root, strayPath, seen[strayPath])
}

func TestRemoveLeavesWhatOpenRCServicesThatDoNotRunName(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()

	// The tree resolves its directories once, so /run is there before the scan, as on a system that runs.
	vdbtest.Dir(t, dir, "/run/openrc/started")
	vdbtest.Dir(t, dir, "/etc/runlevels/default")

	scanner, seen := lostInfo(t, tree.config(t))

	// OpenRC runs the tree and has started stray.alt, a link to the script of stray. functions.sh, which the
	// scripts source, is no service.
	for name, content := range map[string]string{
		"/etc/init.d/stray":        "#!/sbin/openrc-run\ncommand_args=\"--data " + leftover + "\"\n",
		"/etc/conf.d/stray":        "STRAY_LOG=" + leftover + "/one\n",
		"/etc/init.d/functions.sh": "STRAY_CACHE=" + leftover + "/sub\n",
	} {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Link(t, dir, "/etc/init.d/stray.alt", "stray")
	vdbtest.Link(t, dir, "/run/openrc/started/stray.alt", "/etc/init.d/stray.alt")

	reasons := []string{
		"/etc/init.d/functions.sh:1 names " + leftover + "/sub", "/etc/init.d/stray:2 names " + leftover,
		"/etc/conf.d/stray:1 names " + leftover + "/one",
	}
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], reasons...)

	// A runlevel starts it.
	removeFiles(t, tree.root, "/run/openrc/started/stray.alt")
	vdbtest.Link(t, dir, "/etc/runlevels/default/stray", "/etc/init.d/stray")
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], reasons...)

	// Nothing starts it: only functions.sh keeps the leftovers, and then nothing.
	removeFiles(t, tree.root, "/etc/runlevels/default/stray")
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], reasons[0])
	removeFiles(t, tree.root, "/etc/init.d/functions.sh")
	removedDespite(t, scanner, tree.root, leftover, seen[leftover], reasons[1]+notStarted, reasons[2]+notStarted)
}

// Trigger: the settings of a service that does not run, which others that do run read: the script of rpc.gssd reads
// /etc/conf.d/nfs on a client that runs no NFS server, and with systemd the unit of saslauthd names
// /etc/conf.d/saslauthd in EnvironmentFile, while no runlevel holds the script. What those settings named was deleted.
func TestRemoveRefusesWhatTheSettingsOfAnotherServiceName(t *testing.T) {
	t.Parallel()

	const (
		started = "/run/openrc/started"
		booted  = "/run/systemd/system"
	)

	for _, test := range []struct{ name, state, reader, content, running string }{
		{
			"openrc", started, "/etc/init.d/stray.reader",
			"#!/sbin/openrc-run\n[ -e /etc/conf.d/stray ] && . /etc/conf.d/stray\n", started + "/stray.reader",
		},
		{
			"systemd", booted, "/usr/lib/systemd/system/reader.service",
			"[Service]\nEnvironmentFile=-/etc/conf.d/stray\n", "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := newFixture(t)
			dir := tree.root.Dir()

			// The tree resolves its directories once, so /run is there before the scan, as on a system that runs.
			vdbtest.Dir(t, dir, test.state)

			scanner, seen := lostInfo(t, tree.config(t))
			known := units{"reader.service": unitOf(unitLoaded, "active", "enabled")}
			lostfiles.ShowUnits(scanner, known.show)

			vdbtest.File(t, dir, "/etc/init.d/stray", "#!/sbin/openrc-run\n. /etc/conf.d/stray\n")
			vdbtest.File(t, dir, "/etc/conf.d/stray", "STRAY_OPTS=\"-k "+strayPath+"\"\n")
			vdbtest.File(t, dir, test.reader, test.content)

			if test.running != "" {
				vdbtest.Link(t, dir, test.running, test.reader)
			}

			reason := "/etc/conf.d/stray:1 names " + strayPath
			refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], reason)

			// Once the reader stops too, the settings keep nothing.
			known["reader.service"] = unitOf(unitLoaded, unitInactive, "disabled")

			if test.running != "" {
				removeFiles(t, tree.root, test.running)
			}

			removedDespite(t, scanner, tree.root, strayPath, seen[strayPath], reason+notStarted)
		})
	}
}

func TestRemoveLeavesWhatSystemdUnitsThatDoNotRunName(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	generated := "/run/systemd/generator/nfs-server.service.d/order-with-mounts.conf"

	// The tree resolves its directories once, so /run is there before the scan, as on a system that runs.
	vdbtest.File(t, dir, generated, "[Unit]\nRequiresMountsFor="+leftover+"/sub\n")

	scanner, seen := lostInfo(t, tree.config(t))

	// nfs-server.service and nfs-mountd.service start each other, and nothing else starts them. stray.socket, which
	// runs, starts stray.service; something such as D-Bus may start lone.service, which no unit starts;
	// old.service is masked; and nothing tells which instances of getty@.service run.
	known := units{
		"nfs-server.service": unitOf(unitLoaded, unitInactive, "disabled", "BoundBy", "nfs-mountd.service"),
		"nfs-mountd.service": unitOf(unitLoaded, unitInactive, unitStatic, "RequiredBy", "nfs-server.service"),
		"stray.service":      unitOf(unitLoaded, unitInactive, unitStatic, "TriggeredBy", "stray.socket"),
		"stray.socket":       unitOf(unitLoaded, "active", "enabled"),
		"lone.service":       unitOf(unitLoaded, unitInactive, unitStatic),
		"old.service":        unitOf("masked", unitInactive, "masked"),
	}
	lostfiles.ShowUnits(scanner, known.show)

	for name, content := range map[string]string{
		"/etc/systemd/system/old.service.d/override.conf": "[Service]\nExecStart=" + strayPath + "\n",
		"/usr/lib/systemd/system/getty@.service":          "[Service]\nExecStart=" + strayPath + "\n",
		"/usr/lib/systemd/system/lone.service":            "[Service]\nExecStart=" + strayPath + "\n",
		"/usr/lib/systemd/system/stray.service":           "[Service]\nExecStart=" + strayPath + "\n",
	} {
		vdbtest.File(t, dir, name, content)
	}

	// Until systemd runs the tree, systemctl tells nothing of it.
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], generated+":2 names "+leftover+"/sub")

	vdbtest.Dir(t, dir, "/run/systemd/system")
	removedDespite(t, scanner, tree.root, leftover, seen[leftover],
		generated+":2 names "+leftover+"/sub, but nfs-server.service is disabled"+noStarter)

	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath],
		"/usr/lib/systemd/system/getty@.service:2 names "+strayPath,
		"/usr/lib/systemd/system/lone.service:2 names "+strayPath,
		"/usr/lib/systemd/system/stray.service:2 names "+strayPath)

	// Once the socket stops and the other units go, the stray file goes.
	known["stray.socket"] = unitOf(unitLoaded, unitInactive, "disabled")

	removeFiles(t, tree.root, "/usr/lib/systemd/system/getty@.service", "/usr/lib/systemd/system/lone.service")
	removedDespite(t, scanner, tree.root, strayPath, seen[strayPath],
		"/etc/systemd/system/old.service.d/override.conf:2 names "+strayPath+", but old.service is masked",
		"/usr/lib/systemd/system/stray.service:2 names "+strayPath+", but stray.service is static"+noStarter)
}

// openrc-run sources /etc/conf.d/stray for stray.work too, also when its script is a copy and no link: what the
// settings name was deleted while it ran.
func TestRemoveRefusesWhatTheSettingsOfACopiedScriptName(t *testing.T) {
	t.Parallel()

	const started = "/run/openrc/started"

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Dir(t, dir, started)

	scanner, seen := lostInfo(t, tree.config(t))

	for _, name := range []string{"stray", "stray.work", "strayed"} {
		vdbtest.File(t, dir, "/etc/init.d/"+name, "#!/sbin/openrc-run\n")
	}

	vdbtest.File(t, dir, "/etc/conf.d/stray", "STRAY_OPTS=\"-k "+strayPath+"\"\n")
	vdbtest.Link(t, dir, started+"/stray.work", "/etc/init.d/stray.work")
	vdbtest.Link(t, dir, started+"/strayed", "/etc/init.d/strayed")

	reason := "/etc/conf.d/stray:1 names " + strayPath
	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], reason)

	removeFiles(t, tree.root, started+"/stray.work")
	removedDespite(t, scanner, tree.root, strayPath, seen[strayPath], reason+notStarted)
}

// D-Bus starts a unit by its name on the bus, also one that is disabled, as accounts-daemon.service, or whose starters
// do not run: what they name was deleted.
func TestRemoveKeepsWhatAUnitOnDemandOfDBusNames(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Dir(t, dir, "/run/systemd/system")

	scanner, seen := lostInfo(t, tree.config(t))
	known := units{
		"accounts.service": unitOf(unitLoaded, unitInactive, "disabled", "BusName", "org.example.Accounts"),
		"refresh.service": unitOf(unitLoaded, unitInactive, unitStatic, "BusName", "org.example.Refresh",
			"TriggeredBy", "refresh.timer"),
		"refresh.timer": unitOf(unitLoaded, unitInactive, "disabled"),
	}
	lostfiles.ShowUnits(scanner, known.show)

	for _, unit := range []string{"accounts.service", "refresh.service"} {
		vdbtest.File(t, dir, "/usr/lib/systemd/system/"+unit, "[Service]\nExecStart="+strayPath+"\n")
	}

	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath],
		"/usr/lib/systemd/system/accounts.service:2 names "+strayPath,
		"/usr/lib/systemd/system/refresh.service:2 names "+strayPath)
}
