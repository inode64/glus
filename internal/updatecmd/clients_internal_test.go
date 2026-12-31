package updatecmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	vm1       = "root@vm1.example.com"
	vm2       = "vm2.example.com"
	sshPrefix = "ssh -o BatchMode=yes -o ConnectTimeout=15 -o ConnectionAttempts=8 -- "
	// twoClients are the clients of the tests, with a hook for each moment of their update.
	twoClients = "clients:\n  - " + vm1 + "\n  - " + vm2 + "\nclients_etc_exclude:\n  - savedconfig\n" +
		"hooks:\n  client_keeps_etc: /usr/local/sbin/keeps\n  client_prepare: /usr/local/sbin/prepare\n" +
		"  client_mounted: /usr/local/sbin/mounted\n  client_finish: /usr/local/sbin/finish\n"
	toolchain   = "emerge --ask=n --color n -u1K --keep-going sys-libs/glibc sys-devel/gcc:14"
	clientWorld = "emerge --ask=n --color n -uKDN world --complete-graph=y --keep-going"
	revdepCheck = "glus revdep --list"
	simulation  = "emerge --ask=n --color n --with-bdeps=n --pretend --depclean"
	// selected is what the fake emerge selects for depclean, here and on the clients.
	selected = "All selected packages: =app-misc/old-1 =app-misc/svc-1"
)

// clientsFixture is a host whose clients answer over a fake ssh, which records what it runs on each of them in
// "remote", as "destination: command", and runs what client.sh says for it: by default, the clients have two
// packages, /usr/portage in their fstab and unmounted, no Sermo, and are consistent.
func clientsFixture(t *testing.T, command, conf string) *fixture {
	t.Helper()

	fix := commandFixture(t, command, conf)
	fix.fake(t, "ssh")
	fix.fake(t, "rsync")
	fix.behave(t, "gcc-config", `[ "$1" != -c ] || printf 'x86_64-pc-linux-gnu-14\n'`)
	fix.behave(t, "ssh", `while [ "$1" = -o ]; do shift 2; done
[ "$1" != -- ] || shift
dest=$1
shift
printf '%s: %s\n' "$dest" "$*" >>"$FAKES/remote"
[ ! -f "$FAKES/client.sh" ] || . "$FAKES/client.sh"
case "$*" in
/usr/local/sbin/keeps) exit 1 ;;
"find -L /var/db/pkg/ "*) printf '/var/db/pkg/app-misc/theirs-1\n/var/db/pkg/app-misc/both-2\n/var/db/pkg/nope\n' ;;
"awk "*) printf 'share /usr/portage nfs defaults\nshare /home ext4 defaults\n' ;;
"mountpoint "*) exit 32 ;;
"command -v sermoctl") exit 1 ;;
"glus revdep "*) printf 'Your system is consistent\n' ;;
"emerge "*"--pretend --depclean") printf '%s\n' "`+selected+`" ;;
esac`)

	return fix
}

// remote are the commands that ran on dest, in order.
func remote(t *testing.T, fix *fixture, dest string) []string {
	t.Helper()

	var commands []string

	for line := range strings.Lines(fix.read(t, "remote")) {
		if command, found := strings.CutPrefix(strings.TrimSuffix(line, "\n"), dest+": "); found {
			commands = append(commands, command)
		}
	}

	return commands
}

