package updatecmd

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
)

// sysctlRule is a setting of the kernel, by its name for sysctl, and the values that keep the system hardened.
type sysctlRule struct {
	keep func(value int) bool
	key  string
	// want words the values that keep(value) accepts.
	want string
}

const (
	// oneOrTwo are the values of a setting whose 1 and 2 both harden the kernel.
	oneOrTwo = "1 or 2"
	// noUserProfiling keeps the users from profiling the kernel, and fullRandomization lays out the heap at random
	// too.
	noUserProfiling   = 2
	fullRandomization = 2
	// settingLimit bounds what is read of a setting of the kernel.
	settingLimit = 4096
)

func atLeast(least int) func(int) bool {
	return func(value int) bool { return value >= least }
}

func atMost(most int) func(int) bool {
	return func(value int) bool { return value <= most }
}

func exactly(wanted int) func(int) bool {
	return func(value int) bool { return value == wanted }
}

// sysctlRules are the settings of the kernel that keep a server hardened, as the guides of the Kernel Self
// Protection Project and of CIS ask: they hide the addresses and the log of the kernel from users, keep users from
// tracing, profiling or loading BPF and line disciplines into the kernel, lay out the memory at random, guard links,
// FIFOs and files of shared directories, keep setuid programs from dumping core, and refuse the redirects and source
// routes of the network.
func sysctlRules() []sysctlRule {
	notOne := func(value int) bool { return value != 1 }

	return []sysctlRule{
		{key: "kernel.kptr_restrict", want: oneOrTwo, keep: atLeast(1)},
		{key: "kernel.dmesg_restrict", want: "1", keep: exactly(1)},
		{key: "kernel.yama.ptrace_scope", want: "1 or more", keep: atLeast(1)},
		{key: "kernel.perf_event_paranoid", want: "2 or more", keep: atLeast(noUserProfiling)},
		{key: "kernel.unprivileged_bpf_disabled", want: oneOrTwo, keep: atLeast(1)},
		{key: "kernel.randomize_va_space", want: "2", keep: exactly(fullRandomization)},
		{key: "dev.tty.ldisc_autoload", want: "0", keep: exactly(0)},
		{key: "fs.protected_hardlinks", want: "1", keep: exactly(1)},
		{key: "fs.protected_symlinks", want: "1", keep: exactly(1)},
		{key: "fs.protected_fifos", want: oneOrTwo, keep: atLeast(1)},
		{key: "fs.protected_regular", want: oneOrTwo, keep: atLeast(1)},
		{key: "fs.suid_dumpable", want: "0 or 2", keep: notOne},
		{key: "net.ipv4.tcp_syncookies", want: "1", keep: exactly(1)},
		{key: "net.ipv4.icmp_echo_ignore_broadcasts", want: "1", keep: exactly(1)},
		{key: "net.ipv4.conf.all.accept_redirects", want: "0", keep: exactly(0)},
		{key: "net.ipv4.conf.default.accept_redirects", want: "0", keep: exactly(0)},
		{key: "net.ipv6.conf.all.accept_redirects", want: "0", keep: exactly(0)},
		{key: "net.ipv6.conf.default.accept_redirects", want: "0", keep: exactly(0)},
		{key: "net.ipv4.conf.all.accept_source_route", want: "0", keep: exactly(0)},
		// Below 0, the kernel refuses as well the routing header of mobile IPv6, the only one that 0 accepts.
		{key: "net.ipv6.conf.all.accept_source_route", want: "0 or less", keep: atMost(0)},
	}
}

// sysctl tells the settings of the running kernel that leave it less hardened than sysctlRules asks, as
// /proc/sys tells them. A setting that the kernel lacks, as without Yama or IPv6, does not count.
func (a *audit) sysctl() finding {
	const name = "sysctl"

	var problems, unread []string

	checked := 0

	for _, rule := range sysctlRules() {
		content, err := a.root.ReadFileLimit("/proc/sys/"+strings.ReplaceAll(rule.key, ".", "/"), settingLimit)

		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			unread = append(unread, rule.key)

			continue
		}

		checked++

		value, err := strconv.Atoi(strings.TrimSpace(string(content)))
		if err != nil || !rule.keep(value) {
			problems = append(problems, rule.key+" = "+strings.TrimSpace(string(content))+", "+rule.want+" wanted")
		}
	}

	if checked == 0 && len(unread) == 0 {
		return found(name, stateSkipped, "no /proc/sys", "", nil)
	}

	result := tally(name, "the "+strconv.Itoa(checked)+" settings of the kernel that harden it have their values",
		"kernel setting to harden", "kernel settings to harden",
		"set them in /etc/sysctl.d, and run sysctl --system", problems)

	if len(unread) > 0 {
		return incomplete(result, strings.Join(unread, ", ")+" could not be read")
	}

	return result
}
