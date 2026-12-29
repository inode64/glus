package stale_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/stale"
)

// process is a process of a fake /proc.
type process struct {
	exe, cgroup string
	maps        []string
	pid         int
	session     int
}

func write(t *testing.T, name, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(name), 0o750)
	if err == nil {
		err = os.WriteFile(name, []byte(content), 0o600)
	}

	if err != nil {
		t.Fatal(err)
	}
}

// fakeProc writes the processes at root/proc, its PID as its command but for the first, which has a command
// with spaces and parentheses, and self, the process of the caller.
func fakeProc(t *testing.T, root string, self int, processes []process) {
	t.Helper()

	for index, item := range processes {
		dir := filepath.Join(root, "proc", strconv.Itoa(item.pid))
		name := "cmd" + strconv.Itoa(item.pid)

		if index == 0 {
			name = "tmux: server (1)"
		}

		write(t, filepath.Join(dir, "stat"), strconv.Itoa(item.pid)+" ("+name+") S 1 "+strconv.Itoa(item.pid)+" "+
			strconv.Itoa(item.session)+" 0 -1 4194560 100 0 0 0\n")
		write(t, filepath.Join(dir, "cgroup"), item.cgroup)

		lines := make([]string, 0, len(item.maps))
		for _, file := range item.maps {
			lines = append(lines, "7f2a1c000000-7f2a1c021000 r-xp 00000000 08:01 1234                       "+file)
		}

		write(t, filepath.Join(dir, "maps"), strings.Join(lines, "\n")+"\n")

		if item.exe != "" {
			err := os.Symlink(item.exe, filepath.Join(dir, "exe"))
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	err := os.Symlink(strconv.Itoa(self), filepath.Join(root, "proc", "self"))
	if err != nil {
		t.Fatal(err)
	}
}

// noService is the control group of a process outside the services.
const noService = "0::/\n"

func TestProcessesThatRunReplacedFilesAreFound(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	fakeProc(t, root, 900, []process{
		{
			pid: 300, session: 300, exe: "/usr/bin/tmux", cgroup: "0::/user.slice/user-1000.slice/session-1.scope\n",
			maps: []string{"/usr/lib64/libevent-2.1.so.7 (deleted)", "/usr/lib64/libc.so.6"},
		},
		{
			pid: 120, session: 120, exe: "/usr/sbin/nginx (deleted)", cgroup: "0::/openrc.nginx\n",
			maps: nil,
		},
		// cgroup v1, with OpenRC's hierarchy, and a path with spaces.
		{
			pid: 130, session: 130, exe: "/usr/sbin/sshd", cgroup: "12:name=openrc:/sshd\n1:cpu:/\n0::/\n",
			maps: []string{"/usr/lib64/libc.so.6", "/opt/my app/libx.so.1 (deleted)"},
		},
		{
			pid: 140, session: 140, exe: "/usr/lib/systemd/systemd-logind",
			cgroup: "0::/system.slice/system-getty.slice/getty@tty1.service\n",
			maps:   []string{"/usr/lib64/libsystemd.so.0 (deleted)"},
		},
		// Only data was replaced.
		{
			pid: 150, session: 150, exe: "/usr/bin/gedit", cgroup: noService,
			maps: []string{
				"/tmp/x.so (deleted)",
				"/usr/share/icons/hicolor/icon-theme.cache (deleted)",
				"/memfd:pulseaudio (deleted)",
				"/var/lib/app/data.so (deleted)",
				"/usr/lib/locale/locale-archive (deleted)",
			},
		},
		// A program that ran from memory, as a restart would run it again.
		{pid: 160, session: 160, exe: "/memfd:runc (deleted)", cgroup: noService, maps: nil},
		// A kernel thread.
		{pid: 2, session: 0, exe: "", cgroup: noService, maps: nil},
		// The run and the shell of its cron job.
		{pid: 900, session: 899, exe: "/usr/bin/glus (deleted)", cgroup: "0::/openrc.cronie\n", maps: nil},
		{
			pid: 899, session: 899, exe: "/bin/bash", cgroup: "0::/openrc.cronie\n",
			maps: []string{"/usr/lib64/libreadline.so.8 (deleted)"},
		},
	})

	want := []stale.Process{
		{PID: 120, Name: "cmd120", Service: "nginx"},
		{PID: 130, Name: "cmd130", Service: "sshd"},
		{PID: 140, Name: "cmd140", Service: "getty@tty1.service"},
		{PID: 300, Name: "tmux: server (1)", Service: ""},
	}

	if got := stale.Processes(root); !slices.Equal(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}

	if got := stale.Processes(filepath.Join(root, "missing")); got != nil {
		t.Errorf("without /proc: %+v", got)
	}
}

// bpfilter_umh, a helper that the kernel starts, maps the libc that an update replaced: glus told to restart it, which
// nothing does. In a container, the process 2 is any other, and its children count.
func TestAHelperOfTheKernelIsNotToRestart(t *testing.T) {
	t.Parallel()

	for parent, want := range map[string][]stale.Process{
		"kthreadd": nil,
		"runner":   {{PID: 468, Name: "bpfilter_umh", Service: ""}},
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, "proc", "2", "stat"), "2 ("+parent+") S 0 0 0 0\n")
		write(t, filepath.Join(root, "proc", "468", "stat"), "468 (bpfilter_umh) S 2 0 0 0\n")
		write(t, filepath.Join(root, "proc", "468", "maps"),
			"7f8a5778f000-7f8a577b3000 r-xp 00000000 fd:00 1384954    /usr/lib64/libc.so.6 (deleted)\n")

		if got := stale.Processes(root); !slices.Equal(got, want) {
			t.Errorf("a child of %s: got %+v, want %+v", parent, got, want)
		}
	}
}