func TestClientsGetTheBinaryPackagesOfTheHost(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)
	// The second client keeps its own Portage configuration.
	fix.write(t, "client.sh", `[ "$dest $*" != "`+vm2+` /usr/local/sbin/keeps" ] || exit 0`)

	got := fix.run(t, colorOff)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "Clients updated: "+vm1+" "+vm2)

	want := []string{
		"true",
		"/usr/local/sbin/keeps",
		"/usr/local/sbin/prepare",
		"awk 'NF && $1 !~ /^#/ {if (NF < 3) exit 1; print \"share\", $2, $3, \"defaults\"}' /etc/fstab",
		"command -v sermoctl",
		"mountpoint -q -- /usr/portage",
		"mount /usr/portage",
		"/usr/local/sbin/mounted",
		toolchain,
		"emerge --ask=n --color n -u1K portage",
		clientWorld,
		revdepCheck,
		"umount /usr/portage",
		"/usr/local/sbin/finish",
	}
	for _, dest := range []string{vm1, vm2} {
		if commands := remote(t, fix, dest); !slices.Equal(commands, want) {
			t.Errorf("%s ran\n%s\nwant\n%s", dest, strings.Join(commands, "\n"), strings.Join(want, "\n"))
		}
	}

	// Only the first takes the configuration of this host, without glus.yml, which holds secrets.
	copies := fix.calls(t, "rsync")
	if len(copies) != 1 ||
		!strings.HasSuffix(copies[0], " -a -i --delete-during -e "+strings.TrimSuffix(sshPrefix, " -- ")+
			" --exclude=/glus.yml --exclude=/glus.conf --exclude=savedconfig "+fix.dir+"/etc/portage/ "+vm1+":/etc/portage/") {
		t.Errorf("copies %q", copies)
	}

	// The clients clean nothing unless glus.yml says so, and nothing runs here but the copy.
	assertLacks(t, fix.read(t, "remote"), "--depclean")
	assertLacks(t, allCalls(t, fix), "emerge")
}

func TestClientRefusesUnknownMountState(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"1", "127", "255"} {
		fix := clientsFixture(t, clientsCommand, twoClients)
		fix.write(t, "client.sh", `case "$*" in "mountpoint "*) exit `+status+` ;; esac`)

		got := fix.run(t, colorOff)
		if got.status == 0 {
			t.Fatalf("accepted mountpoint status %s", status)
		}

		assertContains(t, got.stderr, "Unable to determine mount state")
		assertLacks(t, fix.read(t, "remote"), ": mount ", ": umount ", ": emerge ")
	}
}

// Only the unmounts at the end of a run that a signal stopped told in the summary what stayed mounted on a client.
func TestTheSummaryTellsWhatStaysMountedOnAClient(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)
	fix.write(t, "client.sh", `[ "$dest $*" != "`+vm1+` umount /usr/portage" ] || exit 32`)

	got := fix.run(t, colorOff)
	assertStatus(t, got, 1)
	assertContains(t, got.stdout, "\nStill mounted: "+vm1+":/usr/portage\n")
}

func TestASignalUnmountsTheTreesOfTheClient(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)
	fix.write(t, "client.sh", `case "$*" in
"`+clientWorld+`") sleep 60 & echo "$!" >"$FAKES/child.pid"; wait ;;
esac`)

	signals := make(chan os.Signal, 1)
	done := make(chan outcome, 1)

	go func() { done <- fix.runWith(t, signals, colorOff) }()

	waitForChild(t, fix)

	signals <- syscall.SIGTERM

	var got outcome

	select {
	case got = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not stop")
	}

	assertStatus(t, got, 143)

	// The client does not keep the trees of this host mounted, and the next one does not start.
	commands := remote(t, fix, vm1)
	if len(commands) == 0 || commands[len(commands)-1] != "umount /usr/portage" {
		t.Errorf("%s ran\n%s\nwant the trees unmounted last", vm1, strings.Join(commands, "\n"))
	}

	if commands := remote(t, fix, vm2); len(commands) > 0 {
		t.Errorf("%s ran %q", vm2, commands)
	}
}

