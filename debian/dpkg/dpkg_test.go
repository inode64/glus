package dpkg_test

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// nginxConf is the configuration file that nginx-common, removed, left.
const nginxConf = "/etc/nginx/nginx.conf"

const statusSample = `Package: base-files
Essential: yes
Status: install ok installed
Installed-Size: 500
Architecture: amd64
Multi-Arch: foreign
Version: 13.8+deb13u8
Conffiles:
 /etc/debian_version 5083b062d604e11d8d155d0a1b80fe49
 /etc/old name with spaces 0123456789abcdef0123456789abcdef obsolete
 /etc/gone.conf 72cfd272ace172fa35026445fbef9b03 obsolete remove-on-upgrade
Description: Debian base system miscellaneous files
 This package contains the basic filesystem hierarchy of a Debian system.
 .
 More text.

Package: libc6
Status: hold ok installed
Architecture: amd64
Multi-Arch: same
Version: 2.41-12
Pre-Depends: libgcc-s1

Package: nginx-common
Status: deinstall ok config-files
Architecture: all
Version: 1.26.3-3
`

func TestReadStatus(t *testing.T) {
	t.Parallel()

	packages, err := dpkg.ReadStatus(strings.NewReader(statusSample))
	if err != nil {
		t.Fatal(err)
	}

	if len(packages) != 3 {
		t.Fatalf("ReadStatus() = %d packages; want 3", len(packages))
	}

	checkBaseFiles(t, packages[0])

	libc, nginx := packages[1], packages[2]
	if libc.ID() != "libc6:amd64=2.41-12" || libc.InfoName() != "libc6:amd64" || !libc.Held() ||
		libc.PreDepends != "libgcc-s1" || !libc.Present() {
		t.Errorf("libc6 = %+v", libc)
	}

	if nginx.State != dpkg.ConfigFiles || !nginx.Present() || nginx.Unfinished() {
		t.Errorf("nginx-common = %+v", nginx)
	}
}

func checkBaseFiles(t *testing.T, base dpkg.Package) {
	t.Helper()

	want := []dpkg.Conffile{
		{Path: "/etc/debian_version", MD5: "5083b062d604e11d8d155d0a1b80fe49", Obsolete: false, RemoveOnUpgrade: false},
		{
			Path: "/etc/old name with spaces", MD5: "0123456789abcdef0123456789abcdef", Obsolete: true,
			RemoveOnUpgrade: false,
		},
		{Path: "/etc/gone.conf", MD5: "72cfd272ace172fa35026445fbef9b03", Obsolete: true, RemoveOnUpgrade: true},
	}
	if base.Name != "base-files" || base.InstalledSize != 500 || !slices.Equal(base.Conffiles, want) ||
		base.ID() != "base-files=13.8+deb13u8" || base.Unfinished() || base.Held() {
		t.Errorf("base-files = %+v", base)
	}
}

func TestReadStatusRejectsMalformedRecords(t *testing.T) {
	t.Parallel()

	for _, content := range []string{" continues nothing\n", "Package: a\nno colon here\n", "Version: 1\n"} {
		_, err := dpkg.ReadStatus(strings.NewReader(content))
		if !errors.Is(err, dpkg.ErrMalformed) {
			t.Errorf("ReadStatus(%q) error = %v; want ErrMalformed", content, err)
		}
	}
}

func TestUpstream(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"1:9.6p1-3":         "9.6p1",
		"5.2.37-2+b10":      "5.2.37",
		"1.22.22":           "1.22.22",
		"2:1.2-3-4":         "1.2-3",
		"2.39-0ubuntu8.12":  "2.39",
		"1:2.0~rc1+dfsg-1":  "2.0~rc1+dfsg",
		"20240101.0ubuntu1": "20240101.0ubuntu1",
		// A hyphen that leaves nothing before it does not end an upstream version.
		"1:-1": "-1",
	}

	for version, want := range tests {
		if got := dpkg.Upstream(version); got != want {
			t.Errorf("Upstream(%q) = %q; want %q", version, got, want)
		}
	}
}

