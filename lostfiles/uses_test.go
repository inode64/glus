package lostfiles_test

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// refusedAsUsed checks that Remove leaves name, which the scan saw as info, because of reasons.
func refusedAsUsed(t *testing.T, scanner *lostfiles.Scanner, root *fsroot.Root, name string, info fs.FileInfo,
	reasons ...string,
) {
	t.Helper()

	_, err := scanner.Remove(t.Context(), name, info)

	used, isUsed := errors.AsType[*lostfiles.UseError](err)
	if !isUsed || !errors.Is(err, lostfiles.ErrInUse) || used.Path != name || !slices.Equal(used.Reasons, reasons) {
		t.Errorf("Remove(%s) = %v; want it in use: %q", name, err, reasons)
	}

	if !exists(t, root, name) {
		t.Errorf("%s was removed", name)
	}
}

// statOf is what a scan sees of name.
func statOf(t *testing.T, root *fsroot.Root, name string) fs.FileInfo {
	t.Helper()

	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}

	return info
}

func TestRemoveRefusesWhatProcessesHold(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	// Processes that start after the scan count: daemond holds the stray file, and bash works below the leftovers.
	for name, target := range map[string]string{
		selfNamespace:          hostNamespace,
		daemonProc + "/ns/mnt": hostNamespace,
		daemonProc + "/exe":    daemonPath,
		daemonProc + "/fd/3":   strayPath,
		"/proc/210/ns/mnt":     hostNamespace,
		"/proc/210/exe":        bashPath,
		"/proc/210/cwd":        leftover + "/sub",
	} {
		vdbtest.Link(t, tree.root.Dir(), name, target)
	}

	vdbtest.File(t, tree.root.Dir(), daemonProc+"/comm", "daemond\n")

	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], "held open by daemond (pid 110)")
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], "held open by bash (pid 210)")

	_, err := scanner.Remove(t.Context(), fifoPath, seen[fifoPath])
	if err != nil {
		t.Errorf("Remove(%s), which no process holds = %v", fifoPath, err)
	}
}

// The kernel shows a socket that a process listens on by its inode alone: its path is in the table of the UNIX sockets
// of the network namespace of the process, as it was bound.
func TestRemoveRefusesTheSocketsOfProcesses(t *testing.T) {
	t.Parallel()

	const (
		linked   = "/usr/bin/app.sock"
		below    = leftover + "/my app.sock"
		relative = "/usr/share/foo/run.sock"
		abstract = "/usr/share/foo/abstract.sock"
		clients  = "/proc/210"
	)

	tree := newFixture(t)
	dir := tree.root.Dir()

	for _, name := range []string{linked, below, relative, abstract} {
		err := unix.Mknod(tree.root.Host(name), unix.S_IFSOCK|0o600, 0)
		if err != nil {
			t.Fatal(err)
		}
	}

	scanner, seen := lostInfo(t, tree.config(t))

	for name, target := range map[string]string{
		selfNamespace:          hostNamespace,
		daemonProc + "/ns/mnt": hostNamespace,
		daemonProc + "/ns/net": "net:[1]",
		daemonProc + "/exe":    daemonPath,
		daemonProc + "/fd/3":   "socket:[7]",
		daemonProc + "/fd/4":   "socket:[8]",
		daemonProc + "/fd/5":   "socket:[9]",
		clients + "/ns/mnt":    hostNamespace,
		clients + "/ns/net":    "net:[2]",
		clients + "/exe":       bashPath,
		clients + "/cwd":       "/usr/share/foo",
		clients + "/fd/3":      "socket:[4242]",
	} {
		vdbtest.Link(t, dir, name, target)
	}

	const head = "Num       RefCount Protocol Flags    Type St Inode Path\n"

	vdbtest.File(t, dir, daemonProc+"/comm", "daemond\n")
	vdbtest.File(t, dir, clients+"/comm", "bash\n")
	vdbtest.File(t, dir, daemonProc+"/net/unix", head+
		"000000005b0d644c: 00000002 00000000 00010000 0001 01     7 /bin/app.sock\n"+
		"000000007b3b82ac: 00000002 00000000 00010000 0001 01     8 "+below+"\n"+
		"0000000015b836d8: 00000002 00000000 00010000 0001 01     9 @"+abstract+"\n"+
		"000000003fae593d: 00000003 00000000 00000000 0001 03    44\n")
	vdbtest.File(t, dir, clients+"/net/unix", head+
		"000000003fae593d: 00000002 00000000 00010000 0001 01  4242 run.sock\n")

	refusedAsUsed(t, scanner, tree.root, linked, seen[linked], "held open by daemond (pid 110)")
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], "held open by daemond (pid 110)")
	refusedAsUsed(t, scanner, tree.root, relative, seen[relative], "held open by bash (pid 210)")

	_, err := scanner.Remove(t.Context(), abstract, seen[abstract])
	if err != nil {
		t.Errorf("Remove(%s), which no process holds = %v", abstract, err)
	}
}

