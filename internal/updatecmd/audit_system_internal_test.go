package updatecmd

import (
	"encoding/binary"
	"io/fs"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const socketHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout " +
	"inode\n"

// capability is the security.capability attribute of the second revision for the capabilities of low, the first 32,
// and high, the next ones, permitted, and all effective when effective is set.
func capability(low, high uint32, effective bool) []byte {
	value := make([]byte, capRevision2Size)

	magic := uint32(capRevision2)
	if effective {
		magic |= capEffective
	}

	binary.LittleEndian.PutUint32(value, magic)
	binary.LittleEndian.PutUint32(value[4:], low)
	binary.LittleEndian.PutUint32(value[12:], high)

	return value
}

// socketLine is a line of /proc/net/tcp for the socket inode at address, in the state st.
func socketLine(address, state, inode string) string {
	return "   0: " + address + " 00000000:0000 " + state + " 00000000:00000000 00:00000000 00000000     0        0 " +
		inode + " 1 0000000000000000 100 0 0 10 0\n"
}

// process makes the process pid, named comm, that runs program with root as its root directory and holds the
// sockets of inodes.
func (tree *auditTree) process(pid, comm, program, root string, inodes ...string) {
	tree.t.Helper()

	dir := "/proc/" + pid
	tree.file(filepath.Join(dir, "comm"), comm+"\n", 0o644)
	tree.mkdir(filepath.Join(dir, "fd"), 0o755)
	tree.link(filepath.Join(dir, "exe"), program)
	tree.link(filepath.Join(dir, "root"), root)

	for index, inode := range inodes {
		tree.link(filepath.Join(dir, "fd", string(rune('3'+index))), "socket:["+inode+"]")
	}
}

// Below 0, the kernel refuses the routing headers of IPv6 that it refuses with 0, and one more.
func TestAuditTakesTheStricterSourceRouteOfIPv6(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/proc/sys/net/ipv6/conf/all/accept_source_route", "-1\n", 0o644)
	assertContains(t, fix.audit(t, "--quick").stdout, "\n  ok         sysctl: ")

	tree.file("/proc/sys/net/ipv6/conf/all/accept_source_route", "1\n", 0o644)
	assertContains(t, fix.audit(t, "--quick").stdout, "net.ipv6.conf.all.accept_source_route = 1, 0 or less wanted\n")
}

func TestAuditTellsTheKernelTheSocketsAndTheCapabilities(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")

	// The kernel hides its addresses but not its log, and lets setuid programs dump core.
	tree.file("/proc/sys/kernel/kptr_restrict", "1\n", 0o644)
	tree.file("/proc/sys/kernel/dmesg_restrict", "0\n", 0o644)
	tree.file("/proc/sys/fs/suid_dumpable", "1\n", 0o644)
	tree.file("/proc/sys/fs/protected_symlinks", "1\n", 0o644)

	// sshd of its package waits on 22, twice, a program of no package on 127.0.0.1:8080, a container on [::]:8080
	// and the kernel on UDP 53; a connected socket does not wait.
	tree.file("/proc/net/tcp", socketHeader+socketLine("00000000:0016", tcpListen, "1001")+
		socketLine("00000000:0016", tcpListen, "1006")+
		socketLine("0100007F:1F90", tcpListen, "1002")+socketLine("0100007F:0050", "01", "1003"), 0o644)
	tree.file("/proc/net/tcp6", socketHeader+socketLine("00000000000000000000000000000000:1F90", tcpListen, "1004"),
		0o644)
	tree.file("/proc/net/udp6", socketHeader+socketLine("00000000000000000000000001000000:0035", udpUnconnected,
		"0"), 0o644)
	vdbtest.Install(t, tree.dir, "net-misc/openssh-10.0", "0", "dir /usr/sbin", "obj /usr/sbin/sshd 0 1")
	tree.process("100", "sshd", "/usr/sbin/sshd", tree.dir, "1001", "1006")
	tree.process("101", "sshd", "/usr/sbin/sshd (deleted)", tree.dir, "1001", "1006")
	tree.process("200", "listener", "/opt/rogue/listener", tree.dir, "1002", "1003")
	tree.mkdir("/var/lib/container", 0o755)
	tree.process("300", "app", "/usr/bin/app", filepath.Join(tree.dir, "var", "lib", "container"), "1004")

	// su has capabilities as well, which its package gives; a tool of no package has its own.
	tree.mkdir("/usr/local/bin", 0o755)
	tree.file("/usr/local/bin/tool", "tool", 0o755)
	tree.file("/usr/local/bin/script", "#!/bin/sh\n", 0o644)

	fix.sys.capability = func(path string) ([]byte, error) {
		switch strings.TrimPrefix(path, tree.dir) {
		case "/usr/bin/su":
			return capability(1<<7, 0, true), nil
		case "/usr/local/bin/tool", "/usr/local/bin/script":
			return capability(1<<12|1<<13, 0, false), nil
		default:
			return nil, nil
		}
	}

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		"\n  attention  sysctl: 2 kernel settings to harden; set them in /etc/sysctl.d, "+
			"and run sysctl --system\n               kernel.dmesg_restrict = 0, 1 wanted\n"+
			"               fs.suid_dumpable = 1, 0 or 2 wanted\n",
		"\n  attention  listening: 5 sockets wait; 1 held by a program that no package installed; find what started "+
			"them\n               tcp 127.0.0.1:8080: listener: /opt/rogue/listener, of no package\n"+
			"               tcp 0.0.0.0:22: sshd: /usr/sbin/sshd of net-misc/openssh-10.0; sshd: /usr/sbin/sshd, "+
			"replaced since it started (2 sockets)\n"+
			"               tcp [::]:8080: app: /usr/bin/app in a container\n"+
			"               udp [::1]:53: the kernel\n",
		"\n  attention  capabilities: 1 file; reinstall the package of a changed file; setcap -r a file that nothing "+
			"needs\n               /usr/local/bin/tool: cap_net_admin,cap_net_raw=p, which no package installed\n")

	// No process that /proc lists holds the socket on 127.0.0.1:8080, as when it hides those of others.
	tree.file("/proc/net/tcp", socketHeader+socketLine("00000000:0016", tcpListen, "1001")+
		socketLine("0100007F:1F90", tcpListen, "1005"), 0o644)

	got = fix.audit(t)
	assertContains(t, got.stdout,
		"\n  unknown    listening: 4 sockets wait; 1 has no process that could be read; run it as root\n",
		"\n               tcp 127.0.0.1:8080: no process found\n")
}