func TestPackagesApplyTheJournal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/var/lib/dpkg/status", statusSample)
	// dpkg numbers the journal; 10 comes after 9, and a temporary file is not part of it.
	vdbtest.File(t, dir, "/var/lib/dpkg/updates/0010",
		"Package: libc6\nStatus: install ok installed\nArchitecture: amd64\nMulti-Arch: same\nVersion: 2.41-13\n")
	vdbtest.File(t, dir, "/var/lib/dpkg/updates/0009",
		"Package: libc6\nStatus: install ok unpacked\nArchitecture: amd64\nMulti-Arch: same\nVersion: 2.41-13\n")
	vdbtest.File(t, dir, "/var/lib/dpkg/updates/tmp.i", "Package: ignored\nVersion: 1\n")
	vdbtest.File(t, dir, "/var/lib/dpkg/updates/0011",
		"Package: libc6\nStatus: install ok unpacked\nArchitecture: i386\nMulti-Arch: same\nVersion: 2.41-13\n")

	database, err := dpkg.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	packages, err := database.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	ids := make([]string, 0, len(packages))
	for _, pkg := range packages {
		ids = append(ids, pkg.ID()+" "+pkg.State)
	}

	want := []string{
		"base-files=13.8+deb13u8 installed", "libc6:amd64=2.41-13 installed", "libc6:i386=2.41-13 unpacked",
		"nginx-common=1.26.3-3 config-files",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("Packages() = %q; want %q", ids, want)
	}

	busy, err := database.Source().Busy(t.Context())
	if err != nil || !slices.Equal(busy, []string{"libc6:i386=2.41-13 (unpacked)"}) {
		t.Fatalf("Busy() = %q, %v", busy, err)
	}
}

func TestOpenRequiresADatabase(t *testing.T) {
	t.Parallel()

	_, err := dpkg.Open(vdbtest.Root(t, t.TempDir()))
	if !errors.Is(err, dpkg.ErrNoDatabase) {
		t.Fatalf("Open() error = %v; want ErrNoDatabase", err)
	}
}

