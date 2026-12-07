// Package lostfilestest builds a small Gentoo tree for tests of code that scans one.
package lostfilestest

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// Rules are rule files for the tree: what each one covers is listed in Lost.
const Rules = `/etc/passwd
/etc/group
/var/db/
dir /var/cache
[app-misc/absent]
/usr/bin/stray
`

// Lost is what a default scan of the tree reports, as "type path [hints]" lines in path order.
var Lost = []string{ //nolint:gochecknoglobals // A fixed expectation shared by the tests of several packages.
	"special /etc/fifo",
	"broken /usr/bin/dangling",
	"file /usr/bin/stray",
	"file /usr/bin/\xffname",
	"dir /usr/lib/modules/5.0.0-old",
	"file /usr/share/foo/._cfg0000_a b.txt [config_protect_pending]",
	"dir /usr/share/foo/leftover",
	"dir /usr/src/linux-6.6.2-gentoo [kernel_build_outputs]",
	"dir /var/cache/old",
}

// Tree builds the tree and a mount table that mounts NFS on /usr/portage and autofs on /var/auto within it. It
// returns the directory of the tree and the path of the mount table.
func Tree(tb testing.TB) (string, string) {
	tb.Helper()

	dir := tb.TempDir()

	for _, sub := range []string{"/usr/bin", "/usr/lib64", "/usr/lib/modules", "/etc", "/boot"} {
		vdbtest.Dir(tb, dir, sub)
	}

	vdbtest.Link(tb, dir, "/bin", "usr/bin")
	vdbtest.Link(tb, dir, "/lib", "usr/lib")
	vdbtest.Link(tb, dir, "/lib64", "/usr/lib64")

	install(tb, dir)
	populate(tb, dir)

	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + dir + " rw - ext4 /dev/sdc1 rw\n" +
		"30 22 0:40 / " + dir + "/usr/portage rw shared:1 - nfs4 server:/portage rw\n" +
		"31 22 0:41 / " + dir + "/var/auto rw - autofs systemd-1 rw\n" +
		"32 22 0:42 / /elsewhere rw - ext4 /dev/sdb1 rw\n"

	return dir, MountInfo(tb, table)
}

// MountInfo writes table, lines as /proc/self/mountinfo has them, to a file of its own, and returns its path.
func MountInfo(tb testing.TB, table string) string {
	tb.Helper()

	name := filepath.Join(tb.TempDir(), "mountinfo")

	err := os.WriteFile(name, []byte(table), 0o600)
	if err != nil {
		tb.Fatal(err)
	}

	return name
}

func install(tb testing.TB, dir string) {
	tb.Helper()

	vdbtest.Install(tb, dir, "sys-apps/baselayout-2.18", "0", "sym /bin -> usr/bin 1", "sym /lib -> usr/lib 1",
		"sym /lib64 -> /usr/lib64 1", "dir /var", "dir /etc", "dir /boot")
	vdbtest.Install(tb, dir, "app-shells/bash-5.2_p37", "0", "dir /bin", "obj /bin/bash 0 1",
		"sym /bin/sh -> bash 1")
	vdbtest.Install(tb, dir, "app-misc/foo-1", "0", "dir /usr/share/foo", "obj /usr/share/foo/a b.txt 0 1",
		"dir /var/lib/foo", "dir /var/spool/foo", "obj /var/spool/foo/.keep_app-misc_foo-0 0 1")
	vdbtest.Install(tb, dir, "sys-kernel/gentoo-sources-6.6.1", "6.6.1",
		"dir /usr/src/linux-6.6.1-gentoo", "obj /usr/src/linux-6.6.1-gentoo/Makefile 0 1")
	vdbtest.Install(tb, dir, "sys-kernel/gentoo-sources-6.6.2", "6.6.2",
		"dir /usr/src/linux-6.6.2-gentoo", "obj /usr/src/linux-6.6.2-gentoo/Makefile 0 1")
}

func populate(tb testing.TB, dir string) {
	tb.Helper()

	files := map[string]string{
		"/usr/bin/bash":                          "",
		"/usr/bin/stray":                         "x",
		"/usr/bin/\xffname":                      "xy",
		"/usr/share/foo/a b.txt":                 "",
		"/usr/share/foo/._cfg0000_a b.txt":       "",
		"/usr/share/foo/leftover/one":            "123",
		"/usr/share/foo/leftover/sub/two":        "4567",
		"/var/lib/foo/state.db":                  "",
		"/var/spool/foo/.keep_app-misc_foo-0":    "",
		"/var/spool/foo/queued":                  "",
		"/var/cache/old/data":                    "",
		"/etc/passwd":                            "root:x:0:0::/root:/bin/bash\n" + account(os.Getuid()),
		"/etc/group":                             "root:x:0:\n" + account(os.Getgid()),
		"/boot/kernel-6.6.1-gentoo":              "",
		"/usr/lib/modules/6.6.1-gentoo/x.ko":     "",
		"/usr/lib/modules/5.0.0-old/y.ko":        "",
		"/usr/src/linux-6.6.1-gentoo/Makefile":   "",
		"/usr/src/linux-6.6.1-gentoo/vmlinux":    "",
		"/usr/src/linux-6.6.2-gentoo/Makefile":   "",
		"/usr/src/linux-6.6.2-gentoo/kernel/a.o": "12345",
		"/usr/portage/profiles/repo_name":        "",
	}
	for name, content := range files {
		vdbtest.File(tb, dir, name, content)
	}

	vdbtest.Dir(tb, dir, "/var/auto")
	vdbtest.Link(tb, dir, "/usr/bin/sh", "bash")
	vdbtest.Link(tb, dir, "/usr/bin/eselected", "/bin/bash")
	vdbtest.Link(tb, dir, "/usr/bin/dangling", "missing")
	vdbtest.Link(tb, dir, "/usr/lib/modules/6.6.1-gentoo/build", "/usr/src/linux-6.6.1-gentoo")

	err := syscall.Mkfifo(filepath.Join(dir, "etc", "fifo"), 0o600)
	if err != nil {
		tb.Fatal(err)
	}
}

// account defines id, so the files a test creates have a known owner.
func account(id int) string {
	return "tester:x:" + strconv.Itoa(id) + ":" + strconv.Itoa(id) + "::/:/bin/sh\n"
}
