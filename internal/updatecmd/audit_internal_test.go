package updatecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	auditPasswd = "root:x:0:0:root:/root:/bin/bash\n" +
		"bin:x:1:1:bin:/bin:/bin/false\n" +
		"svc:x:200:200:System user; svc:/var/lib/svc:/sbin/nologin\n" +
		"alice:x:1000:1000:Alice:/home/alice:/bin/bash\n"
	auditGroup  = "root:x:0:\nbin:x:1:\nshadow:x:42:\nsvc:x:200:\nextra:x:300:svc\nalice:x:1000:\n"
	auditShadow = "root:$6$fixture$notahash:20000:0:99999:7:::\nbin:*:20000:0:99999:7:::\n" +
		"svc:!:20000:0:99999:7:::\nalice:$y$fixture$notahash:20000:0:99999:7:::\n"
	auditGshadow = "root:::\nbin:::\nshadow:::\nsvc:!::\nextra:!::svc\nalice:!::\n"
	// suContent is the content of /usr/bin/su that sys-apps/shadow-4 installed, with suMD5 its checksum.
	suContent    = "su binary\n"
	suMD5        = "0b6b28d4c5449fedc1de444c4dff57ec"
	auditWalked  = " paths walked, each with its user and group\n"
	safeSettings = "permitrootlogin prohibit-password\npermitemptypasswords no\nstrictmodes yes\n"
)

// auditTree is the system that glus audit checks in a test: owners gives files their user and group by their names,
// for the tests cannot give files to other users; every other file is root's.
type auditTree struct {
	t      *testing.T
	owners map[string][2]uint32
	dir    string
}

