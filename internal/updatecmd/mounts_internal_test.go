package updatecmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	portageTree = "/usr/portage"
	packages    = "/usr/portage/packages"
	sermoctlFn  = "sermoctl"
	nfs         = "nfs"
)

// tree is a client whose fstab lists the Portage tree and its packages as shares that are not mounted, as noauto
// NFS mounts are.
type tree struct {
	fsType                string
	mounted               []string
	mountExit, umountExit int
	sermo                 bool
	refcount              int
}

func sharedTree(t *testing.T, conf string, share tree) *fixture {
	t.Helper()

	fix := newFixture(t, conf)
	fix.write(
		t,
		"no-root/etc/fstab",
		fmt.Sprintf(
			"share %s %s noauto\nshare %s %s defaults\nshare %s %s noauto\n",
			packages,
			share.fsType,
			portageTree,
			share.fsType,
			packages,
			share.fsType,
		),
	)

	table := rootTable

	rows := make([]string, 0, len(share.mounted))
	for _, point := range share.mounted {
		rows = append(rows, "40 1 0:42 / "+point+" rw - "+share.fsType+" share rw\n")
	}

	table += strings.Join(rows, "")

	fix.write(t, "mountinfo", table)
	fix.write(t, "no-root/etc/portage/repos.conf", "[gentoo]\nlocation = /usr/portage\n")
	fix.behave(
		t,
		mountFn,
		fmt.Sprintf(
			`printf '40 1 0:42 / %%s rw - %s share rw\n' "$1" >>"$FAKES/mountinfo"; exit %d`,
			share.fsType,
			share.mountExit,
		),
	)
	fix.behave(t, umountFn, fmt.Sprintf("exit %d", share.umountExit))

	if share.sermo {
		fix.fake(t, sermoctlFn)
		fix.behave(t, sermoctlFn, fmt.Sprintf(`case "$1 $2" in
'mount status') printf 'name: x\npath: %%s\nmounted: true\nrefcount: %d\nstate: active\n' "$3" ;;
'mount '*) printf '40 1 0:42 / %%s rw - nfs share rw\n' "$2" >>"$FAKES/mountinfo"; exit %d ;;
'umount '*) exit %d ;;
esac`, share.refcount, share.mountExit, share.umountExit))
	}

	return fix
}

// nfsTree is a tree shared over NFS, not mounted, whose mounts work.
func nfsTree() tree {
	return tree{fsType: nfs, mounted: nil, mountExit: 0, umountExit: 0, sermo: false, refcount: 0}
}

// sermoTree is nfsTree managed by Sermo: the paths in mounted are mounted already, held by refcount users.
func sermoTree(mounted []string, refcount int) tree {
	share := nfsTree()
	share.sermo, share.mounted, share.refcount = true, mounted, refcount

	return share
}

// mounts are the calls that mounted or unmounted.
func mounts(t *testing.T, fix *fixture) []string {
	t.Helper()

	return slices.DeleteFunc(fix.calls(t, mountFn, umountFn, sermoctlFn), func(call string) bool {
		return strings.HasPrefix(call, "sermoctl mount status ")
	})
}

func TestAPlanMountsSkipsTheSyncAndUnmountsTheOtherWayRound(t *testing.T) {
	t.Parallel()

	fix := sharedTree(t, "", nfsTree())
	got := fix.run(t, planFlag, colorOff, noSec)
	assertStatus(t, got, 0)

	commands := planned(got.stdout, planCommand)
	if len(commands) < 4 ||
		!slices.Equal(commands[:2], []string{"mount /usr/portage ", "mount /usr/portage/packages "}) ||
		!slices.Equal(commands[len(commands)-2:], []string{"umount /usr/portage/packages ", "umount /usr/portage "}) {
		t.Fatalf("commands %q", commands)
	}

	assertContains(t, got.stdout, "Skipped: /usr/portage is shared over nfs; its server syncs it")
	assertLacks(t, got.stdout, "emaint -a sync")

	if calls := mounts(t, fix); len(calls) > 0 {
		t.Fatalf("a plan mounted: %q", calls)
	}
}