const (
	oldKernel     = "6.12.9-gentoo"
	currentKernel = "7.0.2-gentoo"
	genKernel     = "6.6.13-gentoo"
	revisedKernel = "6.12.50-gentoo-r2"
	loadedModules = "ext4 1 0 - Live\n"
)

// kernelCase is a system with its running kernel, the files of /boot, the directories of /lib/modules and the
// modules loaded, and what it tells.
type kernelCase struct {
	name, running, loaded, newest string
	boot, modules                 []string
	pending, isGone               bool
}

func kernelCases() []kernelCase {
	return []kernelCase{
		{
			name: "newer in boot", running: oldKernel,
			boot: []string{
				"vmlinuz-" + oldKernel, "vmlinuz-6.12.10-gentoo", "vmlinuz-6.12.11-gentoo.old",
				"config-7.0.0-gentoo", "initramfs-6.13.0-gentoo.img", "System.map-6.13.0",
			},
			// Modules left behind count for nothing while /boot has kernels.
			modules: []string{oldKernel, "7.1.0-test"}, loaded: loadedModules,
			newest: "6.12.10-gentoo", pending: true, isGone: false,
		},
		{
			name: "boot unmounted", running: oldKernel, boot: nil,
			modules: []string{oldKernel, "6.18.1-gentoo"}, loaded: "",
			newest: "6.18.1-gentoo", pending: true, isGone: false,
		},
		{
			name:    "up to date",
			running: currentKernel,
			boot:    []string{"kernel-6.19.3-gentoo", "kernel-" + currentKernel},
			modules: []string{currentKernel},
			loaded:  loadedModules,
			newest:  currentKernel,
			pending: false,
			isGone:  false,
		},
		{
			name: "genkernel", running: genKernel, boot: []string{"kernel-genkernel-x86_64-6.6.21-gentoo"},
			modules: nil, loaded: loadedModules,
			newest: "6.6.21-gentoo", pending: true, isGone: true,
		},
		{
			// A revision of the sources, as gentoo-sources-6.12.50-r1, keeps the numbers of the kernel.
			name: "newer revision", running: "6.12.50-gentoo", boot: []string{
				"vmlinuz-6.12.50-gentoo", "vmlinuz-6.12.50-gentoo-r1", "vmlinuz-6.12.50-rc1",
			},
			modules: []string{"6.12.50-gentoo"}, loaded: loadedModules,
			newest: "6.12.50-gentoo-r1", pending: true, isGone: false,
		},
		{
			name: "running revision", running: revisedKernel, boot: []string{
				"vmlinuz-6.12.50-gentoo-r1", "vmlinuz-" + revisedKernel,
			},
			modules: []string{revisedKernel}, loaded: loadedModules,
			newest: revisedKernel, pending: false, isGone: false,
		},
		{
			name:    "uncompressed",
			running: oldKernel,
			boot:    []string{"vmlinuz-" + oldKernel, "vmlinux-" + currentKernel},
			modules: []string{oldKernel},
			loaded:  loadedModules,
			newest:  currentKernel,
			pending: true,
			isGone:  false,
		},
		{
			name: "no modules", running: genKernel, boot: []string{"bzImage-" + genKernel},
			modules: nil, loaded: "",
			newest: genKernel, pending: false, isGone: false,
		},
	}
}