// auditFixture is a healthy system: root, a service and a person with their homes, groups and passwords, the files
// of the accounts private where they hold passwords, the acct-user and acct-group packages of the service, a setuid
// su as its package installed it, and an SSH server whose settings let no one in too easily.
func auditFixture(t *testing.T, conf string) (*fixture, *auditTree) {
	t.Helper()

	fix := newFixture(t, conf)
	tree := &auditTree{t: t, owners: map[string][2]uint32{}, dir: filepath.Join(fix.dir, "root")}
	fix.sys.root = tree.dir
	fix.sys.owner = tree.owner

	for _, dir := range []string{"/", "/etc", "/etc/ssh", "/usr", "/usr/bin", "/var", "/var/lib", "/dev", "/home"} {
		tree.mkdir(dir, 0o755)
	}

	tree.mkdir("/tmp", fs.ModeSticky|fs.ModePerm)
	tree.mkdir("/var/tmp", fs.ModeSticky|fs.ModePerm)
	tree.mkdir("/root", 0o700)
	tree.link("/bin", "usr/bin")
	tree.file("/usr/bin/bash", "bash", 0o755)
	tree.file("/usr/bin/su", suContent, fs.ModeSetuid|0o755)

	tree.accounts()

	environment, err := os.ReadFile(filepath.Join("testdata", "acct-user-svc.environment.bz2"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Install(t, tree.dir, "acct-user/svc-0", "0", "dir /var/lib/svc")
	vdbtest.File(t, tree.dir, "/var/db/pkg/acct-user/svc-0/environment.bz2", string(environment))
	vdbtest.Install(t, tree.dir, "acct-group/svc-0", "0")
	vdbtest.Install(t, tree.dir, "sys-apps/shadow-4", "0", "dir /usr", "dir /usr/bin",
		"obj /usr/bin/su "+suMD5+" 1700000000")

	fix.fake(t, sshdFn)
	fix.behave(t, sshdFn, "printf '"+strings.ReplaceAll(safeSettings, "\n", `\n`)+"'")

	return fix, tree
}

// accounts writes the files of the accounts, and the homes of alice and svc.
func (tree *auditTree) accounts() {
	tree.file(passwdFile, auditPasswd, 0o644)
	tree.file(groupFile, auditGroup, 0o644)
	tree.file(shadowFile, auditShadow, 0o640)
	tree.file(gshadowFile, auditGshadow, 0o640)
	tree.own("shadow", 0, 42)
	tree.own("gshadow", 0, 42)
	tree.file("/etc/shells", "# Login shells\n/bin/bash\n", 0o644)
	tree.file("/etc/ssh/sshd_config", "PermitRootLogin prohibit-password\n", 0o644)
	tree.file("/etc/ssh/ssh_host_ed25519_key", "private", 0o600)
	tree.file("/etc/ssh/ssh_host_ed25519_key.pub", "public", 0o644)

	tree.mkdir("/home/alice", 0o700)
	tree.own("alice", 1000, 1000)
	tree.mkdir("/home/alice/.ssh", 0o700)
	tree.own(".ssh", 1000, 1000)
	tree.file("/home/alice/.ssh/authorized_keys", "ssh-ed25519 key", 0o600)
	tree.own("authorized_keys", 1000, 1000)
	tree.file("/home/alice/.ssh/id_ed25519", "private", 0o600)
	tree.own("id_ed25519", 1000, 1000)
	tree.file("/home/alice/.ssh/id_ed25519.pub", "public", 0o644)
	tree.own("id_ed25519.pub", 1000, 1000)
	tree.file("/home/alice/.ssh/id_rsa.pub.bak-20260102", "public", 0o644)
	tree.own("id_rsa.pub.bak-20260102", 1000, 1000)
	tree.file("/home/alice/.ssh/id_rsa.pub~", "public", 0o644)
	tree.own("id_rsa.pub~", 1000, 1000)
	tree.mkdir("/var/lib/svc", 0o750)
	tree.own("svc", 200, 200)
}

// owner is the user and group of the file of info, by its name.
func (tree *auditTree) owner(info fs.FileInfo) (uint32, uint32) {
	ids := tree.owners[info.Name()]

	return ids[0], ids[1]
}

// own gives the files called base the user uid and the group gid.
func (tree *auditTree) own(base string, uid, gid uint32) {
	tree.owners[base] = [2]uint32{uid, gid}
}

// mkdir creates the directory name with mode, and its parents with 0755.
func (tree *auditTree) mkdir(name string, mode fs.FileMode) {
	tree.t.Helper()

	host := filepath.Join(tree.dir, name)

	err := os.MkdirAll(host, 0o755) //nolint:gosec // Others enter the directories of a system, as its walk does.
	if err == nil {
		// Chmod sets what the umask takes from MkdirAll, and the sticky bit.
		err = os.Chmod(host, mode)
	}

	if err != nil {
		tree.t.Fatal(err)
	}
}

// file writes the file name with content and mode, and its parents with 0755.
func (tree *auditTree) file(name, content string, mode fs.FileMode) {
	tree.t.Helper()

	host := filepath.Join(tree.dir, name)

	err := os.MkdirAll(filepath.Dir(host), 0o755) //nolint:gosec // Others enter the directories of a system.
	if err == nil {
		err = os.WriteFile(host, []byte(content), 0o600)
	}

	if err == nil {
		err = os.Chmod(host, mode)
	}

	if err != nil {
		tree.t.Fatal(err)
	}
}

func (tree *auditTree) link(name, target string) {
	tree.t.Helper()

	err := os.Symlink(target, filepath.Join(tree.dir, name))
	if err != nil {
		tree.t.Fatal(err)
	}
}

func (tree *auditTree) chmod(name string, mode fs.FileMode) {
	tree.t.Helper()

	err := os.Chmod(filepath.Join(tree.dir, name), mode)
	if err != nil {
		tree.t.Fatal(err)
	}
}

func (f *fixture) audit(t *testing.T, args ...string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := runAudit(context.Background(), args, f.env, &stdout, &stderr, f.sys)

	return outcome{stdout: stdout.String(), stderr: stderr.String(), status: status}
}

func TestAuditFindsNothingOnAHealthySystem(t *testing.T) {
	t.Parallel()

	fix, _ := auditFixture(t, "")

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "GLUS audit on ", ": nothing needs attention\n",
		"\n  ok         base-layout: the base directories have their owners and modes\n",
		"\n  ok         sensitive-files: 10 files of the accounts, logins and root's programs have their owners and "+
			"modes\n",
		"\n  ok         preload: no /etc/ld.so.preload\n",
		"\n  skipped    sysctl: no /proc/sys\n",
		"\n  ok         passwd: 4 accounts, each with its own name and UID\n",
		"\n  ok         group: 6 groups, each with its own name and GID\n",
		"\n  ok         shadow: a line in /etc/shadow for each account, and in /etc/gshadow for each group\n",
		"\n  ok         superusers: only root has UID 0\n",
		"\n  ok         primary-groups: the primary group of every account exists\n",
		"\n  ok         packaged-accounts: 2 account packages applied as installed\n",
		"\n  ok         removed-accounts: none\n",
		"\n  ok         homes: every account that logs in has its home, and no one else can write any home\n",
		"\n  ok         passwords: every account has a strong password or none that logs in\n",
		"\n  ok         login-shells: every login shell is a program of /etc/shells\n",
		"\n  ok         ssh-files: only their accounts can change the SSH files of the homes\n",
		"\n  ok         sshd: no setting lets someone log in too easily\n",
		"\n  ok         listening: no socket waits for connections\n",
		auditWalked,
		"\n  ok         setuid-files: 1 setuid or setgid file, each as its package installed it\n",
		"\n  ok         capabilities: 0 files with capabilities, each as its package installed it\n",
		"\n  ok         world-writable: no file that everyone can write, and the sticky bit on the directories that "+
			"everyone can write\n")
}

// brokenAccounts writes accounts with a problem of each kind that the checks of the accounts report, and removes
// /etc/gshadow.
func (tree *auditTree) brokenAccounts() {
	tree.file(passwdFile, auditPasswd+
		"toor:$6$fixture$inpasswd:0:0::/root:/bin/bash\n"+
		"bob:x:1001:1001::/home/bob:/bin/zsh\n"+
		"carol:x:1002:1000::/home/carol:/bin/bash\n"+
		"daemon:x:2:2::/var/spool/daemon:/bin/sh\n"+
		"web:x:300:300::/srv/web:/sbin/nologin\n"+
		"old:x:201:201:A user for old; user account removed @ 2026-01-02:/var/lib/old:/sbin/nologin\n"+
		"nobody:x:65534\n"+
		"op:x:700:1000::/home/op:/bin/bash\n"+
		"dev:x:701:1000::/home/dev:/bin/bash\n"+
		"lp:x:4:7:lp:/var/spool/lpd:/bin/false\n"+
		"operator:x:11:0:operator:/root:/bin/bash\n"+
		"qa:x:202:200::/var/lib/qa:/bin/bash\n", 0o644)
	// With UID_MIN at 500, op and dev are people, not system accounts that log in with a password.
	tree.file("/etc/login.defs", "# Accounts\nUID_MIN\t\t 500\nUID_MAX 60000\n", 0o644)
	tree.file("/home/op", "", 0o644)
	tree.mkdir("/home/dev", 0o770)
	tree.own("dev", 701, 1000)
	tree.file(groupFile, strings.Replace(auditGroup, "extra:x:300:svc", "extra:x:300:svc,ghost", 1)+
		"old:x:201:\ndaemon:x:2:\ndup:x:200:\nlp:x:7:\n", 0o644)
	tree.file(shadowFile, strings.Replace(auditShadow, "$y$fixture$notahash", "$1$fixture$md5", 1)+
		"carol:!:20000::::::\ndaemon::20000::::::\nweb:!:20000::::::\nold:$6$fixture$notahash:20000::::::\n"+
		"stray:!:20000::::::\nop:$6$fixture$notahash:20000::::::\ndev:$6$fixture$notahash:20000::::::\n"+
		"lp:*:20000::::::\noperator:*:20000::::::\nqa:!:20000::::::\n", 0o640)
	tree.file("/usr/bin/sh", "sh", 0o755)
	tree.mkdir("/home/carol", 0o770)
	tree.own("carol", 1000, 1000)
	tree.mkdir("/srv/web", 0o777)
	tree.file("/var/lib/old/data", "", 0o600)
	tree.own("data", 201, 201)

	err := os.Remove(filepath.Join(tree.dir, gshadowFile))
	if err != nil {
		tree.t.Fatal(err)
	}
}

func TestAuditTellsTheProblemsOfTheAccounts(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.brokenAccounts()

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  passwd: 2 problems; the accounts of a shared UID own each other's files\n"+
			"               /etc/passwd line 11: 3 fields, not 7\n"+
			"               UID 0: root, toor\n",
		"\n  attention  group: 2 problems; grpck -r lists them too\n"+
			"               group extra: member ghost has no account\n"+
			"               GID 200: svc, dup\n",
		"\n  attention  shadow: 3 problems; pwck -r and grpck -r list them too\n"+
			"               toor: its password is in /etc/passwd, which everyone reads\n"+
			"               bob: no line in /etc/shadow\n"+
			"               /etc/shadow line 9: stray does not exist\n",
		"\n  attention  superusers: 1 problem; only root may have UID 0\n"+
			"               toor has UID 0, as root\n",
		"\n  attention  primary-groups: 1 account\n"+
			"               bob: GID 1001 has no group\n",
		"\n  attention  removed-accounts: 1 account; userdel NAME removes one, once nothing needs its files\n"+
			"               old (UID 201): removed 2026-01-02, not locked, owns 1 file\n",
		"\n  attention  homes: 6 accounts\n"+
			"               bob: its home /home/bob does not exist\n"+
			"               carol: its home /home/carol belongs to alice\n"+
			"               daemon: its home /var/spool/daemon does not exist\n"+
			"               web: everyone can write its home /srv/web\n"+
			"               op: its home /home/op is not a directory\n"+
			"               dev: its group can write its home /home/dev\n",
		"\n  attention  passwords: 2 accounts; set a new password, or lock the account with passwd -l NAME\n"+
			"               alice: hashed with MD5\n"+
			"               daemon: no password\n",
		"\n  attention  login-shells: 3 problems\n"+
			"               bob: its shell /bin/zsh is not a program\n"+
			"               daemon: its shell /bin/sh is not in /etc/shells\n"+
			"               daemon: a system account with a login shell and an unlocked password\n")
}

