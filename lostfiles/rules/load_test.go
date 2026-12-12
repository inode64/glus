package rules_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	baseFile = "00-base.conf"
	appFile  = "app-misc/foo.conf"
	// gentooRules is the directory of the rule files of a Gentoo tree, and of a tree whose distribution glus cannot
	// tell.
	gentooRules = "/etc/portage/lostfiles.rules"
	// gentoo and debian are IDs of os-release.
	gentoo = "gentoo"
	debian = "debian"
)

func shipped() fstest.MapFS {
	return fstest.MapFS{
		baseFile:            mapFile("/etc/base\n"),
		"10-other.conf":     mapFile("/etc/other\n"),
		"20-off.conf":       mapFile("/etc/off\n"),
		"README":            mapFile("not rules\n"),
		appFile:             mapFile("[app-misc/foo]\n/var/lib/foo/\n"),
		"app-misc/bar.conf": mapFile("[app-misc/bar]\n/var/lib/bar/\n"),
	}
}

func mapFile(content string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(content), Mode: 0, ModTime: time.Time{}, Sys: nil}
}

func treeRoot(t *testing.T, dropIns map[string]string) *fsroot.Root {
	t.Helper()

	dir := t.TempDir()
	for name, content := range dropIns {
		vdbtest.File(t, dir, gentooRules+"/"+name, content)
	}

	root := vdbtest.Root(t, dir)

	return root
}

func patterns(files []*rules.File) string {
	var list []string

	for _, file := range files {
		for _, section := range file.Sections {
			for _, pattern := range section.Patterns {
				list = append(list, file.Name+":"+pattern.Text)
			}
		}
	}

	return strings.Join(list, " ")
}

func TestLoadAddsDropInsToTheShippedFiles(t *testing.T) {
	t.Parallel()

	root := treeRoot(t, map[string]string{
		"10-other.conf":     "/etc/more\n",
		"20-off.conf":       "",
		"15-local.conf":     "/srv/local\n",
		".hidden.conf":      "/hidden\n",
		".hidden/app.conf":  "/hidden\n",
		"notes.txt":         "/notes\n",
		appFile:             "[app-misc/foo]\n/var/lib/foo/local\n",
		"www-apps/web.conf": "/srv/web\n",
	})

	extra := filepath.Join(t.TempDir(), "extra.conf")

	err := os.WriteFile(extra, []byte("/etc/extra\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults:   shipped(),
		ConfigDir:  "",
		Files:      []string{extra},
		Patterns:   []string{"/etc/pattern"},
		NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	// A drop-in named like a shipped file adds to it, and an empty one adds nothing.
	dropIn := gentooRules + "/"

	want := "00-base.conf:/etc/base 10-other.conf:/etc/other 20-off.conf:/etc/off app-misc/bar.conf:/var/lib/bar/ " +
		"app-misc/foo.conf:/var/lib/foo/ " + dropIn + "10-other.conf:/etc/more " + dropIn + "15-local.conf:/srv/local " +
		dropIn + "app-misc/foo.conf:/var/lib/foo/local " + dropIn + "www-apps/web.conf:/srv/web " +
		extra + ":/etc/extra command line:/etc/pattern"
	if got := patterns(files); got != want {
		t.Fatalf("Load() = %s\nwant %s", got, want)
	}

	files, err = rules.Load(root, rules.LoadOptions{
		Defaults: shipped(), ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: true,
	})
	if err != nil || !strings.HasPrefix(patterns(files), dropIn+"10-other.conf:/etc/more ") {
		t.Fatalf("Load(no defaults) = %s, %v; want the drop-ins alone", patterns(files), err)
	}

	files, err = rules.Load(root, rules.LoadOptions{
		Defaults: shipped(), ConfigDir: "/nowhere", Files: nil, Patterns: nil, NoDefaults: true,
	})
	if err != nil || len(files) != 0 {
		t.Fatalf("Load(no defaults, missing drop-in directory) = %s, %v", patterns(files), err)
	}
}

func TestLoadReportsBadFiles(t *testing.T) {
	t.Parallel()

	root := treeRoot(t, map[string]string{"50-bad.conf": "relative\n"})

	_, err := rules.Load(root, rules.LoadOptions{
		Defaults:   shipped(),
		ConfigDir:  "",
		Files:      []string{"/nonexistent/rules.conf"},
		Patterns:   []string{"also relative"},
		NoDefaults: false,
	})

	for _, want := range []string{
		gentooRules + "/50-bad.conf:1:", "/nonexistent/rules.conf", "command line #1",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Load() error = %v; want it to mention %q", err, want)
		}
	}

	if !errors.Is(err, rules.ErrSyntax) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load() error = %v; want ErrSyntax and ErrNotExist", err)
	}
}