func TestClientsChooseAmongThoseOfGlusYml(t *testing.T) {
	t.Parallel()

	clients := []string{vm1, vm2, "admin@db.example.org"}

	for _, test := range []struct {
		names, want []string
		problems    int
	}{
		{names: nil, want: clients, problems: 0},
		{names: []string{vm1}, want: []string{vm1}, problems: 0},
		// By its host, the first label of its host, without telling case apart.
		{names: []string{"vm1.example.com", "VM2"}, want: []string{vm1, vm2}, problems: 0},
		// A regular expression matches a whole name, and the order is that of glus.yml.
		{names: []string{"db|vm2"}, want: []string{vm2, "admin@db.example.org"}, problems: 0},
		{names: []string{"vm"}, want: []string{}, problems: 1},
		{names: []string{"vm2", "nope", "("}, want: []string{vm2}, problems: 2},
	} {
		got, problems := chooseClients(clients, test.names)
		if !slices.Equal(got, test.want) || len(problems) != test.problems {
			t.Errorf("%q: chose %q with %q", test.names, got, problems)
		}
	}
}

func TestClientsRefuseWhatTheyCannotUpdate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		conf, want string
		args       []string
	}{
		{conf: "", want: "glus.yml has none", args: nil},
		{conf: twoClients, want: "nope: no client of GLUS_CLIENTS matches it", args: []string{"--", "nope"}},
		{conf: "clients:\n  - root@bad!host\n", want: "Invalid client in GLUS_CLIENTS: root@bad!host", args: nil},
		{conf: "clients:\n  - -oProxyCommand=x\n", want: "Invalid client in GLUS_CLIENTS: -oProxyCommand=x", args: nil},
		// The hooks of the clients run there: only the one that runs here must exist here.
		{conf: twoClients + "  before_clients: no-such-hook\n", want: "Invalid GLUS_BEFORE_CLIENTS", args: nil},
	} {
		fix := clientsFixture(t, clientsCommand, test.conf)

		got := fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, test.want)
		assertLacks(t, got.stderr, "GLUS_CLIENT_PREPARE")

		if fix.exists("remote") {
			t.Errorf("%q: ran %s", test.conf, fix.read(t, "remote"))
		}
	}
}

func TestClientsChosenOnTheCommandLine(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)

	assertStatus(t, fix.run(t, colorOff, quietFlag, "vm2"), 0)

	if remote(t, fix, vm1) != nil || remote(t, fix, vm2) == nil {
		t.Errorf("ran %s", fix.read(t, "remote"))
	}
}

func TestOnlyARunOfEveryClientReportsToItsCheck(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args  []string
		pings int
	}{
		{args: nil, pings: 2},
		{args: []string{"vm2"}, pings: 0},
	} {
		fix := clientsFixture(t, clientsCommand, twoClients+"healthchecks:\n  clients: "+pingURL+"\n")

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), 0)

		if pings := fix.pings(); len(pings) != test.pings {
			t.Errorf("%q: pings %q", test.args, pings)
		}
	}
}

func TestAPlanReadsNoClient(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients+"clients_clean: true\n")

	got := fix.run(t, colorOff, planFlag)
	assertStatus(t, got, 0)

	commands := planned(got.stdout, "[INFO] Plan command: ")
	for _, want := range []string{
		sshPrefix + vm1 + " true", sshPrefix + vm1 + " /usr/local/sbin/keeps", sshPrefix + vm2 + " " + clientWorld,
		sshPrefix + vm2 + " " + simulation, sshPrefix + vm2 + " /usr/local/sbin/finish",
	} {
		if !slices.Contains(commands, want+" ") {
			t.Errorf("%q is not planned:\n%s", want, got.stdout)
		}
	}

	assertContains(t, got.stdout, "Plan command: rsync -a -i --delete-during")
	assertLacks(t, got.stdout, "Clients updated")

	if fix.exists("remote") || fix.exists("calls") && fix.calls(t, "rsync") != nil {
		t.Errorf("ran %s", fix.read(t, "calls"))
	}
}