func TestAuditComparesTheAccountsWithTheirPackages(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file(passwdFile, strings.Replace(auditPasswd, "/var/lib/svc:/sbin/nologin", "/var/lib/svc:/bin/false", 1)+
		"gone:x:202:200:A user for gone; user account removed @ 2026-01-02:/dev/null:/sbin/nologin\n", 0o644)
	tree.file(groupFile, strings.Replace(auditGroup, "extra:x:300:svc", "extra:x:300:", 1), 0o644)
	tree.file(gshadowFile, strings.Replace(auditGshadow, "extra:!::svc", "extra:!::", 1), 0o640)
	tree.own("svc", 0, 0)
	vdbtest.Install(t, tree.dir, "acct-group/missing-0", "0")
	vdbtest.Install(t, tree.dir, "acct-user/ghost-0", "0")
	vdbtest.Install(t, tree.dir, "acct-user/gone-0", "0")

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  packaged-accounts: 5 problems; emerge --oneshot the package to apply them again\n"+
			"               group missing: none, though acct-group/missing-0 is installed\n"+
			"               ghost: no account, though acct-user/ghost-0 is installed\n"+
			"               gone: marked as removed, though acct-user/gone-0 is installed\n"+
			"               svc: shell /bin/false, acct-user/svc-0 sets /sbin/nologin\n"+
			"               svc: not in extra, where acct-user/svc-0 puts it\n",
		"\n               gone (UID 202): removed 2026-01-02, though acct-user/gone is installed\n")
	// A home that root owns instead is no risk; one that someone else owns, or that others can read, is.
	assertLacks(t, got.stdout, "its home /var/lib/svc")

	tree.own("svc", 1000, 200)
	tree.chmod("/var/lib/svc", 0o755)

	got = fix.audit(t, "--quick")
	assertContains(t, got.stdout, "\n               svc: its home /var/lib/svc belongs to alice, not svc, mode 0755: "+
		"others can read and enter, unlike acct-user/svc-0\n")
}

func TestAuditTellsTheProblemsOfTheFiles(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.chmod("/tmp", 0o755)
	tree.chmod("/etc", 0o775)
	tree.link("/lib", "usr/lib")
	tree.chmod(shadowFile, 0o644)
	tree.own("gshadow", 0, 1000)
	tree.file("/etc/sudoers", "root ALL=(ALL) ALL\n", 0o440)
	tree.own("sudoers", 1000, 0)
	tree.file("/etc/cron.d/job", "* * * * * root true\n", 0o666)
	tree.file("/etc/ld.so.preload", "/usr/lib/libhide.so # loaded first\n\n", 0o644)
	tree.chmod("/home/alice/.ssh/authorized_keys", 0o664)
	tree.chmod("/home/alice/.ssh/id_ed25519", 0o640)
	fix.behave(t, sshdFn, `printf 'permitrootlogin yes\npermitemptypasswords yes\nstrictmodes yes\n'`)

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  base-layout: 3 directories\n"+
			"               /tmp: owned by root, mode 0755; root and 1777 wanted\n"+
			"               /etc: mode 0775: its group can write\n"+
			"               /lib: a link to usr/lib, which is not a directory\n",
		"\n  attention  sensitive-files: 4 files\n"+
			"               /etc/shadow: mode 0644: others can read\n"+
			"               /etc/gshadow: group alice, not root or shadow\n"+
			"               /etc/sudoers: owned by alice\n"+
			"               /etc/cron.d/job: mode 0666: its group can write, others can write\n"+
			"  attention  preload: ",
		"\n  attention  preload: 1 library that every program loads; make sure that you put them in "+
			"/etc/ld.so.preload\n               /usr/lib/libhide.so\n",
		"\n  attention  ssh-files: 2 problems; sshd refuses those keys while StrictModes is on\n"+
			"               /home/alice/.ssh/authorized_keys: mode 0664: its group can write\n"+
			"               /home/alice/.ssh/id_ed25519: mode 0640: its group can read\n",
		"\n  attention  sshd: 2 settings; change them in /etc/ssh/sshd_config\n"+
			"               permitemptypasswords yes\n"+
			"               permitrootlogin yes\n")
}