// system is a small Debian tree: merged-usr, a diversion of a file of bash, a Multi-Arch library, the
// configuration files of a removed package, and a file that dpkg's filters left out.
func system(t *testing.T) (string, *fsroot.Root, *dpkg.Source) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.Link(t, dir, "/bin", "usr/bin")
	vdbtest.File(t, dir, "/usr/bin/bash", "bash\n")
	vdbtest.Link(t, dir, "/usr/bin/sh", "dash")
	vdbtest.File(t, dir, "/usr/bin/dash", "dash\n")
	vdbtest.File(t, dir, "/etc/bash.bashrc", "configured\n")
	vdbtest.File(t, dir, "/usr/bin/which", "which\n")
	vdbtest.File(t, dir, "/usr/lib/x86_64-linux-gnu/libc.so.6", "libc\n")
	vdbtest.File(t, dir, nginxConf, "left\n")

	bash := dpkgtest.New("bash", "5.2.37-2")
	bash.Conffiles = []string{"/etc/bash.bashrc"}
	dpkgtest.Install(t, dir, bash, "/bin", "/bin/bash", "/etc", "/etc/bash.bashrc", "/usr/share/man/man1/bash.1.gz")
	dpkgtest.Install(t, dir, dpkgtest.New("dash", "0.5.12-12"), "/usr", "/usr/bin", "/usr/bin/dash", "/usr/bin/sh")
	dpkgtest.Install(t, dir, dpkgtest.New("debianutils", "5.21"), "/usr/bin/which")
	// The administrator moves the file of debianutils away, to put another in its place.
	vdbtest.File(t, dir, "/usr/bin/which.debianutils", "which\n")
	vdbtest.File(t, dir, "/usr/bin/which", "diverted by local\n")
	dpkgtest.Divert(t, dir, "/usr/bin/which", "/usr/bin/which.debianutils", ":")

	libc := dpkgtest.New("libc6", "2.41-12")
	libc.MultiArch = "same"
	dpkgtest.Install(t, dir, libc, "/usr/lib/x86_64-linux-gnu", "/usr/lib/x86_64-linux-gnu/libc.so.6")

	nginx := dpkgtest.New("nginx-common", "1.26.3-3")
	nginx.Status, nginx.Conffiles = "deinstall ok config-files", []string{nginxConf}
	dpkgtest.Install(t, dir, nginx, nginxConf)
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg.d/excludes", "path-exclude=/usr/share/man/*\n")

	root := vdbtest.Root(t, dir)

	database, err := dpkg.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	return dir, root, database.Source()
}

func TestIndexKnowsThePathsOfPackages(t *testing.T) {
	t.Parallel()

	_, root, source := system(t)

	index, err := pkgdb.BuildIndex(t.Context(), source, pkgdb.IndexOptions{StatePrefixes: nil})
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]string{
		"/usr/bin/bash":                       "bash=5.2.37-2 obj",
		"/usr/bin/dash":                       "dash=0.5.12-12 obj",
		"/usr/bin/sh":                         "dash=0.5.12-12 sym",
		"/usr/bin":                            "several dir",
		"/etc/bash.bashrc":                    "bash=5.2.37-2 obj",
		"/usr/bin/which.debianutils":          "debianutils=5.21 obj",
		"/usr/lib/x86_64-linux-gnu/libc.so.6": "libc6:amd64=2.41-12 obj",
		nginxConf:                             "nginx-common=1.26.3-3 obj",
	}

	for name, want := range tests {
		owner, found := index.Lookup(pkgdb.Canonical(root, name))
		if got := describe(index, owner, found); got != want {
			t.Errorf("Lookup(%q) = %q; want %q", name, got, want)
		}
	}

	// The administrator's diversion moved the file of debianutils away: the one at the path is not its own.
	if _, found := index.Lookup("/usr/bin/which"); found {
		t.Error("Lookup(/usr/bin/which) found the diverted path")
	}

	if !index.Installed("libc6") || !index.Installed("nginx-common") || index.Installed("libc6:amd64") {
		t.Error("Installed() does not go by the name alone")
	}
}

func describe(index *pkgdb.Index, owner pkgdb.Owner, found bool) string {
	if !found {
		return "none"
	}

	name := "several"
	if owner.Package != pkgdb.SeveralPackages {
		name = index.Packages()[owner.Package].ID
	}

	switch {
	case owner.Flags&pkgdb.FlagObj != 0:
		return name + " obj"
	case owner.Flags&pkgdb.FlagSym != 0:
		return name + " sym"
	case owner.Flags&pkgdb.FlagDir != 0:
		return name + " dir"
	default:
		return name + " other"
	}
}

// A removed package keeps its configuration files, which dpkg also leaves in its list: Contents names each once,
// and still names them when the list is gone.
func TestContentsOfARemovedPackage(t *testing.T) {
	t.Parallel()

	dir, _, source := system(t)

	packages, err := source.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var removed pkgdb.Package

	for _, pkg := range packages {
		if pkg.Name == "nginx-common" {
			removed = pkg
		}
	}

	want := []string{nginxConf}

	for _, list := range []string{"kept", "lost"} {
		var got []string

		_, err = source.Contents(removed, func(entry pkgdb.Entry) error {
			got = append(got, entry.Path)

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(got, want) {
			t.Errorf("Contents() with the list %s = %q; want %q", list, got, want)
		}

		if list == "kept" {
			err = os.Remove(filepath.Join(dir, dpkg.DatabaseDir, "info", "nginx-common.list"))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// dpkg removed the file of a removed package that it was to remove on upgrade, but keeps it in the record.
func TestContentsLeavesOutWhatDpkgRemovedOnUpgrade(t *testing.T) {
	t.Parallel()

	const list = dpkg.DatabaseDir + "/info/rou.list"

	dir := t.TempDir()
	vdbtest.File(t, dir, path.Join(dpkg.DatabaseDir, dpkg.StatusFile), "Package: rou\n"+
		"Status: deinstall ok config-files\nArchitecture: all\nVersion: 2.0\nConffiles:\n"+
		" /etc/rou/keep.conf ccc87e7257869ad33a6a0bd9e28a4ae4\n"+
		" /etc/rou/rou.conf 72cfd272ace172fa35026445fbef9b03 remove-on-upgrade\n"+
		" /etc/rou/obs.conf e73af36376314c7c0022cb1d204f76b3 obsolete\n\n")
	vdbtest.File(t, dir, list, "/.\n/etc\n/etc/rou\n/etc/rou/keep.conf\n/etc/rou/obs.conf\n")

	database, err := dpkg.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	source := database.Source()

	packages, err := source.Packages(t.Context())
	if err != nil || len(packages) != 1 {
		t.Fatalf("Packages() = %v, %v; want rou", packages, err)
	}

	for _, want := range [][]string{
		{"/etc", "/etc/rou", "/etc/rou/keep.conf", "/etc/rou/obs.conf"},
		// Without the list, the record tells what is left.
		{"/etc/rou/keep.conf", "/etc/rou/obs.conf"},
	} {
		var got []string

		_, err = source.Contents(packages[0], func(entry pkgdb.Entry) error {
			got = append(got, entry.Path)

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(got, want) {
			t.Errorf("Contents() = %q; want %q", got, want)
		}

		err = os.RemoveAll(filepath.Join(dir, list))
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestVerifyComparesTheChecksums(t *testing.T) {
	t.Parallel()

	dir, root, source := system(t)
	vdbtest.File(t, dir, "/usr/bin/dash", "changed\n")
	vdbtest.File(t, dir, "/etc/bash.bashrc", "edited\n")

	excluded, err := dpkg.Excluded(root)
	if err != nil {
		t.Fatal(err)
	}

	packages, err := source.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	verifier := pkgdb.NewVerifier(source)

	var got []string

	for _, pkg := range packages {
		verified, err := verifier.Verify(t.Context(), pkg, pkgdb.VerifyOptions{
			Skip: func(entry pkgdb.Entry) bool { return excluded(entry.Path) }, NoChecksum: false, NoMTime: true,
		})
		if err != nil {
			t.Fatal(err)
		}

		for _, difference := range verified.Differences {
			got = append(got, pkg.ID+" "+difference.Change.String()+" "+difference.Entry.Path)
		}
	}

	want := []string{"bash=5.2.37-2 checksum /etc/bash.bashrc", "dash=0.5.12-12 checksum /usr/bin/dash"}
	if !slices.Equal(got, want) {
		t.Fatalf("Verify() differences = %q; want %q", got, want)
	}
}

func TestExcludedFollowsTheLastMatchingFilter(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// dpkg reads the file of its configuration after those of its directory.
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg", "# no filters\nforce-unsafe-io\npath-exclude=/usr/share/ord/*\n")
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg.d/excludes", `path-exclude=/usr/share/doc/*
path-include=/usr/share/doc/*/copyright
path-exclude /usr/share/locale/*/LC_MESSAGES/*.mo
path-exclude=/usr/share/[!a]*/ma?
path-exclude=/odd\*name
path-exclude=/usr/share/cls/[[:digit:]]*
path-exclude=/usr/share/br/[]x]
path-exclude="/usr/share/quo/*"
path-include=/usr/share/ord/*
`)
	// dpkg skips the files of its configuration directory whose names hold other characters.
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg.d/excludes.dpkg-old", "path-exclude=/usr/bin/*\n")

	excluded, err := dpkg.Excluded(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]bool{
		"/usr/share/doc/bash/README":             true,
		"/usr/share/doc/bash/copyright":          false,
		"/usr/share/doc/bash/sub/dir/copyright":  false,
		"/usr/share/locale/es/LC_MESSAGES/x.mo":  true,
		"/usr/share/locale/es/LC_MESSAGES/x.txt": false,
		"/usr/share/bin/man":                     true,
		"/usr/share/abc/man":                     false,
		"/odd*name":                              true,
		"/oddXname":                              false,
		"/usr/bin/bash":                          false,
		"/usr/share/ord/a":                       true,
		"/usr/share/cls/1a":                      true,
		"/usr/share/cls/b":                       false,
		"/usr/share/br/]":                        true,
		"/usr/share/br/y":                        false,
		"/usr/share/quo/q":                       true,
	}

	for name, want := range tests {
		if got := excluded(name); got != want {
			t.Errorf("excluded(%q) = %v; want %v", name, got, want)
		}
	}
}

func FuzzReadStatus(f *testing.F) {
	f.Add(statusSample)
	f.Add("Package: a\n continued\n\n\nPackage: b\nConffiles:\n /x y z w\n")

	f.Fuzz(func(t *testing.T, content string) {
		packages, err := dpkg.ReadStatus(strings.NewReader(content))
		if err != nil {
			return
		}

		for _, pkg := range packages {
			if pkg.Name == "" {
				t.Fatalf("ReadStatus(%q) returned a package without a name", content)
			}
		}
	})
}

func TestLockBusy(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"dpkg: error: dpkg frontend lock was locked by <unknown> process with pid 19\nNote: removing the lock": true,
		"dpkg: error: dpkg frontend is locked by another process\n":                                            true,
		"dpkg: error: dpkg status database is locked by another process\n":                                     true,
		"dpkg: error: requested operation requires superuser privilege\n":                                      false,
		"E: Could not get lock /var/lib/dpkg/lock-frontend":                                                    false,
	}

	for output, want := range tests {
		if got := dpkg.LockBusy(output); got != want {
			t.Errorf("LockBusy(%q) = %v; want %v", output, got, want)
		}
	}
}

func TestSelectChoosesByNameAndArchitecture(t *testing.T) {
	t.Parallel()

	const amd64 = "amd64"

	record := func(name, architecture, state string) dpkg.Package {
		return dpkg.Package{
			Name: name, Version: "1", Architecture: architecture, MultiArch: "", Want: "install", Flag: "ok",
			State: state, Depends: "", PreDepends: "", Conffiles: nil, InstalledSize: 0,
		}
	}

	packages := []dpkg.Package{
		record("libc6", amd64, dpkg.Installed),
		record("libc6", "i386", dpkg.Installed),
		record("linux-image-6.12.9-amd64", amd64, dpkg.Installed),
		record("linux-image-6.12.8-amd64", amd64, dpkg.ConfigFiles),
		record("gone", amd64, dpkg.NotInstalled),
	}

	ids := func(chosen []dpkg.Package) string {
		words := make([]string, 0, len(chosen))
		for _, pkg := range chosen {
			words = append(words, pkg.Name+":"+pkg.Architecture)
		}

		return strings.Join(words, " ")
	}

	tests := []struct {
		names     []string
		want      string
		unmatched []int
	}{
		{
			names: nil, unmatched: nil,
			want: "libc6:amd64 libc6:i386 linux-image-6.12.9-amd64:amd64 linux-image-6.12.8-amd64:amd64",
		},
		{names: []string{"libc6:i386"}, want: "libc6:i386", unmatched: nil},
		{names: []string{"linux-image-*", "gone", "libc6:arm64"}, want: "linux-image-6.12.9-amd64:amd64 " +
			"linux-image-6.12.8-amd64:amd64", unmatched: []int{1, 2}},
	}

	for _, test := range tests {
		chosen, unmatched, err := dpkg.Select(packages, test.names)
		if err != nil || ids(chosen) != test.want || !slices.Equal(unmatched, test.unmatched) {
			t.Errorf("Select(%q) = %q, %v, %v; want %q, %v", test.names, ids(chosen), unmatched, err, test.want,
				test.unmatched)
		}
	}

	_, _, err := dpkg.Select(packages, []string{"libc6["})
	if err == nil {
		t.Error("Select() of a malformed pattern succeeded")
	}
}

func TestNativeArchitectureIsThatOfDpkg(t *testing.T) {
	t.Parallel()

	packages, err := dpkg.ReadStatus(strings.NewReader("Package: libc6\nStatus: install ok installed\n" +
		"Architecture: i386\n\nPackage: dpkg\nStatus: install ok installed\nArchitecture: arm64\n"))
	if err != nil {
		t.Fatal(err)
	}

	if native := dpkg.NativeArchitecture(packages); native != "arm64" {
		t.Errorf("NativeArchitecture() = %q; want that of dpkg", native)
	}

	if native := dpkg.NativeArchitecture(packages[:1]); native != "" {
		t.Errorf("NativeArchitecture() without dpkg = %q", native)
	}
}

// dpkg ends the name of an option at the first character that is not a letter, a digit or a dash, and skips an "=" and
// the blanks after it: a tab separates the value as a space does, and the value may hold an "=".
func TestExcludedReadsOptionsAsDpkg(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/dpkg/dpkg.cfg", "path-exclude\t/usr/share/man/*\npath-exclude = /usr/share/doc/*\n"+
		"path-include /usr/share/doc/a=b\npath-excluded=/usr/games/*\n")

	excluded, err := dpkg.Excluded(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]bool{
		"/usr/share/man/man1/ls.1.gz": true,
		"/usr/share/doc/sl":           true,
		"/usr/share/doc/a=b":          false,
		"/usr/games/sl":               false,
	} {
		if got := excluded(name); got != want {
			t.Errorf("excluded(%q) = %v; want %v", name, got, want)
		}
	}
}

// A package built by hand, with "find . -type f -exec md5sum", records its checksums as "./opt/tool/run". dpkg skips
// the "./", and dpkg --verify checks the file.
func TestChecksumsOfPathsThatBeginWithADot(t *testing.T) {
	t.Parallel()

	const name = "/opt/tool/run"

	dir := t.TempDir()
	vdbtest.File(t, dir, name, "tool\n")
	dpkgtest.Install(t, dir, dpkgtest.New("tool", "1.0"), name)

	const sum = "0123456789abcdef0123456789abcdef"

	vdbtest.File(t, dir, dpkg.DatabaseDir+"/info/tool.md5sums", sum+"  ./opt/tool/run\n")

	database, err := dpkg.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	packages, err := database.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	sums, err := database.Checksums(packages[0])
	if err != nil || sums[name] != sum {
		t.Errorf("Checksums() = %v, %v; want that of %s", sums, err, name)
	}
}