func TestAPretendRunChangesNoClient(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients+"clients_clean: true\n")

	assertStatus(t, fix.run(t, colorOff, quietFlag, pretendFlag, vm1), 0)

	commands := strings.Join(remote(t, fix, vm1), "\n")
	assertContains(t, commands, "/usr/local/sbin/keeps\nawk", "emerge --ask=n --color n -p -uKDN world",
		"emerge --ask=n --color n --with-bdeps=n --pretend --depclean\nsh -c")
	// The hooks that change the client, and the removal, do not run.
	assertLacks(t, commands, "prepare", "/usr/local/sbin/mounted", "finish", "--depclean =")

	if copies := fix.calls(t, "rsync"); len(copies) != 1 || !strings.Contains(copies[0], " -n -e ") {
		t.Errorf("copies %q", copies)
	}
}

func TestClientsRemoveWhatNothingUsesAfterTheirWorld(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients+"clients_clean: true\n")
	// vm2's world fails: depclean would remove what the packages it left behind still use.
	fix.write(t, "client.sh", `case "$dest $*" in
"`+vm2+` emerge "*"world"*) exit 1 ;;
"`+vm1+` sh -c "*) exit 0 ;;
esac`)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "Clients with errors: "+vm2)
	assertContains(t, strings.Join(remote(t, fix, vm1), "\n"),
		clientWorld+"\n"+simulation+"\nsh -c ", "\nemerge --ask=n --color n --with-bdeps=n --depclean =app-misc/old-1 "+
			"=app-misc/svc-1\n"+revdepCheck)
	assertLacks(t, strings.Join(remote(t, fix, vm2), "\n"), "--depclean")
}

func TestClientsKeepWhatTheyUse(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients+"clients_clean: true\n")
	fix.write(t, "client.sh", `case "$*" in
"sh -c "*) printf 'F\tapp-misc/svc-1\t/etc/init.d/svc\nS\t/etc/runlevels/default/svc\t/etc/init.d/svc\n'
	exit 0 ;;
esac`)

	got := fix.run(t, colorOff, quietFlag, vm1)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "Depclean cancelled on "+vm1, "  app-misc/svc-1: service svc in runlevel default",
		"emerge --noreplace", "Clients with errors: "+vm1)
	assertLacks(t, fix.read(t, "remote"), "--depclean =")
	// The client is still checked and its trees unmounted.
	assertContains(t, strings.Join(remote(t, fix, vm1), "\n"), revdepCheck+"\numount /usr/portage")
}

func TestABrokenClientStopsTheOthers(t *testing.T) {
	t.Parallel()

	// Broken libraries, a client without glus, and one whose connection is lost, which glus told as broken libraries.
	for _, status := range []string{"1", "127", "255"} {
		fix := clientsFixture(t, clientsCommand, twoClients)
		fix.write(t, "client.sh", `[ "$dest $*" != "`+vm1+` `+revdepCheck+`" ] || exit `+status)

		got := fix.run(t, colorOff, quietFlag)
		assertStatus(t, got, refused)
		assertContains(t, got.stderr, vm1+": glus revdep does not find it consistent",
			"Not updated, as glus revdep did not find the client before consistent: "+vm2)
		assertLacks(t, got.stderr, "broken libraries")

		if remote(t, fix, vm2) != nil {
			t.Errorf("updated %s", vm2)
		}

		// The mail and Healthchecks get only the summary, whose commands are all of ssh.
		runs, err := filepath.Glob(filepath.Join(fix.dir, "logs", "clients-*", summaryTx))
		if err != nil || len(runs) != 1 {
			t.Fatalf("summaries %q (%v)", runs, err)
		}

		assertContains(t, fix.read(t, strings.TrimPrefix(runs[0], fix.dir+"/")), "\nClients with errors: "+vm1+"\n"+
			"Clients not updated, as glus revdep did not find the one before them consistent: "+vm2+"\n")
	}
}

func TestAFailedClientDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		client, want string
		unmounts     int
	}{
		{`[ "$dest $*" != "` + vm1 + ` true" ] || exit 255`, vm1 + ": unreachable over SSH", 0},
		{`[ "$dest $*" != "` + vm1 + ` /usr/local/sbin/keeps" ] || exit 2`, "unable to tell whether it keeps", 0},
		{`[ "$dest $*" != "` + vm1 + ` ` + toolchain + `" ] || exit 1`, "without the C library and GCC 14", 1},
		{`[ "$dest $*" != "` + vm1 + ` mount /usr/portage" ] || exit 32`, "Unable to mount /usr/portage on " + vm1, 0},
	} {
		fix := clientsFixture(t, clientsCommand, twoClients)
		fix.write(t, "client.sh", test.client)

		got := fix.run(t, colorOff, quietFlag)
		assertStatus(t, got, refused)
		assertContains(t, got.stderr, test.want, "Clients with errors: "+vm1+"\n")
		assertContains(t, strings.Join(remote(t, fix, vm2), "\n"), clientWorld)
		// What was mounted is unmounted, whatever failed after it.
		if unmounts := strings.Count(fix.read(t, "remote"), vm1+": umount "); unmounts != test.unmounts {
			t.Errorf("%s: %d unmounts:\n%s", test.want, unmounts, fix.read(t, "remote"))
		}
	}
}

func TestClientsNeedTheGCCOfTheHost(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, twoClients)
	fix.behave(t, "gcc-config", `echo '[1] none'`)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, `gcc-config -c gives "[1] none"`)

	if fix.exists("remote") {
		t.Errorf("ran %s", fix.read(t, "remote"))
	}
}

func TestTheUpdateEndsWithTheClients(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args []string
		want bool
	}{
		{args: nil, want: true},
		{args: []string{pretendFlag}, want: false},
		{args: []string{packagesOnlyFlag, "app-misc/bar"}, want: false},
	} {
		fix := clientsFixture(t, updateCommand, twoClients)

		got := fix.run(t, append([]string{noSync, noSec, colorOff, planFlag}, test.args...)...)
		assertStatus(t, got, 0)

		at := strings.Index(got.stdout, "Update clients")
		if (at >= 0) != test.want || test.want && at > strings.Index(got.stdout, "Check systemd version") {
			t.Errorf("%q:\n%s", test.args, got.stdout)
		}
	}
}

// localDepclean is a host whose emerge selects two packages for depclean, one with a library.
func localDepclean(t *testing.T, conf string) *fixture {
	t.Helper()

	fix := clientsFixture(t, cleanCommand, conf)
	fix.sys.root = t.TempDir()
	vdbtest.File(t, fix.sys.root, "/proc/sys/kernel/osrelease", "6.12\n")
	vdbtest.Install(t, fix.sys.root, "app-misc/old-1", "0", "obj /usr/bin/old digest 1")
	vdbtest.Install(t, fix.sys.root, "app-misc/svc-1", "0", "obj /usr/lib64/libsvc.so digest 1")
	fix.behave(t, emergeFn, `case "$*" in *"--pretend --depclean") printf '%s\n' "`+selected+`" ;; esac`)

	return fix
}

func TestStaleSelectionIsCheckedOnlyTwice(t *testing.T) {
	t.Parallel()
	fix := localDepclean(t, "")

	err := os.RemoveAll(fix.sys.root + "/var/db/pkg/app-misc/old-1")
	if err != nil {
		t.Fatal(err)
	}

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "selection is stale")

	calls := allCalls(t, fix)
	if strings.Count(calls, "--pretend --depclean") != 2 {
		t.Errorf("simulation count: %s", calls)
	}

	assertLacks(t, calls, "--depclean =")
}

func TestTheHostRemovesWhatNothingUses(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, "")

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)
	assertContains(t, allCalls(t, fix), "emerge --ask=n --color n --pretend --depclean\n"+
		"emerge --ask=n --color n --depclean =app-misc/old-1 =app-misc/svc-1\n"+cleanDistfiles)

	assertLacks(t, fix.read(t, "calls"), "\nsh -c ")
}