func TestAuditWalksTheLocalFileSystems(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "audit_exclude:\n  - /srv/skip\n")
	fix.write(
		t,
		"mountinfo",
		"30 22 0:40 / "+filepath.Join(tree.dir, "mnt", "net")+" rw shared:1 - nfs4 server:/x rw\n",
	)

	// A directory stands for what it holds of the same owner, and a file for those of the same owner beside it.
	tree.mkdir("/opt/orphan", 0o755)
	tree.own("orphan", 5000, 5000)
	tree.file("/opt/orphan/orphan-a", "", 0o644)
	tree.own("orphan-a", 5000, 5000)
	tree.file("/opt/orphan/orphan-b", "", 0o644)
	tree.own("orphan-b", 5000, 5000)
	tree.file("/opt/orphan/stranger", "", 0o644)
	tree.own("stranger", 5001, 0)

	for _, name := range []string{"loose-1", "loose-2", "loose-3"} {
		tree.file("/opt/loose/"+name, "", 0o644)
		tree.own(name, 6000, 6000)
	}

	// Others cannot reach what a closed directory holds; the walk leaves out what is excluded, mounted from the
	// network, or the containers of an account.
	tree.mkdir("/srv/open", 0o777)
	tree.file("/srv/open/inside", "", 0o666)
	tree.file("/srv/file", "", 0o666)
	tree.mkdir("/srv/closed", 0o700)
	tree.file("/srv/closed/hidden", "", 0o666)
	tree.file("/srv/skip/excluded", "", 0o666)
	tree.own("excluded", 7000, 7000)
	tree.file("/mnt/net/remote", "", 0o666)
	tree.own("remote", 7000, 7000)
	tree.file("/home/alice/.local/share/containers/storage/layer", "", 0o644)
	tree.own("layer", 7000, 7000)

	tree.file("/usr/local/bin/sneaky", "", fs.ModeSetuid|0o755)
	tree.file("/usr/local/bin/group-sneaky", "", fs.ModeSetgid|0o755)
	tree.file("/usr/bin/su", "su changed\n", fs.ModeSetuid|0o755)

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  unowned-files: 3 paths; give them an owner with chown, or delete them\n"+
			"               /opt/loose/loose-1: UID 6000 and GID 6000 without an account, and 2 more files beside it\n"+
			"               /opt/orphan: UID 5000 and GID 5000 without an account, and 2 paths below it\n"+
			"               /opt/orphan/stranger: UID 5001 without an account\n",
		"\n  attention  setuid-files: 3 files; reinstall the package of a changed file; chmod u-s,g-s a file that "+
			"nothing needs\n"+
			"               /usr/bin/su: setuid root, which differs from what sys-apps/shadow-4 installed\n"+
			"               /usr/local/bin/group-sneaky: setgid root, which no package installed\n"+
			"               /usr/local/bin/sneaky: setuid root, which no package installed\n",
		"\n  attention  world-writable: 2 paths; chmod o-w them, or chmod +t a directory that everyone shares\n"+
			"               /srv/file: a file, mode 0666\n"+
			"               /srv/open: a directory without the sticky bit, mode 0777, and 1 path below it\n")
}

// systemd allots to a service with DynamicUser= an ID without an account, which its state keeps while it is stopped.
func TestAuditLeavesTheStateOfADynamicUser(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")

	tree.mkdir("/var/lib/private/metrics", 0o755)
	tree.own("metrics", 61950, 61950)
	tree.file("/var/lib/private/metrics/samples", "", 0o644)
	tree.own("samples", 61950, 61950)
	tree.file("/var/lib/private/metrics/unpacked", "", 0o644)
	tree.own("unpacked", 5000, 61950)
	tree.file("/srv/left", "", 0o644)
	tree.own("left", 61950, 61950)

	got := fix.audit(t)
	assertContains(t, got.stdout,
		"\n  attention  unowned-files: 2 paths; give them an owner with chown, or delete them\n"+
			"               /srv/left: UID 61950 and GID 61950 without an account\n"+
			"               /var/lib/private/metrics/unpacked: UID 5000 without an account\n")
}

func TestAuditWalksAFileSystemMountedOverAnAutomount(t *testing.T) {
	t.Parallel()

	// systemd mounts /boot on its first access over the automount that waits there; /srv/net is an automount of the
	// network that is mounted; /srv/gone was a local file system that an automount now hides.
	fix, tree := auditFixture(t, "")
	fix.write(
		t,
		"mountinfo",
		"40 22 0:50 / "+filepath.Join(tree.dir, "boot")+" rw - autofs systemd-1 rw,direct\n"+
			"41 40 259:1 / "+filepath.Join(tree.dir, "boot")+" rw,relatime - ext4 /dev/nvme0n1p1 rw\n"+
			"42 22 0:51 / "+filepath.Join(tree.dir, "srv", "net")+" rw - autofs systemd-1 rw,direct\n"+
			"43 42 0:52 / "+filepath.Join(tree.dir, "srv", "net")+" rw - nfs4 server:/x rw\n"+
			"44 22 8:1 / "+filepath.Join(tree.dir, "srv", "gone")+" rw - ext4 /dev/sda1 rw\n"+
			"45 44 0:53 / "+filepath.Join(tree.dir, "srv", "gone")+" rw - autofs systemd-1 rw,direct\n",
	)

	tree.file("/boot/sneaky", "", fs.ModeSetuid|0o755)
	tree.file("/srv/net/remote", "", fs.ModeSetuid|0o755)
	tree.file("/srv/gone/hidden", "", fs.ModeSetuid|0o755)

	got := fix.audit(t)
	assertContains(t, got.stdout, "\n  attention  setuid-files: 1 file; ",
		"\n               /boot/sneaky: setuid root, which no package installed\n")
}

func TestAuditGoesOnWhenAFileGoesAwayDuringTheWalk(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/tmp/churn/a", "", 0o644)
	tree.file("/tmp/churn/b", "", 0o644)

	// The walk lists a directory before it looks at what it holds: b goes away in between, as the files of /tmp, /run
	// or a build do.
	owner := tree.owner
	fix.sys.owner = func(info fs.FileInfo) (uint32, uint32) {
		if info.Name() == "a" {
			err := os.Remove(filepath.Join(tree.dir, "tmp", "churn", "b"))
			if err != nil {
				t.Error(err)
			}
		}

		return owner(info)
	}

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitOK)
}

func TestAuditCannotTellASetuidFileThatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	// su is installed 4711: a user may run it, not read it, so its content cannot be compared with its package's.
	fix, tree := auditFixture(t, "")
	tree.file("/usr/bin/su", "su changed\n", fs.ModeSetuid|0o311)
	t.Cleanup(func() { tree.chmod("/usr/bin/su", 0o755) })

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(
		t,
		got.stdout,
		"\n  unknown    setuid-files: 1 setuid or setgid file, each as its package installed "+
			"it, but 1 path could not be read; run it as root\n",
	)
}

func TestAuditTellsAGroupPasswordWithoutGshadow(t *testing.T) {
	t.Parallel()

	// Without gshadow, a hash in group, which everyone reads, is the only password of the group.
	fix, tree := auditFixture(t, "")
	tree.file(groupFile, strings.Replace(auditGroup, "extra:x:300:svc", "extra:$6$salt$hash:300:svc", 1), 0o644)

	err := os.Remove(filepath.Join(tree.dir, gshadowFile))
	if err != nil {
		t.Fatal(err)
	}

	got := fix.audit(t, "--quick")
	assertContains(t, got.stdout, "\n  attention  shadow: 1 problem; pwck -r and grpck -r list them too\n"+
		"               group extra: its password is in /etc/group, which everyone reads\n")
}

func TestAuditQuotesTheNamesThatAUserChose(t *testing.T) {
	t.Parallel()

	// A name with a line break would write a line of the report, and one with an escape would command the terminal.
	fix, tree := auditFixture(t, "")
	tree.file("/srv/a\n  ok         passwords: \x1b[2J", "", 0o666)

	got := fix.audit(t)
	assertContains(t, got.stdout, "\n  attention  world-writable: 1 path; chmod o-w them, or chmod +t a directory "+
		"that everyone shares\n               $'/srv/a\\x0a  ok         passwords: \\x1b[2J: a file, mode 0666'\n")
}