func TestARunUnmountsOnlyWhatItMounted(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 2} {
		share := nfsTree()
		share.mounted = []string{portageTree}
		fix := sharedTree(t, "", share)
		fix.setenv("MOCK_EXIT", strconv.Itoa(status))

		got := fix.run(t, noSec, colorOff, quietFlag)
		assertStatus(t, got, status)

		if calls := mounts(t, fix); !slices.Equal(calls, []string{"mount " + packages, "umount " + packages}) {
			t.Errorf("calls %q", calls)
		}

		assertContains(t, fix.runFile(t, summaryTx), "Sync portage (/usr/portage is shared over nfs")
		assertLacks(t, strings.Join(fix.calls(t, "emaint"), "\n"), "-a sync")
	}
}

func TestARunUnmountsWithoutRoomForTheLog(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root writes in any directory")
	}

	fix := newFixture(t, "")
	fix.shares(t, portageTree)
	fix.behave(t, emergeFn, `chmod 500 "$FAKES"/logs/run-*; exit 1`)

	got := fix.run(t, noSec, colorOff, quietFlag)

	info, err := os.Stat(fix.dir)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Chmod(filepath.Join(fix.dir, fix.runDir(t)), info.Mode())
	if err != nil {
		t.Fatal(err)
	}

	assertStatus(t, got, 1)
	assertContains(t, got.stderr, "[WARN] Unable to create a command log: ", "; running the command without one\n")
	assertLacks(t, got.stdout, "Still mounted")

	if calls := fix.calls(t, umountFn); !slices.Equal(calls, []string{"umount " + portageTree}) {
		t.Errorf("calls %q", calls)
	}
}

func TestAMountLeftBehindFailsTheRun(t *testing.T) {
	t.Parallel()

	share := nfsTree()
	share.umountExit = 32
	fix := sharedTree(t, "", share)
	got := fix.run(t, noSec, colorOff, quietFlag)

	assertStatus(t, got, 1)
	assertContains(
		t,
		fix.runFile(t, summaryTx),
		"failed (exit 1)",
		"\nStill mounted: /usr/portage/packages /usr/portage\n",
	)
}

func TestAFailedMountStopsTheRun(t *testing.T) {
	t.Parallel()

	share := nfsTree()
	share.mountExit = 32
	fix := sharedTree(t, "", share)
	got := fix.run(t, noSec, colorOff, quietFlag)

	assertStatus(t, got, 1)
	assertContains(t, got.stderr, "Unable to mount /usr/portage")
	assertContains(t, fix.runFile(t, summaryTx), "failed (exit 1)")

	if calls := fix.calls(t, emergeFn); len(calls) > 0 {
		t.Errorf("emerge ran: %q", calls)
	}

	// The mount that failed is not the run's: it is not unmounted.
	if calls := mounts(t, fix); !slices.Equal(calls, []string{"mount " + portageTree}) {
		t.Errorf("calls %q", calls)
	}
}

func TestTheSyncFollowsWhereTheTreeIs(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		option, conf, fsType string
		synced               bool
	}{
		{noSec, "", nfs, false},
		{noSec, "", "virtiofs", false},
		{noSec, "", "ext4", true},
		{"--sync", "", nfs, true},
		{noSec, "sync: true", nfs, true},
		{noSync, "", "ext4", false},
	} {
		share := nfsTree()
		share.fsType = test.fsType
		fix := sharedTree(t, test.conf, share)
		got := fix.run(t, planFlag, colorOff, test.option)

		assertStatus(t, got, 0)

		if synced := strings.Contains(got.stdout, planCommand+"emaint -a sync "); synced != test.synced {
			t.Errorf("%+v: synced %v", test, synced)
		}
	}
}