// The failed logins of pam_tally2 are expected where the PAM of Debian may still write them, and not on Gentoo,
// whose PAM dropped the module.
func TestShippedRulesExpectTallylogOnlyFromThePAMOfDebian(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		os, pkg string
		want    bool
	}{
		{os: gentoo, pkg: "sys-libs/pam", want: false},
		{os: debian, pkg: "libpam-modules", want: true},
	} {
		set := rules.Compile(files, rules.Env{
			Installed: installed(test.pkg), RealDir: nil, Versions: nil,
			OS: func(id string) bool { return id == test.os }, Init: "",
		})

		if rule, _, found := set.Explain("/var/log/tallylog", false); found != test.want {
			t.Errorf("on %s, Explain(/var/log/tallylog) = %+v, %v; want %v", test.os, rule, found, test.want)
		}
	}
}

// /etc/environment, which the administrator writes, is expected where pam_env or the user manager of systemd reads
// it, and reported where nothing does.
func TestShippedRulesExpectTheEnvironmentOfPAMAndSystemd(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		pkg  string
		want bool
	}{
		{pkg: "sys-libs/pam", want: true},
		{pkg: "sys-apps/systemd", want: true},
		{pkg: "sys-apps/openrc", want: false},
	} {
		set := rules.Compile(files, rules.Env{
			Installed: installed(test.pkg), RealDir: nil, Versions: nil,
			OS: func(id string) bool { return id == gentoo }, Init: "",
		})

		if rule, _, found := set.Explain("/etc/environment", false); found != test.want {
			t.Errorf("with %s, Explain(/etc/environment) = %+v, %v; want %v", test.pkg, rule, found, test.want)
		}
	}
}

// The rules that the administrator writes for polkit are expected where polkitd reads them, and nothing else in
// their directory is.
func TestShippedRulesExpectTheRulesOfPolkit(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	const local = "/etc/polkit-1/rules.d/60-local.rules"

	for _, test := range []struct {
		os, pkg, path string
		want          bool
	}{
		{os: gentoo, pkg: "sys-auth/polkit", path: local, want: true},
		{os: debian, pkg: "polkitd", path: local, want: true},
		{os: gentoo, pkg: "sys-auth/polkit", path: local + ".bak", want: false},
		{os: gentoo, pkg: "app-emulation/libvirt", path: local, want: false},
	} {
		set := rules.Compile(files, rules.Env{
			Installed: installed(test.pkg), RealDir: nil, Versions: nil,
			OS: func(id string) bool { return id == test.os }, Init: "",
		})

		if rule, _, found := set.Explain(test.path, false); found != test.want {
			t.Errorf("with %s, Explain(%s) = %+v, %v; want %v", test.pkg, test.path, rule, found, test.want)
		}
	}
}