func TestAuditLeavesOutADirectoryThatOthersCanWriteButNotEnter(t *testing.T) {
	t.Parallel()

	// Writing a directory takes searching it too: others can neither create nor delete anything in /srv/drop.
	fix, tree := auditFixture(t, "")
	tree.mkdir("/srv/drop", 0o772)
	tree.mkdir("/srv/open", 0o773)

	got := fix.audit(t)
	assertContains(t, got.stdout, "\n  attention  world-writable: 1 path; chmod o-w them, or chmod +t a directory "+
		"that everyone shares\n               /srv/open: a directory without the sticky bit, mode 0773\n")
}

func TestAuditFollowsTheLinksOfTheSSHFiles(t *testing.T) {
	t.Parallel()

	// sshd follows the links: the keys that alice accepts are those of /srv/keys, which everyone can write.
	fix, tree := auditFixture(t, "")

	err := os.RemoveAll(filepath.Join(tree.dir, "home", "alice", ".ssh"))
	if err != nil {
		t.Fatal(err)
	}

	tree.mkdir("/srv/keys", 0o777)
	tree.file("/srv/keys/keys", "ssh-ed25519 key", 0o666)
	tree.link("/srv/keys/authorized_keys", "keys")
	tree.link("/home/alice/.ssh", "/srv/keys")

	got := fix.audit(t, "--quick")
	assertContains(
		t,
		got.stdout,
		"\n  attention  ssh-files: 2 problems; sshd refuses those keys while StrictModes is on\n"+
			"               /home/alice/.ssh: mode 0777: its group can write, others can write\n"+
			"               /home/alice/.ssh/authorized_keys: mode 0666: its group can write, others can write\n",
	)
}

// A directory .ssh that audit cannot list, as a user, may hold keys that others can write: the problems found do not
// hide that some files were not looked at.
func TestAuditTellsTheSSHDirectoriesThatItCannotRead(t *testing.T) {
	t.Parallel()

	const sshDir = "/home/alice/.ssh"

	fix, tree := auditFixture(t, "")
	closedDirectory(t, tree.dir, sshDir)

	got := fix.audit(t, "--quick")
	assertContains(
		t,
		got.stdout,
		"\n  unknown    ssh-files: only their accounts can change the SSH files of the homes, "+
			"but 1 directory .ssh could not be read; ",
	)

	tree.chmod(sshDir, 0o020)

	got = fix.audit(t, "--quick")
	assertContains(
		t,
		got.stdout,
		"\n  attention  ssh-files: 1 problem; 1 directory .ssh could not be read; sshd refuses "+
			"those keys while StrictModes is on\n               "+sshDir+": mode 0020: its group can write\n",
	)
}

func TestAuditChecksWhereALinkedBaseDirectoryLeads(t *testing.T) {
	t.Parallel()

	// /usr/local/bin is in the PATH of root: whoever writes where /usr/local leads replaces what root runs.
	fix, tree := auditFixture(t, "")
	tree.mkdir("/data/local", 0o775)
	tree.own("local", 1000, 1000)
	tree.link("/usr/local", "../data/local")

	got := fix.audit(t, "--quick")
	assertContains(t, got.stdout, "\n  attention  base-layout: 1 directory\n"+
		"               /usr/local, a link to ../data/local: owned by alice, mode 0775: its group can write\n")
}

// The rsyslog of Ubuntu runs as syslog, and its package lets that group write /var/log.
func TestAuditLetsSyslogWriteTheLogsOfUbuntu(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file(groupFile, auditGroup+"syslog:x:102:\n", 0o644)
	tree.file(gshadowFile, auditGshadow+"syslog:!::\n", 0o640)
	tree.mkdir("/var/log", 0o775)
	tree.own("log", 0, 102)
	assertStatus(t, fix.audit(t, "--quick"), cli.ExitOK)

	for _, test := range []struct {
		want string
		mode fs.FileMode
		gid  uint32
	}{
		{want: "/var/log: mode 0775: its group can write\n", mode: 0o775, gid: 1000},
		{want: "/var/log: mode 0777: others can write\n", mode: 0o777, gid: 102},
	} {
		tree.chmod("/var/log", test.mode)
		tree.own("log", 0, test.gid)

		got := fix.audit(t, "--quick")
		assertStatus(t, got, cli.ExitFound)
		assertContains(t, got.stdout, test.want)
	}
}

// bindMount mounts source on target within tree, as mount --bind does, or skips the test when the process may not
// mount: run the tests under "unshare -rm" to run it.
func bindMount(t *testing.T, tree *auditTree, source, target string) string {
	t.Helper()

	tree.mkdir(target, 0o755)

	host := filepath.Join(tree.dir, target)

	err := syscall.Mount(filepath.Join(tree.dir, source), host, "", syscall.MS_BIND, "")
	if err != nil {
		t.Skip("mount --bind: ", err)
	}

	t.Cleanup(func() {
		err := syscall.Unmount(host, syscall.MNT_DETACH)
		if err != nil {
			t.Error(err)
		}
	})

	return host
}

func TestAuditWalksAFileSystemMountedTwiceWhereItIsClosestToTheRoot(t *testing.T) {
	t.Parallel()

	// /opt/chroot/usr shows /usr, as in a chroot, and sorts before it; /mnt/ro shows /srv/data mounted nosuid.
	fix, tree := auditFixture(t, "")
	tree.file("/srv/data/tool", "", fs.ModeSetuid|0o755)
	chroot := bindMount(t, tree, "/usr", "/opt/chroot/usr")
	readOnly := bindMount(t, tree, "/srv/data", "/mnt/ro")
	fix.write(t, "mountinfo", "22 1 8:1 / "+tree.dir+" rw - ext4 /dev/sda1 rw\n"+
		"30 22 8:1 /usr "+chroot+" rw - ext4 /dev/sda1 rw\n"+
		"31 22 8:1 /srv/data "+readOnly+" rw,nosuid,noexec - ext4 /dev/sda1 rw\n")

	got := fix.audit(t)
	assertContains(t, got.stdout, "\n  attention  setuid-files: 1 file; ",
		"\n               /srv/data/tool: setuid root, which no package installed\n")
	assertLacks(t, got.stdout, "/opt/chroot", "/mnt/ro")
}