// A program that deleted its own file, or that never had one, is not one that an update replaced.
func TestAuditTellsTheDeletedProgramsOfNoPackage(t *testing.T) {
	t.Parallel()

	fix, tree := auditFixture(t, "")
	tree.file("/proc/net/tcp", socketHeader+socketLine("00000000:1F90", tcpListen, "1001")+
		socketLine("00000000:1F91", tcpListen, "1002"), 0o644)
	tree.process("100", "update", "/tmp/.x/update (deleted)", tree.dir, "1001")
	tree.process("200", "memory", "/memfd:x (deleted)", tree.dir, "1002")

	got := fix.audit(t, "--quick")
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"\n  attention  listening: 2 sockets wait; 2 held by a program that no package installed",
		"\n               tcp 0.0.0.0:8080: update: /tmp/.x/update, of no package and deleted since it started\n",
		"\n               tcp 0.0.0.0:8081: memory: /memfd:x, of no package and deleted since it started\n",
	)
}

// A file that goes away while the walk reads it is no path that could not be read.
func TestAuditForgetsTheProgramsThatGoAway(t *testing.T) {
	t.Parallel()

	fix, _ := auditFixture(t, "")
	fix.sys.capability = func(path string) ([]byte, error) {
		return nil, &fs.PathError{Op: "getxattr", Path: path, Err: fs.ErrNotExist}
	}

	got := fix.audit(t)
	assertStatus(t, got, cli.ExitOK)
	assertLacks(t, got.stdout, "could not be read")
}

func TestCapabilityWordsReadsEveryRevision(t *testing.T) {
	t.Parallel()

	revision3 := append(capability(1<<10, 0, true), 0xe8, 0x03, 0, 0)
	binary.LittleEndian.PutUint32(revision3, capRevision3|capEffective)

	mixed := capability(1<<13, 1<<(38-32), true)
	binary.LittleEndian.PutUint32(mixed[8:], 1<<13)

	for want, value := range map[string][]byte{
		"cap_sys_ptrace=ep":                     capability(1<<19, 0, true),
		"cap_net_raw=eip cap_perfmon=ep":        mixed,
		"cap_net_bind_service=ep [rootid=1000]": revision3,
		"cap_chown=p":                           {0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0},
		"cap_63=p":                              capability(0, 1<<31, false),
		"malformed capabilities":                {0, 0, 0, 2, 1},
		"no capabilities":                       capability(0, 0, true),
	} {
		if got := capabilityWords(value); got != want {
			t.Errorf("capabilityWords(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestSocketAddressReadsTheTablesOfTheKernel(t *testing.T) {
	t.Parallel()

	for field, want := range map[string]string{
		"0100007F:0035":                         "127.0.0.1:53",
		"00000000000000000000000001000000:01BB": "[::1]:443",
		"0000000000000000FFFF00000100007F:0050": "127.0.0.1:80",
	} {
		got, ok := socketAddress(field)
		if !ok || got != netip.MustParseAddrPort(want) {
			t.Errorf("socketAddress(%q) = %v, %t; want %s", field, got, ok, want)
		}
	}

	for _, field := range []string{"0100007F", "zz00007F:0035", "0100007F:zz", "01007F:0035"} {
		if _, ok := socketAddress(field); ok {
			t.Errorf("socketAddress(%q) read an address", field)
		}
	}
}