// A name with a character that ends a path in a line, as a space, is looked for as it is, or as a unit or a shell
// escapes it; a longer name that starts alike is another path.
func TestRemoveRefusesOddNamesThatServicesName(t *testing.T) {
	t.Parallel()

	const (
		script = "/etc/init.d/odd"
		spaced = "/opt/My App"
	)

	for _, test := range []struct{ name, line, named string }{
		{name: spaced, line: `command="/opt/My App/bin/daemon"`, named: spaced},
		{name: spaced, line: `command=/opt/My\ App/bin/daemon`, named: spaced},
		{name: spaced, line: `ExecStart=/opt/My\x20App/bin/daemon`, named: spaced},
		{name: "/opt/se\u00f1al", line: "directory=/opt/se\u00f1al", named: "/opt/se\u00f1al"},
		{name: "/usr/bin/a,b", line: "command=/bin/a,b.", named: "/bin/a,b"},
		{name: spaced, line: `command="/opt/My Apps/daemon" # /opt/My App.old`, named: ""},
		{name: spaced, line: `command="${ROOT}/opt/My App"`, named: ""},
	} {
		tree := newFixture(t)
		vdbtest.File(t, tree.root.Dir(), test.name, "x")
		vdbtest.File(t, tree.root.Dir(), script, "#!/sbin/openrc-run\n"+test.line+"\n")
		vdbtest.Link(t, tree.root.Dir(), "/etc/runlevels/default/odd", script)

		cfg := tree.config(t)
		cfg.Expand = true
		scanner, _ := lostInfo(t, cfg)
		info := statOf(t, tree.root, test.name)

		if test.named != "" {
			refusedAsUsed(t, scanner, tree.root, test.name, info, script+":2 names "+test.named)

			continue
		}

		_, err := scanner.Remove(t.Context(), test.name, info)
		if err != nil {
			t.Errorf("Remove(%s) with %s = %v; want it gone", test.name, test.line, err)
		}
	}
}

func TestRemoveRefusesWhatServicesName(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))
	dir := tree.root.Dir()

	// The init script names the stray file through the /bin link; neither its comment nor a path after a variable
	// names the leftovers, which the settings of the service name twice. The unit names the stray file after
	// systemd's "-", and neither its comment nor a longer name count.
	for name, content := range map[string]string{
		"/etc/init.d/stray": "#!/sbin/openrc-run\n# " + leftover + " is not used\ncommand=/bin/stray\n" +
			`pidfile="${dir}` + leftover + `"` + "\n",
		"/etc/conf.d/stray": `STRAY_OPTS="--data ` + leftover + `/one"` + "\nSTRAY_LOG=" + leftover + "/sub/two\n",
		"/usr/lib/systemd/system/stray.service": "[Service]\n; ExecStart=" + strayPath + "\nExecStart=-" +
			strayPath + " --quiet\nExecStop=" + strayPath + "er\n",
	} {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Link(t, dir, "/etc/runlevels/default/stray", "/etc/init.d/stray")
	vdbtest.Link(t, dir, "/etc/systemd/system/multi-user.target.wants/stray.service",
		"/lib/systemd/system/stray.service")

	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], "/etc/init.d/stray:3 names /bin/stray",
		"/usr/lib/systemd/system/stray.service:3 names "+strayPath)
	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover],
		"/etc/conf.d/stray:1 names "+leftover+"/one (and 1 more line)")

	// A service is in use where a runlevel or a target starts it; what it names itself does not keep it.
	refusedAsUsed(t, scanner, tree.root, "/etc/init.d/stray", statOf(t, tree.root, "/etc/init.d/stray"),
		"/etc/runlevels/default/stray links to /etc/init.d/stray")
	refusedAsUsed(t, scanner, tree.root, "/usr/lib/systemd/system/stray.service",
		statOf(t, tree.root, "/usr/lib/systemd/system/stray.service"),
		"/etc/systemd/system/multi-user.target.wants/stray.service links to /lib/systemd/system/stray.service")

	// Once nothing names them, the leftovers go.
	err := os.Remove(tree.root.Host("/etc/conf.d/stray"))
	if err == nil {
		_, err = scanner.Remove(t.Context(), leftover, seen[leftover])
	}

	if err != nil || exists(t, tree.root, leftover) {
		t.Errorf("Remove(%s), which no service names = %v", leftover, err)
	}
}