func TestAuditWalksALocalFileSystemMountedWithinASkippedOne(t *testing.T) {
	t.Parallel()

	// /dev/shm is a tmpfs within the devtmpfs of /dev; what /proc, /sys or audit_exclude hold stays out.
	fix, tree := auditFixture(t, "audit_exclude:\n  - /srv/backup\n")
	fix.write(t, "mountinfo", "25 22 0:5 / "+filepath.Join(tree.dir, "dev")+" rw,nosuid - devtmpfs udev rw\n"+
		"26 25 0:23 / "+filepath.Join(tree.dir, "dev", "shm")+" rw,nodev - tmpfs shm rw\n"+
		"27 22 0:24 / "+filepath.Join(tree.dir, "sys", "fs", "cgroup")+" rw - tmpfs cgroup rw\n"+
		"28 22 0:25 / "+filepath.Join(tree.dir, "srv", "backup", "live")+" rw - ext4 /dev/sdb1 rw\n")
	tree.file("/dev/null", "", 0o666)
	tree.file("/dev/shm/sneaky", "", fs.ModeSetuid|0o755)
	tree.file("/sys/fs/cgroup/sneaky", "", fs.ModeSetuid|0o755)
	tree.file("/srv/backup/live/sneaky", "", fs.ModeSetuid|0o755)

	got := fix.audit(t)
	assertContains(t, got.stdout, "\n  attention  setuid-files: 1 file; ",
		"\n               /dev/shm/sneaky: setuid root, which no package installed\n")
	assertLacks(t, got.stdout, "/dev/null", "/sys/fs", "/srv/backup")
}

func TestAuditWalksAFileSystemMountedWithinABindMount(t *testing.T) {
	t.Parallel()

	// /export/data shows /srv/data, walked already, and the tmpfs of /export/data/disk is mounted only there.
	fix, tree := auditFixture(t, "")
	tree.mkdir("/srv/data", 0o755)
	export := bindMount(t, tree, "/srv/data", "/export/data")
	tree.mkdir("/export/data/disk", 0o755)

	disk := filepath.Join(export, "disk")

	err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "")
	if err != nil {
		t.Skip("mount tmpfs: ", err)
	}

	t.Cleanup(func() {
		err := syscall.Unmount(disk, syscall.MNT_DETACH)
		if err != nil {
			t.Error(err)
		}
	})

	tree.file("/export/data/disk/sneaky", "", fs.ModeSetuid|0o755)
	fix.write(t, "mountinfo", "22 1 8:1 / "+tree.dir+" rw - ext4 /dev/sda1 rw\n"+
		"30 22 8:1 /srv/data "+export+" rw - ext4 /dev/sda1 rw\n"+
		"31 30 0:99 / "+disk+" rw - tmpfs disk rw\n")

	got := fix.audit(t)
	assertContains(
		t,
		got.stdout,
		"\n               /export/data/disk/sneaky: setuid root, which no package installed\n",
	)
}

func TestSkippedAboveCountsADirectoryMountedElsewhere(t *testing.T) {
	t.Parallel()

	leave := map[string]string{"/export/data": mountedElsewhere, "/dev": "devtmpfs"}

	for point, want := range map[string]bool{
		"/export/data/disk": true, "/dev/shm": true, "/export/data": false, "/srv/data/disk": false,
	} {
		if skippedAbove(leave, point) != want {
			t.Errorf("skippedAbove(%s) = %t", point, !want)
		}
	}
}

func TestAuditLeavesOutTheSetuidFilesWhereTheBitDoesNothing(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	fix.write(
		t,
		"mountinfo",
		"31 22 8:17 / "+filepath.Join(tree.dir, "srv", "backup")+" rw,nosuid,nodev,noexec - xfs /dev/sdb1 rw\n"+
			"32 31 8:33 / "+filepath.Join(tree.dir, "srv", "backup", "live")+" rw,relatime - ext4 /dev/sdc1 rw\n"+
			"33 22 8:49 / "+filepath.Join(tree.dir, "srv", "data")+" rw,noexec - ext4 /dev/sdd1 rw\n",
	)

	// The setuid bit does nothing on a file system mounted nosuid or noexec, as one that keeps copies of systems; it
	// counts again on one mounted within it without them, and stops counting after it.
	tree.file("/srv/backup/copy/usr/bin/passwd", "", fs.ModeSetuid|0o755)
	tree.file("/srv/backup/copy/var/mail", "", fs.ModeSetgid|0o750)
	tree.file("/srv/backup/live/tool", "", fs.ModeSetuid|0o755)
	tree.file("/srv/backup/zz", "", fs.ModeSetuid|0o755)
	tree.file("/srv/data/tool", "", fs.ModeSetgid|0o755)

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  setuid-files: 1 file; 4 more on file systems mounted nosuid or noexec, where the bit does "+
			"nothing; reinstall the package of a changed file; chmod u-s,g-s a file that nothing needs\n"+
			"               /srv/backup/live/tool: setuid root, which no package installed\n  ")
}

func TestAuditOptions(t *testing.T) {
	t.Parallel()

	fix, _ := auditFixture(t, "")

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "\n  skipped    unowned-files: --quick leaves out the walk of the file systems\n",
		"\n  skipped    setuid-files: --quick leaves out the walk of the file systems\n",
		"\n  skipped    capabilities: --quick leaves out the walk of the file systems\n",
		"\n  skipped    world-writable: --quick leaves out the walk of the file systems\n")
	assertLacks(t, got.stdout, auditWalked)

	got = fix.audit(t, "--json")
	assertStatus(t, got, cli.ExitOK)

	var report doctorReport

	err := json.Unmarshal([]byte(got.stdout), &report)
	if err != nil || report.Attention != 0 || len(report.Checks) != 21 || report.Checks[0].Name != "base-layout" {
		t.Fatalf("JSON report %+v, %v", report, err)
	}

	got = fix.audit(t, "extra")
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "unexpected argument extra")

	got = fix.audit(t, "--help")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, "usage: glus audit [--json] [--quick]")
}

func TestAuditWithoutAccounts(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")

	err := os.Remove(filepath.Join(tree.dir, passwdFile))
	if err != nil {
		t.Fatal(err)
	}

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitIncomplete)

	for _, name := range []string{
		"passwd", "group", "shadow", "superusers", "primary-groups", "packaged-accounts", "removed-accounts", "homes",
		"passwords", "login-shells", "ssh-files", "unowned-files",
	} {
		assertContains(t, got.stdout, "\n  unknown    "+name+": read /etc/passwd: ")
	}
}

