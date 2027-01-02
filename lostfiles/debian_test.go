package lostfiles_test

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// TestScanOnDebian scans an Ubuntu whose dpkg leaves the manuals out, as its container images do: the link of a
// manual to another is not broken, while a link that its package installed broken is; the updates that dpkg set
// aside and the configuration that it replaced come with their hints; the database of dpkg is expected.
func TestScanOnDebian(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")
	file("/etc/dpkg/dpkg.cfg.d/excludes", "path-exclude=/usr/share/man/*\n")
	file("/usr/bin/foo", "foo")
	file("/usr/bin/stray", "stray")
	file("/etc/foo.conf", "mine\n")
	file("/etc/foo.conf.dpkg-dist", "theirs\n")
	file("/etc/foo.conf.dpkg-old", "replaced\n")
	vdbtest.Dir(t, dir, "/usr/share/man/man1")
	vdbtest.Link(t, dir, "/usr/share/man/man1/bar.1.gz", "foo.1.gz")
	vdbtest.Link(t, dir, "/usr/bin/broken", "gone")

	dpkgtest.Install(t, dir, dpkgtest.New("base-files", "13ubuntu10"), "/etc", "/etc/os-release", "/usr",
		"/usr/bin", "/usr/share", "/usr/share/man", "/usr/share/man/man1", "/var", "/var/lib")
	dpkgtest.Install(t, dir, dpkgtest.New("dpkg", "1.22.6"), "/etc/dpkg", "/etc/dpkg/dpkg.cfg.d")

	foo := dpkgtest.New("foo", "1.0-1")
	foo.Conffiles = []string{"/etc/foo.conf"}
	dpkgtest.Install(t, dir, foo, "/usr/bin/foo", "/usr/bin/broken", "/usr/share/man/man1/foo.1.gz",
		"/usr/share/man/man1/bar.1.gz", "/etc/foo.conf")

	root := vdbtest.Root(t, dir)

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	vdbtest.File(t, filepath.Dir(mountinfo), "/mountinfo", "")

	events, _ := scan(t, lostfiles.Config{
		Root: root, Rules: files, Init: "", MountInfo: mountinfo, Strict: false, NoStateDirs: false,
		NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
		ReportPruned: false, Force: false, InUse: false, AcceptOpen: false,
	}, "/etc", "/usr", "/var")

	want := []string{
		"file /etc/foo.conf.dpkg-dist [" + lostfiles.HintConfigPending + "]",
		"file /etc/foo.conf.dpkg-old [" + lostfiles.HintConfigBackup + "]",
		"broken /usr/bin/broken [" + lostfiles.HintRecorded + "]",
		"file /usr/bin/stray",
	}
	if !slices.Equal(events.lost, want) {
		t.Errorf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

// Ubuntu takes the translations out of its packages and ships them in the language packs, so the links that its
// packages keep to those of a language without its pack are not broken. One whose target a package records is, and so
// is any of them on Debian.
func TestScanOnUbuntuKnowsTheTranslationsOfTheLanguagePacks(t *testing.T) {
	t.Parallel()

	const (
		help    = "broken /usr/share/help/de/foo/index.page [" + lostfiles.HintRecorded + "]"
		times   = "broken /usr/share/locale/af/LC_TIME/foo.mo [" + lostfiles.HintRecorded + "]"
		deleted = "broken /usr/share/locale/es/LC_TIME/foo.mo [" + lostfiles.HintRecorded + "]"
		manual  = "broken /usr/share/locale/es/foo.txt [" + lostfiles.HintRecorded + "]"
	)

	for release, want := range map[string][]string{
		"ID=ubuntu\nID_LIKE=debian\n":               {deleted, manual},
		"ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n": {deleted, manual},
		"ID=debian\n": {help, times, deleted, manual},
	} {
		dir := t.TempDir()
		vdbtest.File(t, dir, "/etc/os-release", release)

		links := map[string]string{
			"/usr/share/help/de/foo/index.page":   "../../../help-langpack/de/foo/index.page",
			"/usr/share/locale/af/LC_TIME/foo.mo": "../LC_MESSAGES/foo.mo",
			"/usr/share/locale/es/LC_TIME/foo.mo": "../LC_MESSAGES/foo.mo",
			"/usr/share/locale/es/foo.txt":        "gone.txt",
		}
		for name, target := range links {
			vdbtest.Link(t, dir, name, target)
		}

		dpkgtest.Install(t, dir, dpkgtest.New("foo", "1.0-1"), slices.Concat(slices.Collect(maps.Keys(links)), []string{
			"/usr", "/usr/share", "/usr/share/help", "/usr/share/help/de", "/usr/share/help/de/foo",
			"/usr/share/locale", "/usr/share/locale/af", "/usr/share/locale/af/LC_TIME", "/usr/share/locale/es",
			"/usr/share/locale/es/LC_TIME", "/usr/share/locale/es/LC_MESSAGES/foo.mo",
		})...)

		mountinfo := filepath.Join(t.TempDir(), "mountinfo")
		vdbtest.File(t, filepath.Dir(mountinfo), "/mountinfo", "")

		events, _ := scan(t, lostfiles.Config{
			Root: vdbtest.Root(t, dir), Rules: nil, Init: "", MountInfo: mountinfo, Strict: false, NoStateDirs: false,
			NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
			ReportPruned: false, Force: false, InUse: false, AcceptOpen: false,
		}, "/usr")
		if !slices.Equal(events.lost, want) {
			t.Errorf("with %q, lost:\n%s\nwant:\n%s", release, strings.Join(events.lost, "\n"),
				strings.Join(want, "\n"))
		}
	}
}

// A daemon that an interpreter runs from a script copied by hand writes a log that no package records: the
// interpreter does not vouch for it, as dev-lang/ruby does not on Gentoo.
func TestAcceptOpenDoesNotTakeWhatADebianInterpreterWritesAsRecorded(t *testing.T) {
	t.Parallel()

	for pkg, exe := range map[string]string{
		"bash": "/usr/bin/bash", "python3.13-minimal": "/usr/bin/python3.13", "ruby3.3": "/usr/bin/ruby3.3",
		"php8.4-cli": "/usr/bin/php8.4", "lua5.4": "/usr/bin/lua5.4", "tcl8.6": "/usr/bin/tclsh8.6",
		"python2.7-minimal": "/usr/bin/python2.7", "busybox": "/usr/bin/busybox", "mksh": "/usr/bin/mksh",
	} {
		events, _ := scan(t, interpreterTree(t, pkg, exe), "/var/log")
		if want := []string{"file /var/log/tool.log"}; !slices.Equal(events.lost, want) {
			t.Errorf("with %s: lost %q; want %q", pkg, events.lost, want)
		}
	}
}

// interpreterTree is a Debian where exe of pkg runs /root/tool, which no package records, with no terminal, and
// keeps /var/log/tool.log open to write.
func interpreterTree(t *testing.T, pkg, exe string) lostfiles.Config {
	t.Helper()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")
	file(exe, "elf")
	file("/root/tool", "#!script copied by hand\n")
	file("/var/log/tool.log", "log\n")
	dpkgtest.Install(t, dir, dpkgtest.New("base-files", "13"), "/etc", "/usr", "/usr/bin", "/var", "/var/log", "/root")
	dpkgtest.Install(t, dir, dpkgtest.New(pkg, "1.0-1"), exe)

	for name, target := range map[string]string{
		"/proc/self": "600", "/proc/600/ns/mnt": "mnt:[1]", "/proc/900/ns/mnt": "mnt:[1]", "/proc/900/exe": exe,
		"/proc/900/fd/3": "/var/log/tool.log",
	} {
		vdbtest.Link(t, dir, name, target)
	}

	file("/proc/900/fdinfo/3", "pos:\t0\nflags:\t0102001\n")
	file("/proc/900/stat", "900 (tool) S 1 1 1 0 -1")
	file("/proc/900/cmdline", filepath.Base(exe)+"\x00/root/tool\x00")
	file("/proc/600/stat", "600 (glus) S 1 1 1 0 -1")

	root := vdbtest.Root(t, dir)

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	vdbtest.File(t, filepath.Dir(mountinfo), "/mountinfo", "")

	return lostfiles.Config{
		Root: root, Rules: files, Init: "", MountInfo: mountinfo, Strict: false, NoStateDirs: false,
		NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
		ReportPruned: false, Force: false, InUse: false, AcceptOpen: true,
	}
}

// The rules of apt's configuration leave an update that dpkg set aside, and what a container image adds, to report.
func TestScanReportsWhatDpkgSetAsideInTheConfigurationOfApt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")
	file("/etc/apt/sources.list.d/debian.sources", "Types: deb\n")
	file("/etc/apt/apt.conf.d/20auto-upgrades", "APT::Periodic::Unattended-Upgrade \"1\";\n")
	file("/etc/apt/apt.conf.d/50unattended-upgrades", "mine\n")
	file("/etc/apt/apt.conf.d/50unattended-upgrades.ucf-dist", "theirs\n")
	file("/etc/apt/apt.conf.d/docker-clean", "image\n")
	file("/etc/dpkg/dpkg.cfg.d/excludes", "path-exclude=/usr/share/man/*\n")
	file("/etc/dpkg/dpkg.cfg.d/unsafe.dpkg-dist", "force-unsafe-io\n")

	dpkgtest.Install(t, dir, dpkgtest.New("base-files", "13.8"), "/etc", "/etc/os-release")
	dpkgtest.Install(t, dir, dpkgtest.New("apt", "3.0.4"), "/etc/apt", "/etc/apt/apt.conf.d",
		"/etc/apt/sources.list.d")
	dpkgtest.Install(t, dir, dpkgtest.New("dpkg", "1.22.22"), "/etc/dpkg", "/etc/dpkg/dpkg.cfg.d")

	root := vdbtest.Root(t, dir)

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	vdbtest.File(t, filepath.Dir(mountinfo), "/mountinfo", "")

	events, _ := scan(t, lostfiles.Config{
		Root: root, Rules: files, Init: "", MountInfo: mountinfo, Strict: false, NoStateDirs: false,
		NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
		ReportPruned: false, Force: false, InUse: false, AcceptOpen: false,
	}, "/etc")

	want := []string{
		"file /etc/apt/apt.conf.d/50unattended-upgrades.ucf-dist [" + lostfiles.HintConfigPending + "]",
		"file /etc/apt/apt.conf.d/docker-clean",
		"file /etc/dpkg/dpkg.cfg.d/unsafe.dpkg-dist [" + lostfiles.HintConfigPending + "]",
	}
	if !slices.Equal(events.lost, want) {
		t.Errorf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

// Ubuntu 18.04 has Python 3.6 by default, and 3.8 beside it: the bytecode of both is expected, and not that of a
// removed 3.7.
func TestScanExpectsTheBytecodeOfEachPythonOfDebian(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := func(name, content string) { vdbtest.File(t, dir, name, content) }

	file("/etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")
	file("/usr/bin/python3.6", "elf")
	file("/usr/bin/python3.8", "elf")
	file("/usr/lib/python3/dist-packages/foo.py", "foo")

	for _, version := range []string{"36", "37", "38"} {
		file("/usr/lib/python3/dist-packages/__pycache__/foo.cpython-"+version+".pyc", "bytecode")
	}

	dpkgtest.Install(t, dir, dpkgtest.New("base-files", "10.1ubuntu2"), "/etc", "/etc/os-release", "/usr",
		"/usr/lib", "/usr/bin")
	dpkgtest.Install(t, dir, dpkgtest.New("python3-minimal", "3.6.7-1~18.04"))
	dpkgtest.Install(t, dir, dpkgtest.New("python3.6-minimal", "3.6.9-1~18.04ubuntu1"), "/usr/bin/python3.6")
	dpkgtest.Install(t, dir, dpkgtest.New("python3.8-minimal", "3.8.0-3ubuntu1~18.04.2"), "/usr/bin/python3.8")
	dpkgtest.Install(t, dir, dpkgtest.New("python3-foo", "1"), "/usr/lib/python3", "/usr/lib/python3/dist-packages",
		"/usr/lib/python3/dist-packages/foo.py")

	root := vdbtest.Root(t, dir)

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	vdbtest.File(t, filepath.Dir(mountinfo), "/mountinfo", "")

	events, _ := scan(t, lostfiles.Config{
		Root: root, Rules: files, Init: "", MountInfo: mountinfo, Strict: false, NoStateDirs: false,
		NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
		ReportPruned: false, Force: false, InUse: false, AcceptOpen: false,
	}, "/usr")

	want := []string{"file /usr/lib/python3/dist-packages/__pycache__/foo.cpython-37.pyc"}
	if !slices.Equal(events.lost, want) {
		t.Errorf("lost %q; want %q", events.lost, want)
	}
}