func TestAReplacedKernelIsTold(t *testing.T) {
	t.Parallel()

	for _, test := range kernelCases() {
		root := t.TempDir()
		write(t, filepath.Join(root, "proc", "sys", "kernel", "osrelease"), test.running+"\n")
		write(t, filepath.Join(root, "proc", "modules"), test.loaded)

		for _, name := range test.boot {
			write(t, filepath.Join(root, "boot", name), "")
		}

		for _, release := range test.modules {
			write(t, filepath.Join(root, "lib", "modules", release, "modules.dep"), "")
		}

		got := stale.ReadKernel(root)
		if got.Running != test.running || got.Newest != test.newest || got.Pending() != test.pending ||
			got.ModulesGone != test.isGone {
			t.Errorf("%s: %+v, pending %v", test.name, got, got.Pending())
		}
	}

	if got := stale.ReadKernel(t.TempDir()); got.Pending() || got.ModulesGone {
		t.Errorf("without /proc: %+v", got)
	}
}

func TestTheNewestKernelMayBeAUnifiedImage(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// The last one is the copy that installkernel keeps of the image before.
	for _, release := range []string{oldKernel, currentKernel, "7.0.0-gentoo-old"} {
		write(t, filepath.Join(root, "boot", "vmlinuz-"+release+".efi"), "")
	}

	if got := stale.ReadKernel(root).Newest; got != currentKernel {
		t.Errorf("newest %q; want %s", got, currentKernel)
	}
}

// Two kernels of one version, as when the kernel of the distribution takes the place of the sources: glus kernel
// modules told the last one by name, and doctor and glus update --modules the first one.
func TestTheNewestOfTwoKernelsOfAVersionIsTheLastByName(t *testing.T) {
	t.Parallel()

	const dist = currentKernel + "-dist"

	root := t.TempDir()
	write(t, filepath.Join(root, "proc", "sys", "kernel", "osrelease"), currentKernel+"\n")

	for _, release := range []string{currentKernel, dist} {
		write(t, filepath.Join(root, "boot", "vmlinuz-"+release), "")
	}

	if got := stale.ReadKernel(root); got.Newest != dist || got.Pending() {
		t.Errorf("newest %q, pending %v; want %s", got.Newest, got.Pending(), dist)
	}
}

// Trigger: /boot is not mounted, and /lib/modules holds a copy of the modules named after its date, which was the
// newest kernel.
func TestACopyOfTheModulesIsNoNewerKernel(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, filepath.Join(root, "proc", "sys", "kernel", "osrelease"), currentKernel+"\n")

	for _, name := range []string{currentKernel, "20261201-copy"} {
		write(t, filepath.Join(root, "lib", "modules", name, "modules.dep"), "")
	}

	if got := stale.ReadKernel(root); got.Newest != currentKernel || got.Pending() {
		t.Errorf("newest %q, pending %v; want %s", got.Newest, got.Pending(), currentKernel)
	}
}