func TestAuditCannotReadTheShadowFiles(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	fix, tree := auditFixture(t, "")
	tree.chmod(shadowFile, 0)
	fix.behave(t, sshdFn, `echo 'sshd: no hostkeys available -- exiting.' >&2; exit 1`)

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout,
		"\n  unknown    shadow: read /etc/shadow: permission denied; run it as root\n",
		"\n  unknown    passwords: read /etc/shadow: permission denied; run it as root\n",
		"\n  unknown    sshd: sshd -T failed: sshd: no hostkeys available -- exiting.; run it as root\n")

	// The walk goes on after a directory that it cannot read; what found nothing cannot tell that there is nothing.
	tree.mkdir("/srv/locked", 0)
	t.Cleanup(func() { tree.chmod("/srv/locked", 0o700) })
	tree.file("/srv/file", "", 0o666)

	got = fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"\n  unknown    unowned-files: ",
		" paths walked, each with its user and group, but 1 path could not be read; "+
			"run it as root\n",
		"\n  attention  world-writable: 1 path; 1 path could not be read; chmod o-w them, or chmod +t a directory that "+
			"everyone shares\n               /srv/file: a file, mode 0666\n",
	)
}

func TestAuditWords(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want string
		mode fs.FileMode
	}{
		{"0755", 0o755},
		{"1777", fs.ModeSticky | fs.ModePerm},
		{"4755", fs.ModeSetuid | 0o755},
		{"2711", fs.ModeSetgid | 0o711},
		{"0000", 0},
	} {
		if got := octal(test.mode); got != test.want {
			t.Errorf("octal(%v) = %q; want %q", test.mode, got, test.want)
		}
	}

	if got := granted(fs.ModeDir|0o777, privateBits); got != "its group can write, others can read, write and enter" {
		t.Errorf("granted = %q", got)
	}

	for hash, want := range map[string]string{
		"$1$salt$x": "MD5", "abcdefghijklm": "DES", "_J9..salt": "DES", "$3$$x": "NT", "$6$salt$x": "",
		"$y$j9T$x": "", "$2b$10$x": "",
	} {
		if got := weakHash(hash); got != want {
			t.Errorf("weakHash(%q) = %q; want %q", hash, got, want)
		}
	}
}

func TestAuditOnDebian(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n", 0o644)
	dpkgtest.Install(t, tree.dir, dpkgtest.New("login", "1:4.16.0-2+really2.41-5"), "/usr/bin/su")
	tree.file("/usr/bin/su", "su changed\n", fs.ModeSetuid|0o755)
	tree.file("/etc/apt/sources.list.d/debian.sources", "Types: deb\n", 0o666)

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  sensitive-files: 1 file\n               /etc/apt/sources.list.d/debian.sources: mode 0666: "+
			"its group can write, others can write\n",
		"\n  attention  setuid-files: 1 file; reinstall the package of a changed file; chmod u-s,g-s a file that "+
			"nothing needs\n               /usr/bin/su: setuid root, which differs from what "+
			"login=1:4.16.0-2+really2.41-5 installed\n")
	assertLacks(t, got.stdout, "packaged-accounts", "removed-accounts")
}

// closedDirectory gives the directory name of the tree at root no permissions until the test ends. root enters it
// anyway: the test is skipped then.
func closedDirectory(t *testing.T, root, name string) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root enters every directory")
	}

	host := filepath.Join(root, name)

	info, err := os.Stat(host)
	if err == nil {
		err = os.Chmod(host, 0)
	}

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		restoreErr := os.Chmod(host, info.Mode())
		if restoreErr != nil {
			t.Error(restoreErr)
		}
	})
}

// Debian's sudo installs /etc/sudoers.d with mode 0755, and its files with 0440.
func TestSensitiveFilesTakeTheSudoersDirectoryOfDebian(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.mkdir("/etc/sudoers.d", 0o755)
	tree.file("/etc/sudoers.d/README", "# local rules\n", 0o440)
	assertContains(t, fix.audit(t, "--quick").stdout, "\n  ok         sensitive-files: ")

	tree.file("/etc/sudoers.d/admins", "%admins ALL=(ALL) ALL\n", 0o644)
	tree.chmod("/etc/sudoers.d", 0o775)
	assertContains(t, fix.audit(t, "--quick").stdout, "\n  attention  sensitive-files: 2 files\n"+
		"               /etc/sudoers.d/admins: mode 0644: others can read\n"+
		"               /etc/sudoers.d: mode 0775: its group can write\n")
}

// A user runs glus audit, who cannot list /etc/sudoers.d or /var/spool/cron/crontabs: sensitive-files told "ok".
func TestSensitiveFilesAreUnknownWithADirectoryThatCannotBeRead(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/etc/sudoers.d/extra", "", 0o666)
	closedDirectory(t, tree.dir, "etc/sudoers.d")

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(
		t,
		got.stdout,
		"\n  unknown    sensitive-files: 11 files of the accounts, logins and root's programs "+
			"have their owners and modes, but 1 path could not be read; run it as root\n",
	)
}

// A user runs glus audit, who cannot read /etc/shadow: login-shells told "ok" of a system account whose password it
// could not read.
func TestLoginShellsAreUnknownWithoutShadow(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file(
		passwdFile,
		strings.Replace(auditPasswd, "/var/lib/svc:/sbin/nologin", "/var/lib/svc:/bin/bash", 1),
		0o644,
	)

	err := os.Remove(filepath.Join(tree.dir, shadowFile))
	if err != nil {
		t.Fatal(err)
	}

	got := fix.audit(t, "--quick")
	assertContains(
		t,
		got.stdout,
		"\n  unknown    login-shells: every login shell is a program of /etc/shells, but the "+
			"passwords of the system accounts that log in could not be read; run it as root\n",
	)
}

// Only root reads shadow, which tells that nothing logs in as a system account without its home: homes told a user that
// the account needed attention.
func TestAMissingHomeOfAServiceIsUnknownWithoutShadow(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file(passwdFile,
		strings.Replace(auditPasswd, "/var/lib/svc:/sbin/nologin", "/var/lib/gone:/bin/bash", 1), 0o644)

	got := fix.audit(t, "--quick")
	assertContains(t, got.stdout, "\n  ok         homes: ")

	err := os.Remove(filepath.Join(tree.dir, shadowFile))
	if err != nil {
		t.Fatal(err)
	}

	got = fix.audit(t, "--quick")
	assertContains(t, got.stdout, "\n  unknown    homes: every account that logs in has its home, and no one else can "+
		"write any home, but the passwords of the system accounts without a home could not be read; run it as root\n")
}

// The home of an account lies below a directory that only its owner enters, or on a server that is gone: homes told
// that it does not exist.
func TestAHomeThatCannotBeReadIsNoMissingHome(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file(passwdFile, strings.Replace(auditPasswd, "/home/alice", "/srv/closed/alice", 1), 0o644)
	tree.mkdir("/srv/closed/alice", 0o700)
	closedDirectory(t, tree.dir, "srv/closed")

	got := fix.audit(t, "--quick")
	assertLacks(t, got.stdout, "does not exist")
	assertContains(t, got.stdout, "\n  unknown    homes: every account that logs in has its home, and no one else can "+
		"write any home, but 1 home could not be read; run it as root\n")
}

