package distro_test

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	portageConfig = "/etc/portage"
	glusConfig    = "/etc/glus"
	debian        = `PRETTY_NAME="Debian GNU/Linux 13 (trixie)"
NAME="Debian GNU/Linux"
VERSION_ID="13"
VERSION="13 (trixie)"
VERSION_CODENAME=trixie
DEBIAN_VERSION_FULL=13.2
ID=debian
`
	ubuntu = `PRETTY_NAME="Ubuntu 24.04.3 LTS"
NAME="Ubuntu"
VERSION_ID="24.04"
VERSION="24.04.3 LTS (Noble Numbat)"
VERSION_CODENAME=noble
ID=ubuntu
ID_LIKE=debian
UBUNTU_CODENAME=noble
`
	gentoo = `NAME=Gentoo
ID=gentoo
PRETTY_NAME="Gentoo Linux"
VERSION_ID="2.18"
`
	mint = `NAME="Linux Mint"
ID=linuxmint
ID_LIKE="ubuntu debian"
VERSION_ID="22.2"
`
)

func TestParseTellsTheFamily(t *testing.T) {
	t.Parallel()

	tests := []struct {
		content string
		id      string
		version string
		family  distro.Family
	}{
		{content: debian, id: "debian", version: "13", family: distro.Debian},
		{content: ubuntu, id: "ubuntu", version: "24.04", family: distro.Debian},
		{content: gentoo, id: "gentoo", version: "2.18", family: distro.Gentoo},
		{content: mint, id: "linuxmint", version: "22.2", family: distro.Debian},
		{content: "ID=arch\n", id: "arch", version: "", family: distro.Unknown},
	}

	for _, test := range tests {
		release := distro.Parse(test.content)
		if release.ID != test.id || release.VersionID != test.version || release.Family != test.family {
			t.Errorf("Parse(%q) = %+v; want %s %s of family %s", test.content, release, test.id, test.version,
				test.family)
		}
	}
}

func TestParseReadsTheValuesAsAShellDoes(t *testing.T) {
	t.Parallel()

	release := distro.Parse("# comment\nPRETTY_NAME='It\\'s'\n" +
		"VERSION_CODENAME=\"a \\\"b\\\" \\\\c\"\nID_LIKE=\"ubuntu debian\"\n")

	if release.PrettyName != `It\'s` || release.Codename != `a "b" \c` ||
		!slices.Equal(release.Like, []string{"ubuntu", "debian"}) {
		t.Fatalf("Parse() = %+v", release)
	}

	if !release.Is("debian") || release.Is("gentoo") {
		t.Fatalf("Is() of %+v is wrong", release)
	}
}

func TestDetectReadsTheTree(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/usr/lib/os-release", ubuntu)

	release := distro.Detect(vdbtest.Root(t, dir))
	if release.Codename != "noble" || release.Family != distro.Debian || release.ConfigDir() != glusConfig {
		t.Fatalf("Detect() = %+v, config in %s", release, release.ConfigDir())
	}

	// /etc/os-release comes first.
	vdbtest.File(t, dir, "/etc/os-release", gentoo)

	release = distro.Detect(vdbtest.Root(t, dir))
	if release.Family != distro.Gentoo || release.ConfigDir() != portageConfig {
		t.Fatalf("Detect() = %+v, config in %s", release, release.ConfigDir())
	}
}

func TestDetectFallsBackOnThePackageDatabase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		family distro.Family
	}{
		{name: "/var/db/pkg/app-misc/foo-1/CONTENTS", config: portageConfig, family: distro.Gentoo},
		{name: "/var/lib/dpkg/status", config: glusConfig, family: distro.Debian},
		{name: "/etc/hostname", config: portageConfig, family: distro.Unknown},
	}

	for _, test := range tests {
		dir := t.TempDir()
		vdbtest.File(t, dir, test.name, "")

		release := distro.Detect(vdbtest.Root(t, dir))
		if release.Family != test.family || release.ConfigDir() != test.config {
			t.Errorf("Detect() of a tree with %s = %+v; want family %s", test.name, release, test.family)
		}
	}
}

