package updatecmd

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// staleFixture is a system whose nginx and the shell of an sshd session run replaced files, with 12 more
// processes outside the services, and whose kernel was replaced by a newer one and its modules removed.
func staleFixture(t *testing.T, command string) *fixture {
	t.Helper()

	fix := commandFixture(t, command, "")
	fix.sys.root = filepath.Join(fix.dir, "root")

	process := func(pid int, name, cgroup string) {
		dir := filepath.Join("root", "proc", strconv.Itoa(pid))
		fix.write(t, filepath.Join(dir, "stat"), strconv.Itoa(pid)+" ("+name+") S 1 "+strconv.Itoa(pid)+" "+
			strconv.Itoa(pid)+" 0\n")
		fix.write(t, filepath.Join(dir, "cgroup"), cgroup)
		fix.write(t, filepath.Join(dir, "maps"), "7f2a1c000000-7f2a1c021000 r-xp 00000000 08:01 1234   "+
			"/usr/lib64/libssl.so.3 (deleted)\n")
	}

	process(120, "nginx", "0::/openrc.nginx\n")
	process(121, "nginx", "0::/openrc.nginx\n")
	process(130, "bash", "0::/openrc.sshd\n")

	for pid := 300; pid < 312; pid++ {
		process(pid, "p"+strconv.Itoa(pid), "0::/user.slice/user-1000.slice/session-1.scope\n")
	}

	fix.write(t, "root/proc/sys/kernel/osrelease", "6.12.9-gentoo\n")
	fix.write(t, "root/proc/modules", "ext4 1 0 - Live\n")
	fix.write(t, "root/boot/vmlinuz-6.12.9-gentoo", "")
	fix.write(t, "root/boot/vmlinuz-6.12.10-gentoo", "")

	err := os.MkdirAll(filepath.Join(fix.sys.root, "lib", "modules", "6.12.10-gentoo"), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	return fix
}

func TestTheSummaryTellsWhatRunsTheOldCode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		command string
		args    []string
	}{
		{command: updateCommand, args: []string{noSync, noSec}},
		{command: maintainCommand, args: nil},
	} {
		fix := staleFixture(t, test.command)

		got := fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...)
		assertStatus(t, got, 0)

		others := make([]string, 0, staleProcesses)
		for pid := 300; pid < 300+staleProcesses; pid++ {
			others = append(others, strconv.Itoa(pid)+" (p"+strconv.Itoa(pid)+")")
		}

		assertContains(t, got.stdout, "\nServices that run replaced files, to restart: nginx, sshd (bash)\n"+
			"Other processes that run replaced files: "+strings.Join(others, ", ")+" … 2 more\n"+
			"Reboot pending: the kernel 6.12.9-gentoo runs, and 6.12.10-gentoo is installed\n"+
			"The modules of the running kernel 6.12.9-gentoo are gone: it cannot load one that it did not load yet\n")
	}
}

func TestTheSummaryQuotesTheNamesOfTheProcesses(t *testing.T) {
	t.Parallel()

	// A process chooses its name: this one would write a line of the summary and clear the screen.
	fix := newFixture(t, "")
	fix.write(t, "root/proc/300/stat", "300 (a\nExit 0\x1b[2J) S 1 300 300 0\n")
	fix.write(t, "root/proc/300/maps", "7f2a1c000000-7f2a1c021000 r-xp 00000000 08:01 1234   "+
		"/usr/lib64/libssl.so.3 (deleted)\n")

	_, others, _ := staleWords(filepath.Join(fix.dir, "root"))
	if want := `300 ($'a\x0aExit 0\x1b[2J')`; !slices.Equal(others, []string{want}) {
		t.Errorf("others = %q; want %q", others, want)
	}
}

// The six agetty of a host took six of the ten processes that the summary names, and hid others.
func TestTheProcessesOfACommandAreToldTogether(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")

	for name, pids := range map[string][]string{"init": {"1"}, "agetty": {"700", "701", "710"}, "mc": {"705"}} {
		for _, pid := range pids {
			fix.write(t, "root/proc/"+pid+"/stat", pid+" ("+name+") S 0 "+pid+" "+pid+" 0\n")
			fix.write(t, "root/proc/"+pid+"/maps", "7f2a1c000000-7f2a1c021000 r-xp 00000000 08:01 1234   "+
				"/usr/lib64/libc.so.6 (deleted)\n")
		}
	}

	_, others, count := staleWords(filepath.Join(fix.dir, "root"))
	if want := []string{"1 (init)", "700 701 710 (agetty)", "705 (mc)"}; !slices.Equal(others, want) || count != 5 {
		t.Errorf("others = %q, of %d processes; want %q, of 5", others, count, want)
	}
}

func TestOnlyTheRunsThatMergeTellWhatRunsTheOldCode(t *testing.T) {
	t.Parallel()

	fix := staleFixture(t, syncCommand)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertLacks(t, got.stdout, "replaced files", "Reboot pending", "modules")
}