// The home of the account of an acct-user package lies below a directory that cannot be entered: packaged-accounts
// told that it does not exist, and to install the package again.
func TestAPackagedHomeThatCannotBeReadIsNoMissingHome(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	closedDirectory(t, tree.dir, "var/lib")

	got := fix.audit(t, "--quick")
	assertLacks(t, got.stdout, "does not exist")
	assertContains(
		t,
		got.stdout,
		"\n  unknown    packaged-accounts: 2 account packages applied as installed, but 1 home "+
			"could not be read; run it as root\n",
	)
}

func TestUnreadableSSHKeyMarksSSHFilesUnknown(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	vdbtest.Dir(t, tree.dir, "/home/alice/.ssh")
	vdbtest.Link(t, tree.dir, "/home/alice/.ssh/id_rsa", "/home/alice/.ssh/id_rsa")

	got := fix.audit(t, "--quick")
	if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "  unknown    ssh-files:") {
		t.Fatalf("audit with unreadable ssh key = %d\n%s", got.status, got.stdout)
	}
}

func TestDescribeProcessMarksUnreadableExeUnknown(t *testing.T) {
	t.Parallel()

	fix, _ := auditFixture(t, "")

	aud, problem := newAudit(nil, io.Discard, fix.sys)
	if problem != "" || aud == nil {
		t.Fatal(problem)
	}

	procDir := filepath.Join(fix.dir, "proc", "42")

	err := os.MkdirAll(procDir, 0o750)
	if err != nil {
		t.Fatal(err)
	}

	got := aud.describeProcess(t.Context(), procDir, "42", nil)
	if !got.unknown {
		t.Fatalf("describeProcess with unreadable exe = %+v; want unknown=true", got)
	}
}

func TestAuditBaseLayoutAllowsOverflowOwnerInUserNamespace(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/proc/self/uid_map", "         0     100000      65536\n", 0o644)
	tree.mkdir("/sys", 0o555)
	tree.own("proc", 65534, 65534)
	tree.own("sys", 65534, 65534)

	got := fix.audit(t, "--quick")
	if !strings.Contains(got.stdout, "\n  ok         base-layout:") {
		t.Fatalf("userns /proc and /sys flagged:\n%s", got.stdout)
	}

	// Without user namespace mapping, overflow owner on /proc is still flagged.
	tree.file("/proc/self/uid_map", "         0          0 4294967295\n", 0o644)

	got = fix.audit(t, "--quick")
	if !strings.Contains(got.stdout, "\n  attention  base-layout:") {
		t.Fatalf("non-userns /proc owned by overflow UID not flagged:\n%s", got.stdout)
	}
}

func TestAuditUnreadableBaseDirAndGshadowReportUnknown(t *testing.T) {
	t.Parallel()

	t.Run("unreadable base dir link target", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")
		vdbtest.Link(t, tree.dir, "/lib", "/lib")

		got := fix.audit(t, "--quick")
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    base-layout:") {
			t.Fatalf("unreadable base dir = %d\n%s", got.status, got.stdout)
		}
	})

	t.Run("unreadable gshadow", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")

		err := os.Remove(filepath.Join(tree.dir, gshadowFile))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.dir, gshadowFile, gshadowFile)

		got := fix.audit(t, "--quick")
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    shadow:") {
			t.Fatalf("unreadable gshadow = %d\n%s", got.status, got.stdout)
		}
	})
}

func TestAuditUnreadableShellsAndAcctEnvReportUnknown(t *testing.T) {
	t.Parallel()

	t.Run("unreadable /etc/shells", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")

		err := os.Remove(filepath.Join(tree.dir, "etc", "shells"))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.dir, "/etc/shells", "/etc/shells")

		got := fix.audit(t, "--quick")
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    login-shells:") {
			t.Fatalf("unreadable /etc/shells = %d\n%s", got.status, got.stdout)
		}
	})

	t.Run("unreadable shell target", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")

		err := os.Remove(filepath.Join(tree.dir, "bin", "bash"))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.dir, "/bin/bash", "/bin/bash")

		got := fix.audit(t, "--quick")
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    login-shells:") {
			t.Fatalf("unreadable shell target = %d\n%s", got.status, got.stdout)
		}
	})

	t.Run("unreadable acct environment", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")
		envFile := "/var/db/pkg/acct-user/svc-0/environment.bz2"

		err := os.Remove(filepath.Join(tree.dir, envFile))
		if err != nil {
			t.Fatal(err)
		}

		vdbtest.Link(t, tree.dir, envFile, envFile)

		got := fix.audit(t, "--quick")
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    packaged-accounts:") {
			t.Fatalf("unreadable acct env = %d\n%s", got.status, got.stdout)
		}
	})
}

func TestAuditMissingAccountsAndUnreadableMountinfoReportUnknown(t *testing.T) {
	t.Parallel()

	t.Run("unreadable accounts marks group and crontab checks unknown", func(t *testing.T) {
		t.Parallel()

		fix, tree := auditFixture(t, "")
		tree.mkdir("/var/log", 0o775)
		tree.own("log", 0, 104)
		tree.mkdir("/var/spool/cron/crontabs", 0o700)
		tree.file("/var/spool/cron/crontabs/alice", "# job\n", 0o600)
		tree.own("alice", 1000, 1000)

		err := os.Remove(filepath.Join(tree.dir, passwdFile))
		if err != nil {
			t.Fatal(err)
		}

		got := fix.audit(t, "--quick")
		if !strings.Contains(got.stdout, "\n  unknown    base-layout:") ||
			!strings.Contains(got.stdout, "\n  unknown    sensitive-files:") {
			t.Fatalf("missing passwd should make base-layout and sensitive-files unknown:\n%s", got.stdout)
		}
	})

	t.Run("unreadable mountinfo marks walk checks unknown", func(t *testing.T) {
		t.Parallel()

		fix, _ := auditFixture(t, "")

		err := os.Remove(fix.sys.mountInfo)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}

		err = os.Symlink(fix.sys.mountInfo, fix.sys.mountInfo)
		if err != nil {
			t.Fatal(err)
		}

		got := fix.audit(t)
		if got.status != cli.ExitIncomplete || !strings.Contains(got.stdout, "\n  unknown    unowned-files:") {
			t.Fatalf("unreadable mountinfo = %d\n%s", got.status, got.stdout)
		}
	})
}