func TestContainer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	if distro.Container(vdbtest.Root(t, dir)) {
		t.Fatal("Container() of an empty tree = true")
	}

	// A root caches the directories it resolved: a new one sees the mark.
	vdbtest.File(t, dir, "/run/systemd/container", "lxc\n")

	if !distro.Container(vdbtest.Root(t, dir)) {
		t.Fatal("Container() of a tree marked by systemd = false")
	}
}

func TestReadSupport(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/usr/share/distro-info/ubuntu.csv",
		"version,codename,series,created,release,eol,eol-server,eol-esm,eol-legacy\n"+
			"4.10,Warty Warthog,warty,2004-03-05,2004-10-20,2006-04-30\n"+
			"18.04 LTS,Bionic Beaver,bionic,2017-10-19,2018-04-26,2023-05-31,2023-05-31,2028-04-26,2033-04-28\n")
	vdbtest.File(t, dir, "/usr/share/distro-info/debian.csv",
		"version,codename,series,created,release,eol,eol-lts,eol-elts\n"+
			"13,Trixie,trixie,2023-06-10,2025-08-09,2028-08-09,2030-06-30,2035-06-30\n,Sid,sid,1993-08-16\n")

	root := vdbtest.Root(t, dir)
	date := func(text string) time.Time {
		parsed, err := time.Parse(time.DateOnly, text)
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	tests := []struct {
		want    distro.Support
		release distro.Release
	}{
		{
			release: distro.Parse("ID=ubuntu\nVERSION_CODENAME=bionic\n"),
			want:    distro.Support{Ends: date("2023-05-31"), Extended: date("2028-04-26")},
		},
		{
			release: distro.Parse("ID=debian\nVERSION_CODENAME=trixie\n"),
			want:    distro.Support{Ends: date("2030-06-30"), Extended: date("2035-06-30")},
		},
		{
			release: distro.Parse("ID=debian\nVERSION_CODENAME=sid\n"),
			want:    distro.Support{Ends: time.Time{}, Extended: time.Time{}},
		},
	}

	for _, test := range tests {
		got, err := distro.ReadSupport(root, test.release)
		if err != nil || !got.Ends.Equal(test.want.Ends) || !got.Extended.Equal(test.want.Extended) {
			t.Errorf("ReadSupport(%s) = %+v, %v; want %+v", test.release.Codename, got, err, test.want)
		}
	}

	_, err := distro.ReadSupport(root, distro.Parse("ID=ubuntu\nVERSION_CODENAME=noble\n"))
	if !errors.Is(err, distro.ErrUnknownRelease) {
		t.Errorf("ReadSupport() of a release that is not listed = %v; want %v", err, distro.ErrUnknownRelease)
	}

	_, err = distro.ReadSupport(root, distro.Parse("ID=linuxmint\nVERSION_CODENAME=wilma\n"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadSupport() without data = %v; want %v", err, fs.ErrNotExist)
	}
}

func TestMatchesTellsTheDistributionOrItsFamily(t *testing.T) {
	t.Parallel()

	names := []string{distro.Parse(mint).ID, distro.Parse(ubuntu).ID, distro.Parse(debian).ID, distro.Parse(gentoo).ID}
	// elementary OS names Ubuntu alone, which derives from Debian.
	elementary := distro.Parse("ID=elementary\nID_LIKE=ubuntu\n")
	unnamed := func(family distro.Family) distro.Release {
		return distro.Release{ID: "", VersionID: "", Codename: "", PrettyName: "", Like: nil, Family: family}
	}

	tests := []struct {
		matches []string
		release distro.Release
	}{
		{release: distro.Parse(mint), matches: names[:3]},
		{release: elementary, matches: names[1:3]},
		{release: distro.Parse(gentoo), matches: names[3:]},
		{release: unnamed(distro.Debian), matches: names[2:3]},
		{release: unnamed(distro.Unknown), matches: names[3:]},
	}

	for _, test := range tests {
		for _, name := range names {
			if test.release.Matches(name) != slices.Contains(test.matches, name) {
				t.Errorf("%+v.Matches(%q) = %t", test.release, name, !slices.Contains(test.matches, name))
			}
		}
	}
}