func TestNoMountLeavesFstabAlone(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ option, conf string }{{noMountFlag, ""}, {noSec, "mount: false"}} {
		fix := sharedTree(t, test.conf, nfsTree())
		got := fix.run(t, planFlag, colorOff, test.option)

		assertStatus(t, got, 0)
		assertLacks(t, got.stdout, "mount /usr/portage")
	}
}

func TestSermoMountsWhatIsNotMountedAndSharesWhatItHolds(t *testing.T) {
	t.Parallel()

	both := []string{
		"sermoctl mount " + portageTree, "sermoctl mount " + packages, "sermoctl umount " + packages,
		"sermoctl umount " + portageTree,
	}

	for _, test := range []struct {
		want  []string
		share tree
	}{
		{both, sermoTree(nil, 0)},
		{nil, sermoTree([]string{portageTree, packages}, 0)},
		{both, sermoTree([]string{portageTree}, 2)},
	} {
		fix := sharedTree(t, "", test.share)

		assertStatus(t, fix.run(t, noSec, colorOff, quietFlag), 0)

		if calls := mounts(t, fix); !slices.Equal(calls, test.want) {
			t.Errorf("%+v: calls %q", test.share, calls)
		}
	}
}

func TestAPlanNamesSermoctl(t *testing.T) {
	t.Parallel()

	fix := sharedTree(t, "", sermoTree(nil, 0))
	got := fix.run(t, planFlag, colorOff, noSec)

	assertStatus(t, got, 0)
	assertContains(
		t,
		got.stdout,
		planCommand+"sermoctl mount /usr/portage \n",
		planCommand+"sermoctl umount /usr/portage \n",
	)

	if calls := mounts(t, fix); len(calls) > 0 {
		t.Fatalf("a plan mounted: %q", calls)
	}
}

func TestMountStateUnknown(t *testing.T) {
	t.Parallel()

	for _, table := range []string{"", "invalid\n"} {
		fix := sharedTree(t, "", nfsTree())
		fix.write(t, "mountinfo", table)
		got := fix.run(t, noSec, colorOff)
		assertStatus(t, got, refused)
		assertLacks(t, allCalls(t, fix), "mount /", "emerge ")
		doctor, _ := doctorFixture(t, "")
		doctor.shares(t, portageTree)
		doctor.write(t, "mountinfo", table)
		report := doctor.doctor(t)
		assertContains(t, report.stdout, "unknown    tree:")
	}
}

func TestNestedAndOverlaidMounts(t *testing.T) {
	t.Parallel()
	fix := newFixture(t, "")
	fix.shares(t, `/usr/portage/a\040dir/`)
	fix.write(t, "mountinfo", rootTable+`40 1 0:42 / /usr/portage rw - autofs systemd-1 rw
41 1 0:43 / /usr/portage rw - nfs4 share rw
42 41 0:44 / /usr/portage/a\040dir rw - xfs disk rw
`)
	root := vdbtest.Root(t, fix.sys.root)

	entries, err := lostfiles.ReadFstab(root)
	if err != nil || !slices.Equal(sharedTrees(entries), []string{"/usr/portage/a dir"}) {
		t.Fatalf("fstab %v: %v", entries, err)
	}

	for location, want := range map[string]string{"/usr/portage/repo": "nfs4", "/usr/portage/a dir/tree": "xfs"} {
		got, err := treeType(root, fix.sys.mountInfo, location, nil)
		if err != nil || got != want {
			t.Errorf("%s: %s, %v", location, got, err)
		}
	}
}

func TestBinaryPackagesNeedAnIndex(t *testing.T) {
	t.Parallel()

	for _, index := range []bool{true, false} {
		fix := newFixture(t, "")
		withPackages(t, fix, index)

		got := fix.run(t, planFlag, colorOff, "--binary", auto)
		assertStatus(t, got, 0)

		if binary := strings.Contains(commandWith(t, got.stdout, "-u portage"), " -k "); binary != index {
			t.Errorf("index %v: binary %v", index, binary)
		}
	}

	fix := newFixture(t, "")
	fix.behave(t, "portageq", "exit 1")

	got := fix.run(t, planFlag, colorOff, "--binary", autoOnly)
	assertStatus(t, got, 0)
	assertLacks(t, got.stdout, " -K ")
	assertContains(t, got.stderr, "Unable to locate the gentoo repository; GLUS_SYNC=auto keeps the sync")
}