func TestTheHostKeepsWhatItUses(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, "")
	vdbtest.File(t, fix.sys.root, "/proc/42/comm", "svc\n")
	vdbtest.File(t, fix.sys.root, "/proc/42/maps", "0-1 r-xp 0 0:0 1 /usr/lib64/libsvc.so\n")

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "Depclean cancelled: it would remove packages in use",
		"  app-misc/svc-1: /usr/lib64/libsvc.so is used by 42 (svc)\n")
	assertLacks(t, got.stderr, "app-misc/old-1:")
	assertLacks(t, allCalls(t, fix), "--depclean =")
}

func TestTheHostKeepsThePackagesOfItsClients(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, twoClients)
	root := fix.sys.root
	vdbtest.Install(t, root, "app-misc/both-1", "0")
	fix.behave(t, glusFn, `[ "$1 $2" != "eclean -e" ] || cat "$3" >>"$FAKES/excluded"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	calls := allCalls(t, fix)
	assertContains(
		t,
		calls,
		"emerge --ask=n --color n --exclude=app-misc/both --exclude=app-misc/theirs --pretend --depclean",
		"\n"+ecleanCall+" -e ",
	)
	// The binary packages of what only the clients have stay: the host keeps those it has installed.
	if excluded := fix.read(t, "excluded"); excluded != "app-misc/theirs\n" {
		t.Errorf("excluded %q", excluded)
	}
}

func TestTheHostKeepsWhatItsEcleanExcludes(t *testing.T) {
	t.Parallel()

	// glus eclean reads /etc/eclean/packages.exclude only without -e: the exclusions of the system go into the
	// file.
	fix := localDepclean(t, twoClients)
	root := fix.sys.root
	vdbtest.Install(t, root, "app-misc/both-1", "0")
	vdbtest.File(t, root, "/etc/eclean/packages.exclude", "# kept\napp-misc/mine")
	fix.behave(t, glusFn, `[ "$1 $2" != "eclean -e" ] || cat "$3" >>"$FAKES/excluded"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	if excluded := fix.read(t, "excluded"); excluded != "# kept\napp-misc/mine\napp-misc/theirs\n" {
		t.Errorf("excluded %q", excluded)
	}
}

func TestTheHostKeepsBinariesWhenItsExclusionLinkBreaks(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, twoClients)
	vdbtest.Link(t, fix.sys.root, "/etc/eclean/packages.exclude", "missing")

	got := fix.run(t, colorOff, quietFlag)
	assertLacks(t, allCalls(t, fix), ecleanCall+" -e ", cleanPackages)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, "Binary packages kept", "/etc/eclean/packages.exclude")
}