func TestRemoveRefusesWhatServicesNameAmidText(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))
	dir := tree.root.Dir()

	// A sentence ends after the path, and an option takes it without a space.
	vdbtest.File(t, dir, "/etc/init.d/stray", "#!/sbin/openrc-run\newarn \"Its data lives in "+leftover+".\"\n")
	vdbtest.File(t, dir, "/etc/conf.d/stray", `command_args="-d`+leftover+`"`+"\n")

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], "/etc/init.d/stray:2 names "+leftover,
		"/etc/conf.d/stray:1 names "+leftover)
}

func TestRemoveRefusesWhatTheKernelHolds(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	// A swap file below the leftovers, besides a partition, and the stray file behind loop0; loop1 is free.
	for name, content := range map[string]string{
		"/proc/swaps": "Filename\tType\tSize\tUsed\tPriority\n/dev/sda2 partition\t8388604\t0\t-2\n" +
			leftover + "/sub/two file\t1024\t0\t-3\n",
		"/sys/block/loop0/loop/backing_file": strayPath + "\n",
		"/sys/block/loop1/size":              "0\n",
		"/sys/block/sda/size":                "1024\n",
	} {
		vdbtest.File(t, tree.root.Dir(), name, content)
	}

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], leftover+"/sub/two below it is an active swap file")
	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], "it backs /dev/loop0")
}

func TestRemoveRefusesWhatIsUsedWhereABindMountShowsIt(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)
	dir := tree.root.Dir()

	// /var/www shows /usr/share/foo, which holds the leftovers: a process holds a file below them by the path of
	// /var/www, as /proc tells it, and a service names them by it.
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + dir + " rw - ext4 /dev/sdc1 rw\n" +
		"41 23 0:22 /usr/share/foo " + dir + "/var/www rw - ext4 /dev/sdc1 rw\n"

	cfg.MountInfo = lostfilestest.MountInfo(t, table)
	scanner, seen := lostInfo(t, cfg)

	for name, target := range map[string]string{
		selfNamespace:          hostNamespace,
		daemonProc + "/ns/mnt": hostNamespace,
		daemonProc + "/exe":    daemonPath,
		daemonProc + "/fd/3":   "/var/www/leftover/sub/two",
	} {
		vdbtest.Link(t, dir, name, target)
	}

	vdbtest.File(t, dir, daemonProc+"/comm", "daemond\n")
	vdbtest.File(t, dir, "/etc/conf.d/www", "DOCROOT=/var/www/leftover\n")

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], "held open by daemond (pid 110)",
		"/etc/conf.d/www:1 names /var/www/leftover")
}

func TestRemoveNeedsAMountTableThatReads(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)
	cfg.MountInfo = lostfilestest.MountInfo(t, "22 1 0:21 / / rw - ext4 /dev/root rw\n")
	scanner, seen := lostInfo(t, cfg)

	// The table is read again before each deletion, since only it tells the bind mounts.
	err := os.WriteFile(cfg.MountInfo, []byte("22 1\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if !errors.Is(err, lostfiles.ErrUnchecked) || !exists(t, tree.root, leftover) {
		t.Errorf("Remove(%s) = %v; want ErrUnchecked, and the path kept", leftover, err)
	}

	// A chroot without /proc has none, and the devices tell its mounts.
	err = os.Remove(cfg.MountInfo)
	if err != nil {
		t.Fatal(err)
	}

	_, err = scanner.Remove(t.Context(), leftover, seen[leftover])
	if err != nil {
		t.Errorf("Remove(%s) without a mount table: %v", leftover, err)
	}
}