// signalled runs the command of fix, sends it SIGTERM once a fake wrote child.pid, and returns how it ended.
func signalled(t *testing.T, fix *fixture, args ...string) outcome {
	t.Helper()

	signals := make(chan os.Signal, 1)
	done := make(chan outcome, 1)

	go func() { done <- fix.runWith(t, signals, args...) }()

	waitForChild(t, fix)

	signals <- syscall.SIGTERM

	select {
	case got := <-done:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not stop")
	}

	return outcome{}
}

// A signal stops mount, or sermoctl, once the tree is mounted and before the program ends: the end of the run left the
// tree mounted, and told nothing.
func TestASignalDuringAMountLeavesNothingMounted(t *testing.T) {
	t.Parallel()

	const mounting = `printf '40 1 0:42 / %s rw - nfs share rw\n' "$1" >>"$FAKES/mountinfo"
sleep 60 & echo "$!" >"$FAKES/child.pid"; wait`

	fix := sharedTree(t, "", nfsTree())
	fix.behave(t, mountFn, mounting)

	assertStatus(t, signalled(t, fix, colorOff), 143)

	want := []string{"mount " + portageTree, "umount " + portageTree}
	if calls := mounts(t, fix); !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}

	fix = sharedTree(t, "", sermoTree(nil, 0))
	fix.behave(t, sermoctlFn, `case "$1 $2" in
'mount /'*) shift; `+mounting+` ;;
esac`)

	assertStatus(t, signalled(t, fix, colorOff), 143)

	want = []string{"sermoctl mount " + portageTree, "sermoctl umount " + portageTree}
	if calls := mounts(t, fix); !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
}

// The signal stops the mount before the tree is mounted: there is nothing to unmount, nor to tell.
func TestASignalBeforeAMountUnmountsNothing(t *testing.T) {
	t.Parallel()

	fix := sharedTree(t, "", nfsTree())
	fix.behave(t, mountFn, `sleep 60 & echo "$!" >"$FAKES/child.pid"; wait`)

	got := signalled(t, fix, colorOff)
	assertStatus(t, got, 143)
	assertLacks(t, got.stdout, "Still mounted")

	if calls := mounts(t, fix); !slices.Equal(calls, []string{"mount " + portageTree}) {
		t.Errorf("calls %q", calls)
	}
}

// The signal stops the ssh that mounts a tree of a client, where the mount goes on.
func TestASignalDuringTheMountOfAClientLeavesNothingMounted(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)
	fix.write(t, "client.sh", `case "$*" in
"mount /usr/portage") : >"$FAKES/theirs"; sleep 60 & echo "$!" >"$FAKES/child.pid"; wait ;;
"mountpoint "*) [ -e "$FAKES/theirs" ] || exit 32; exit 0 ;;
esac`)

	assertStatus(t, signalled(t, fix, colorOff), 143)

	commands := remote(t, fix, vm1)
	if last := "umount " + portageTree; len(commands) == 0 || commands[len(commands)-1] != last {
		t.Errorf("%s ran\n%s\nwant the tree unmounted last", vm1, strings.Join(commands, "\n"))
	}
}

// hungUp is a terminal whose writes fail once it is gone, as the kernel does with EIO.
type hungUp struct {
	gone atomic.Bool
}

func (h *hungUp) Write(text []byte) (int, error) {
	if h.gone.Load() {
		return 0, syscall.EIO
	}

	return len(text), nil
}