func TestTheHostKeepsThePackagesWhateverTheirNames(t *testing.T) {
	t.Parallel()

	// eclean took dev-libs/libsigc++ for a pattern of file names, which keeps no binary package; glus eclean keeps
	// the package.
	fix := localDepclean(t, twoClients)
	root := fix.sys.root
	vdbtest.Install(t, root, "app-misc/both-1", "0")
	fix.write(t, "client.sh", `case "$*" in
"find -L /var/db/pkg/ "*) printf '/var/db/pkg/app-misc/theirs-1\n/var/db/pkg/dev-libs/libsigc++-3.6.0\n'; exit 0 ;;
esac`)
	fix.behave(t, glusFn, `[ "$1 $2" != "eclean -e" ] || cat "$3" >>"$FAKES/excluded"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	if excluded := fix.read(t, "excluded"); excluded != "app-misc/theirs\ndev-libs/libsigc++\n" {
		t.Errorf("excluded %q", excluded)
	}
}

func TestTheHostCleansNothingWithoutThePackagesOfItsClients(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, twoClients)
	fix.write(t, "client.sh", `case "$*" in "find "*) exit 255 ;; esac`)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, vm1+": unable to tell its installed packages", "Depclean skipped")
	assertLacks(t, allCalls(t, fix), "--depclean")
}

// A client that answers without a package, as find does for a link that no slash ends, would have the host remove
// what it builds for it.
func TestTheHostCleansNothingWhenAClientTellsNoPackages(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, twoClients)
	fix.write(t, "client.sh", `case "$*" in "find "*) exit 0 ;; esac`)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, refused)
	assertContains(t, got.stderr, vm1+": unable to tell its installed packages", "Depclean skipped")
	assertLacks(t, allCalls(t, fix), "--depclean", ecleanCall)
	assertContains(t, fix.read(t, "remote"), "find -L /var/db/pkg/ -mindepth 2")
}

func TestRemoteWords(t *testing.T) {
	t.Parallel()

	if got := here().argv("true"); !slices.Equal(got, []string{"true"}) {
		t.Errorf("here: %q", got)
	}
}

func TestTheHostRemovesNothingItCannotCheck(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ emerge, want string }{
		{emerge: "exit 1", want: "The simulation of depclean failed: nothing is removed"},
		{emerge: `printf '%s\n' "` + selected + `"`, want: "Unable to tell what is in use: nothing"},
	} {
		fix := localDepclean(t, "")
		fix.behave(t, emergeFn, `case "$*" in *"--pretend --depclean") `+test.emerge+` ;; esac`)

		err := os.Remove(fix.sys.root + "/var/db/pkg/app-misc/svc-1/CONTENTS")
		if err != nil {
			t.Fatal(err)
		}

		got := fix.run(t, colorOff, quietFlag)
		assertStatus(t, got, refused)
		assertContains(t, got.stderr, test.want)
		assertLacks(t, allCalls(t, fix), "--depclean =")
	}
}

// A client whose /var/db/pkg/app-misc is a link to a directory elsewhere, as after moving a part of a full
// /var. Its packages counted as not installed, and the host removed the binary packages that it builds for it.
func TestTheHostKeepsThePackagesOfALinkedCategoryOfAClient(t *testing.T) {
	t.Parallel()

	fix := localDepclean(t, twoClients)
	root := fix.sys.root
	vdbtest.Install(t, root, "app-misc/both-1", "0")
	vdbtest.Install(t, fix.dir+"/client", "dev-libs/whole-1", "0")
	vdbtest.File(t, fix.dir, "/client/srv/pkg/theirs-1/CONTENTS", "")
	vdbtest.Link(t, fix.dir, "/client/var/db/pkg/app-misc", "../../../srv/pkg")
	// The client has a find of its own, below the directory that stands for its root.
	fix.write(t, "client.sh", `case "$*" in "find "*) command=$*
	eval "${command/\/var/$FAKES/client/var}"
	exit ;;
esac`)

	find, err := exec.LookPath("find")
	if err != nil {
		t.Fatal(err)
	}

	fix.link(t, "bin/find", find)
	fix.behave(t, glusFn, `[ "$1 $2" != "eclean -e" ] || cat "$3" >>"$FAKES/excluded"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), 0)

	if excluded := fix.read(t, "excluded"); excluded != "app-misc/theirs\ndev-libs/whole\n" {
		t.Errorf("excluded %q; want the packages of both categories", excluded)
	}
}

func TestGCCSlotRejectsNonZeroExitStatus(t *testing.T) {
	t.Parallel()

	fix := clientsFixture(t, clientsCommand, "clients:\n  - "+vm1+"\n")
	fix.behave(t, "gcc-config", `printf 'x86_64-pc-linux-gnu-15\n'; exit 1`)

	got := fix.run(t, colorOff, quietFlag)
	if got.status == 0 || len(remote(t, fix, vm1)) != 0 {
		t.Fatalf("clients with failing gcc-config = %d, remote %q; want non-zero and no remote calls",
			got.status, remote(t, fix, vm1))
	}
}
