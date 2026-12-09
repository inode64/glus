package lostfiles_test

import (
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