// The terminal of the run goes away, as when its ssh session drops, and sends SIGHUP: a command of the end of the run
// that tells what it does, as sermoctl, failed for its output, and ended on a closed pipe before it unmounted the tree.
func TestAHangupStillUnmountsTheTrees(t *testing.T) {
	t.Parallel()

	fix := sharedTree(t, "", sermoTree(nil, 0))
	fix.behave(t, emergeFn, `sleep 60 & echo "$!" >"$FAKES/child.pid"; wait`)
	fix.behave(t, sermoctlFn, `case "$1 $2" in
'mount /'*) printf '40 1 0:42 / %s rw - nfs share rw\n' "$2" >>"$FAKES/mountinfo" ;;
'umount '*) echo "Unmounting $2"; sleep 0.3; echo "of Sermo"; echo "$2" >>"$FAKES/unmounted" ;;
esac`)

	terminal := new(hungUp)
	signals := make(chan os.Signal, 1)
	done := make(chan int, 1)

	go func() {
		done <- run(t.Context(), updateCommand, []string{noSec, colorOff}, fix.env, terminal, terminal, signals, fix.sys)
	}()

	waitForChild(t, fix)
	terminal.gone.Store(true)

	signals <- syscall.SIGHUP

	select {
	case status := <-done:
		if status != signalBase+int(syscall.SIGHUP) {
			t.Errorf("status %d", status)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not stop")
	}

	want := portageTree + "/packages\n" + portageTree + "\n"
	if got := fix.read(t, "unmounted"); got != want {
		t.Errorf("unmounted %q, want %q", got, want)
	}

	assertLacks(t, fix.runFile(t, summaryTx), "Still mounted")
}

// A container has no /etc/fstab: every glus update stopped before its first step, and doctor told the tree unknown.
func TestASystemWithoutFstabHasNoSharedTrees(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")

	err := os.Remove(filepath.Join(tree.Dir, lostfiles.FstabFile))
	if err != nil {
		t.Fatal(err)
	}

	assertContains(t, fix.doctor(t).stdout, "\n  ok         tree: gentoo synced ")

	var stdout, stderr bytes.Buffer

	status := run(
		t.Context(),
		updateCommand,
		[]string{noSync, noSec, colorOff},
		fix.env,
		&stdout,
		&stderr,
		nil,
		fix.sys,
	)
	assertStatus(t, outcome{stdout: stdout.String(), stderr: stderr.String(), status: status}, 0)
	assertLacks(t, stderr.String(), "fstab")
}

// A signal stops the mount of the second tree of a client, which lies within the first: the end of the run unmounted
// the first one first, which is busy, and left it mounted.
func TestTheTreeWhoseMountASignalStoppedGoesFirstOnAClient(t *testing.T) {
	t.Parallel()

	const packages = portageTree + "/packages"

	fix := clientsFixture(t, clientsCommand, twoClients)
	fix.write(t, "client.sh", `case "$*" in
"awk "*) printf 'share /usr/portage nfs defaults\nshare /usr/portage/packages nfs defaults\n'; exit 0 ;;
"mount /usr/portage") : >"$FAKES/tree" ;;
"mount /usr/portage/packages") : >"$FAKES/packages"; sleep 60 & echo "$!" >"$FAKES/child.pid"; wait ;;
"mountpoint "*/packages) [ -e "$FAKES/packages" ] || exit 32; exit 0 ;;
"mountpoint "*) [ -e "$FAKES/tree" ] || exit 32; exit 0 ;;
"umount /usr/portage/packages") : >"$FAKES/unmounted" ;;
"umount /usr/portage") [ -e "$FAKES/unmounted" ] || { echo "target is busy" >&2; exit 32; } ;;
esac`)

	got := signalled(t, fix, colorOff)
	assertStatus(t, got, 143)
	assertLacks(t, got.stdout, "Still mounted")

	const want = "umount " + packages + "\numount " + portageTree
	if commands := strings.Join(remote(t, fix, vm1), "\n"); !strings.HasSuffix(commands, want) {
		t.Errorf("%s ran\n%s\nwant it to end with\n%s", vm1, commands, want)
	}
}