func TestRemoveRefusesWhatAProcessOfAnotherNamespaceHolds(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	// systemd runs a service with PrivateTmp or ProtectSystem in a mount namespace of its own, which sees the same
	// /usr/bin/stray.
	for name, target := range map[string]string{
		selfNamespace:          hostNamespace,
		daemonProc + "/ns/mnt": otherNamespace,
		daemonProc + "/exe":    daemonPath,
		daemonProc + "/fd/3":   strayPath,
	} {
		vdbtest.Link(t, tree.root.Dir(), name, target)
	}

	vdbtest.File(t, tree.root.Dir(), daemonProc+"/comm", "daemond\n")

	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], "held open by daemond (pid 110)")
}

func TestRemoveRefusesWhatTheRunningSystemUsesByItsOwnPaths(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))
	dir := tree.root.Dir()

	// With --root, the kernel tells the paths as the running system sees them: below the directory of the tree.
	vdbtest.File(t, dir, "/proc/swaps", "Filename\tType\tSize\tUsed\tPriority\n"+
		dir+leftover+"/sub/two file\t1024\t0\t-3\n")

	for name, target := range map[string]string{
		selfNamespace:          hostNamespace,
		daemonProc + "/ns/mnt": hostNamespace,
		daemonProc + "/exe":    dir + daemonPath,
		daemonProc + "/fd/3":   dir + strayPath,
	} {
		vdbtest.Link(t, dir, name, target)
	}

	vdbtest.File(t, dir, daemonProc+"/comm", "daemond\n")

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover], leftover+"/sub/two below it is an active swap file")
	refusedAsUsed(t, scanner, tree.root, strayPath, seen[strayPath], "held open by daemond (pid 110)")
}

func TestRemoveRefusesTheSourceOfABindMountOfASubvolume(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)
	dir := tree.root.Dir()

	// The tree is the subvolume @ of a btrfs, whose top is mounted at /mnt/top too: the bind mount of /var/www shows
	// /@ + the leftovers' sub, which the tree shows at the leftovers' sub.
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:30 / /mnt/top rw - btrfs /dev/sdd1 rw\n" +
		"24 22 0:30 /@ " + dir + " rw - btrfs /dev/sdd1 rw\n" +
		"41 24 0:30 /@" + leftover + "/sub " + dir + "/var/www rw - btrfs /dev/sdd1 rw\n"

	cfg.MountInfo = lostfilestest.MountInfo(t, table)
	scanner, seen := lostInfo(t, cfg)

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover],
		leftover+"/sub below it shows at /var/www too, by a bind mount")
}

func TestRemoveRefusesTheSourceOfABindMount(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	cfg := tree.config(t)
	dir := tree.root.Dir()

	// The tree's file system shows the leftovers' sub at /var/www too. The bind mount of a deleted stray file shows
	// nothing, nor does one of a file system mounted nowhere else.
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + dir + " rw - ext4 /dev/sdc1 rw\n" +
		"41 23 0:22 " + leftover + "/sub " + dir + "/var/www rw - ext4 /dev/sdc1 rw\n" +
		"42 23 0:22 " + strayPath + "//deleted " + dir + "/var/x rw - ext4 /dev/sdc1 rw\n" +
		"43 23 0:99 " + strayPath + " " + dir + "/var/y rw - btrfs /dev/sde1 rw\n"

	cfg.MountInfo = lostfilestest.MountInfo(t, table)
	scanner, seen := lostInfo(t, cfg)

	refusedAsUsed(t, scanner, tree.root, leftover, seen[leftover],
		leftover+"/sub below it shows at /var/www too, by a bind mount")

	_, err := scanner.Remove(t.Context(), strayPath, seen[strayPath])
	if err != nil {
		t.Errorf("Remove(%s), which no bind mount shows = %v", strayPath, err)
	}
}

// The kernel holds only the exports that a client asked for in the last half hour, which mountd gives it.
func TestRemoveRefusesAnExportThatNoClientUses(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	scanner, seen := lostInfo(t, tree.config(t))

	vdbtest.File(t, tree.root.Dir(), "/proc/fs/nfs/exports", "# Version 1.1\n# Path Client(Flags) # IPs\n")
	vdbtest.File(t, tree.root.Dir(), "/var/lib/nfs/etab",
		leftover+"/sub\t192.0.2.0/24(rw,sync,wdelay,hide,nocrossmnt,secure,root_squash,no_all_squash)\n")

	refusedAsUsed(
		t,
		scanner,
		tree.root,
		leftover,
		seen[leftover],
		leftover+"/sub below it is exported by the NFS server",
	)
}