// What the packages of a Debian server make without recording it: a mail server, a kernel with its initramfs, and
// the indexes of udev and of the MIME types.
func TestShippedRulesExpectWhatTheMaintainerScriptsOfDebianMake(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	const (
		eximBase   = "exim4-base"
		eximConfig = "exim4-config"
		linuxBase  = "linux-base"
		hwdb       = "/usr/lib/udev/hwdb.bin"
		mimeCache  = "/usr/share/mime/mime.cache"
	)

	for _, test := range []struct {
		os, pkg, path string
		want          bool
	}{
		{os: debian, pkg: eximBase, path: "/etc/default/exim4", want: true},
		{os: debian, pkg: eximBase, path: "/var/spool/exim4/input/1abc-D", want: true},
		{os: debian, pkg: eximBase, path: "/var/log/exim4/mainlog", want: true},
		{os: debian, pkg: eximConfig, path: "/etc/exim4/update-exim4.conf.conf", want: true},
		{os: debian, pkg: eximConfig, path: "/etc/mailname", want: true},
		{os: debian, pkg: eximConfig, path: "/etc/aliases", want: true},
		{os: debian, pkg: eximConfig, path: "/etc/exim4/exim.key", want: true},
		{os: debian, pkg: eximConfig, path: "/etc/exim4/exim4.conf.old", want: false},
		{os: debian, pkg: eximBase, path: "/etc/mailname", want: false},
		{os: debian, pkg: linuxBase, path: "/initrd.img", want: true},
		{os: debian, pkg: linuxBase, path: "/initrd.img.old", want: true},
		{os: debian, pkg: linuxBase, path: "/initrd.img.bak", want: false},
		{os: debian, pkg: "initramfs-tools-core", path: "/etc/initramfs-tools/modules", want: true},
		{os: debian, pkg: "apparmor", path: "/etc/apparmor.d/tunables/home.d/ubuntu", want: true},
		{os: debian, pkg: "apparmor", path: "/etc/apparmor.d/tunables/xdg-user-dirs.d/site.local", want: true},
		{os: debian, pkg: "apt-listchanges", path: "/etc/apt/listchanges.conf", want: true},
		{os: debian, pkg: "chrony", path: "/etc/chrony/chrony.conf", want: true},
		{os: debian, pkg: "chrony", path: "/etc/chrony/chrony.keys", want: true},
		{os: debian, pkg: "udev", path: hwdb, want: true},
		{os: debian, pkg: "systemd", path: hwdb, want: false},
		{os: gentoo, pkg: "sys-apps/systemd-utils", path: hwdb, want: true},
		{os: debian, pkg: "shared-mime-info", path: mimeCache, want: true},
		{os: gentoo, pkg: "x11-misc/shared-mime-info", path: mimeCache, want: true},
		{os: debian, pkg: "mailcap", path: mimeCache, want: false},
	} {
		set := rules.Compile(files, rules.Env{
			Installed: installed(test.pkg), RealDir: nil, Versions: nil,
			OS: func(id string) bool { return id == test.os }, Init: "",
		})

		if rule, _, found := set.Explain(test.path, false); found != test.want {
			t.Errorf("with %s, Explain(%s) = %+v, %v; want %v", test.pkg, test.path, rule, found, test.want)
		}
	}
}

func TestShippedRulesParse(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(files) == 0 || files[0].Name != baseFile {
		t.Fatalf("shipped rules = %s", patterns(files))
	}

	set := rules.Compile(files, rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: ""})

	rule, _, found := set.Explain("/etc/passwd", false)
	if !found || rule.File != baseFile {
		t.Fatalf("Explain(/etc/passwd) = %+v, %v", rule, found)
	}
}

// TestShippedPackageFilesNameTheirPackage keeps the rules of a package in the file named after it, and only applying
// where it is installed.
func TestShippedPackageFilesNameTheirPackage(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		pkg, isPackage := strings.CutSuffix(file.Name, ".conf")
		if !strings.Contains(pkg, "/") || !isPackage {
			continue
		}

		// The packages of Debian and Ubuntu have no category: their files gather under debian/.
		pkg = strings.TrimPrefix(pkg, "debian/")

		for _, section := range file.Sections {
			if len(section.Patterns) > 0 && !namesPackage(section.Condition, pkg) {
				t.Errorf("%s: a section at line %d does not name %s among its conditions", file.Name,
					section.Patterns[0].Line, pkg)
			}
		}
	}
}

func namesPackage(condition rules.Condition, pkg string) bool {
	for _, term := range condition.Terms {
		if term.Package == pkg && !term.Negated {
			return true
		}
	}

	return false
}

func TestConfigDirFollowsTheDistribution(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")
	vdbtest.File(t, dir, "/etc/glus/lostfiles.rules/50-local.conf", "/srv/local/\n")
	vdbtest.File(t, dir, gentooRules+"/50-gentoo.conf", "/srv/gentoo/\n")

	root := vdbtest.Root(t, dir)

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: shipped(), ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: true,
	})
	if err != nil || len(files) != 1 || files[0].Name != "/etc/glus/lostfiles.rules/50-local.conf" ||
		rules.ConfigDir(root) != "/etc/glus/lostfiles.rules" {
		t.Errorf("Load() on Ubuntu = %s, %v; ConfigDir() = %s", patterns(files), err, rules.ConfigDir(root))
	}
}
