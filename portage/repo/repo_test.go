package repo_test

import (
	"crypto/md5" //nolint:gosec // The cache identifies ebuilds by MD5.
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	overlay         = "overlay"
	overlayLocation = "/var/db/repos/overlay"
	foo             = "app-misc/foo"
	portdirKey      = "PORTDIR"
)

func names(repos []*repo.Repo) []string {
	list := make([]string, 0, len(repos))
	for _, item := range repos {
		list = append(list, item.Name)
	}

	return list
}

func TestLocationIncludesUnmountedRepositories(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/portage/repos.conf/unmounted.conf", "[remote]\nlocation = /not-mounted\n")
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.File(overlayLocation+"/metadata/layout.conf", "repo-name = renamed\n")

	for name, want := range map[string]string{
		portagetest.Main: portagetest.MainLocation, "remote": "/not-mounted",
		"renamed": overlayLocation, overlay: "", "absent": "",
	} {
		got, err := repo.Location(tree.Root(), nil, name)
		if err != nil || got != want {
			t.Errorf("Location(%q) = %q, %v; want %q", name, got, err, want)
		}
	}

	tree.File("/legacy/profiles/repo_name", portagetest.Main+"\n")
	vdbtest.Link(t, tree.Dir, "/linked", "/legacy")

	got, err := repo.Location(tree.Root(), map[string]string{portdirKey: "/linked"}, portagetest.Main)
	if err != nil || got != "/legacy" {
		t.Fatalf("legacy location = %q, %v", got, err)
	}
}

func TestLoadOrdersByPriority(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	// This one inherits from the main repository because its layout.conf names no masters.
	tree.File("/var/db/repos/third/profiles/repo_name", "third\n")
	tree.File("/etc/portage/repos.conf/third.conf", "[third]\nlocation = /var/db/repos/third\npriority = 50\n")
	// Configured before the overlay with the same priority, but its name sorts first: the overlay wins.
	tree.File("/var/db/repos/aaa/profiles/repo_name", "aaa\n")
	tree.File("/etc/portage/repos.conf/aa.conf", "[aaa]\nlocation = /var/db/repos/aaa\n")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := names(set.Repos()), []string{"third", overlay, "aaa", portagetest.Main}; !slices.Equal(got, want) {
		t.Fatalf("repositories %v; want %v", got, want)
	}

	if set.Main != portagetest.Main {
		t.Errorf("main repository %q; want %q", set.Main, portagetest.Main)
	}

	third := set.Get("third")
	if third == nil || !slices.Equal(third.Masters, []string{portagetest.Main}) || third.Priority != 50 {
		t.Errorf("third = %+v; want priority 50 inheriting from the main repository", third)
	}
}

func TestLayoutConfRenamesTheRepository(t *testing.T) {
	t.Parallel()

	// A second copy of the overlay keeps its profiles/repo_name; the repo-name of its layout.conf tells them
	// apart, as Portage lets layout.conf override the name.
	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.File("/var/db/repos/copy/profiles/repo_name", overlay+"\n")
	tree.File("/var/db/repos/copy/metadata/layout.conf", "masters = gentoo\nrepo-name = mine\n")
	tree.File("/etc/portage/repos.conf/mine.conf", "[mine]\nlocation = /var/db/repos/copy\n")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	mine, original := set.Get("mine"), set.Get(overlay)
	if mine == nil || mine.Location != "/var/db/repos/copy" || original == nil ||
		original.Location != overlayLocation {
		t.Errorf("repositories %v; want mine at /var/db/repos/copy besides %s", names(set.Repos()), overlay)
	}
}

func TestReposConfMayBeALinkToADirectory(t *testing.T) {
	t.Parallel()

	// As Portage's _recursive_file_list, the files of its subdirectories count, through links too, but not hidden
	// files or editor backups.
	tree := portagetest.New(t)
	tree.File("/var/db/repos/copy/profiles/repo_name", "mine\n")
	tree.File("/var/db/repos/extra/profiles/repo_name", "extra\n")
	tree.File("/var/db/repos/ignored/profiles/repo_name", "ignored\n")
	tree.File("/srv/repos/mine.conf", "[mine]\nlocation = /var/db/repos/copy\n")
	tree.File("/srv/repos/mine.conf~", "[ignored]\nlocation = /var/db/repos/ignored\n")
	tree.File("/srv/repos/.hidden/ignored.conf", "[ignored]\nlocation = /var/db/repos/ignored\n")
	tree.File("/srv/other/extra.conf", "[extra]\nlocation = /var/db/repos/extra\n")
	vdbtest.Link(t, tree.Dir, "/etc/portage/repos.conf", "/srv/repos")
	vdbtest.Link(t, tree.Dir, "/srv/repos/sub", "../other")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	mine, extra := set.Get("mine"), set.Get("extra")
	if mine == nil || mine.Location != "/var/db/repos/copy" || extra == nil || set.Get("ignored") != nil {
		t.Errorf("repositories %v; want mine and extra from the linked repos.conf alone", names(set.Repos()))
	}
}

func TestLoadLegacyAndEmpty(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/opt/legacy/profiles/repo_name", "legacy\n")

	tree.File("/opt/later/profiles/repo_name", "later\n")

	set, err := repo.Load(tree.Root(), map[string]string{"PORTDIR_OVERLAY": "/opt/legacy /opt/later /missing"})
	if err != nil {
		t.Fatal(err)
	}

	// Each overlay of PORTDIR_OVERLAY wins over the ones before it, whatever their names.
	if got, want := names(set.Repos()), []string{"later", "legacy", portagetest.Main}; !slices.Equal(got, want) {
		t.Errorf("repositories %v; want %v", got, want)
	}

	empty := portagetest.New(t)
	empty.File("/usr/share/portage/config/repos.conf", "# nothing\n")

	_, err = repo.Load(empty.Root(), nil)
	if !errors.Is(err, repo.ErrNoRepositories) {
		t.Errorf("Load without repositories: %v; want ErrNoRepositories", err)
	}
}

func TestPORTDIRMovesTheMainRepository(t *testing.T) {
	t.Parallel()

	// repos.conf, as eselect repository writes it, puts the main repository where it is not; PORTDIR of make.conf,
	// where it is, wins in Portage.
	tree := portagetest.New(t)
	tree.File("/etc/portage/repos.conf/eselect-repo.conf", "[gentoo]\nlocation = /var/db/repos/missing\n")

	set, err := repo.Load(tree.Root(), map[string]string{portdirKey: portagetest.MainLocation})
	if err != nil {
		t.Fatal(err)
	}

	main := set.Get(portagetest.Main)
	if set.Main != portagetest.Main || main == nil || main.Location != portagetest.MainLocation ||
		len(set.Repos()) != 1 {
		t.Errorf("main repository %q, %+v of %v; want %s at %s", set.Main, main, names(set.Repos()),
			portagetest.Main, portagetest.MainLocation)
	}

	// A PORTDIR that gives no name is the main repository too.
	tree.File("/srv/tree/metadata/layout.conf", "masters =\n")

	set, err = repo.Load(tree.Root(), map[string]string{portdirKey: "/srv/tree"})
	if err != nil {
		t.Fatal(err)
	}

	if main = set.Get(portagetest.Main); set.Main != portagetest.Main || main == nil || main.Location != "/srv/tree" {
		t.Errorf("main repository %q, %+v; want %s at /srv/tree", set.Main, main, portagetest.Main)
	}
}

func TestEbuildsReadTheMetadataCaches(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Ebuild(portagetest.Main, foo+"-1", map[string]string{
		"SLOT": "1/1.0", "KEYWORDS": "amd64 ~x86", "IUSE": "+ssl -doc static",
	})
	tree.Ebuild(portagetest.Main, foo+"-2", map[string]string{"_md5_": portagetest.StaleDigest, "EAPI": ""})
	tree.Ebuild(portagetest.Main, foo+"-3", nil)
	tree.Ebuild(overlay, foo+"-1", nil)
	// The overlay has no md5-cache: Portage keeps its metadata below /var/cache/edb/dep.
	tree.File("/var/cache/edb/dep"+overlayLocation+"/app-misc/foo-1", "SLOT=2\nKEYWORDS=~amd64\n_md5_="+
		md5Of(t, tree, overlayLocation+"/app-misc/foo/foo-1.ebuild")+"\n")
	tree.File("/var/db/repos/gentoo/app-misc/foo/metadata.xml", "")
	tree.File("/var/db/repos/gentoo/app-misc/foo/foo-bar-1.ebuild", "")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	ebuilds, errs := set.Ebuilds(foo)
	if len(errs) != 1 || !errors.Is(errs[0], repo.ErrNoMetadata) {
		t.Fatalf("errors %v; want one for the ebuild without metadata", errs)
	}

	checkEbuilds(t, ebuilds)

	if _, errs = set.Ebuilds("not-a-cp"); len(errs) != 1 {
		t.Errorf("Ebuilds(invalid) errors %v; want one", errs)
	}
}

func checkEbuilds(t *testing.T, ebuilds []repo.Ebuild) {
	t.Helper()

	got := map[string]repo.Ebuild{}
	for _, ebuild := range ebuilds {
		got[ebuild.CPV.VR()+"::"+ebuild.Repo.Name] = ebuild
	}

	if len(got) != 3 {
		t.Fatalf("ebuilds %v; want 1 and 2 of the main repository and 1 of the overlay", got)
	}

	if first := got["1::gentoo"]; first.Slot.Main != "1" || first.Slot.Sub != "1.0" || first.Stale ||
		!slices.Equal(first.Keywords, []string{"amd64", "~x86"}) || first.EAPI != "8" {
		t.Errorf("foo-1::gentoo = %+v", first)
	}

	if first := got["1::gentoo"]; !slices.Equal(first.IUSE, []string{"ssl", "doc", "static"}) ||
		!slices.Equal(first.IUSEDefaults, []string{"+ssl", "-doc"}) {
		t.Errorf("foo-1::gentoo IUSE %v, defaults %v; want ssl doc static, and +ssl -doc", first.IUSE,
			first.IUSEDefaults)
	}

	if second := got["2::gentoo"]; !second.Stale || second.EAPI != "0" {
		t.Errorf("foo-2::gentoo = %+v; want a stale entry of EAPI 0", second)
	}

	if other := got["1::overlay"]; other.Slot.Main != "2" || other.Stale {
		t.Errorf("foo-1::overlay = %+v; want Portage's cache entry", other)
	}
}

func md5Of(t *testing.T, tree *portagetest.Tree, name string) string {
	t.Helper()

	content, err := tree.Root().ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	sum := md5.Sum(content) //nolint:gosec // The cache identifies ebuilds by MD5.

	return hex.EncodeToString(sum[:])
}

// TestPackagesListsTheNamedCategories holds Packages to the categories that the profiles/categories of any
// repository or /etc/portage/categories names, as Portage reads them: a directory of another name is not a category.
func TestPackagesListsTheNamedCategories(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.File(portagetest.MainLocation+"/profiles/categories", "# Categories.\napp-misc\n")
	tree.File(overlayLocation+"/profiles/categories", "dev-libs\n")
	tree.File("/etc/portage/categories", "local-apps\n")
	tree.Ebuild(overlay, "local-apps/tool-1", nil)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", nil)
	tree.Ebuild(overlay, "app-misc/bar-1", nil)
	tree.Ebuild(overlay, "dev-libs/baz-1", nil)
	tree.Ebuild(portagetest.Main, "dev-libs/baz-2", nil)
	tree.Ebuild(portagetest.Main, "unnamed/qux-1", nil)
	// A copy that someone keeps, whose name no package can have.
	tree.File(overlayLocation+"/app-misc/bar.old/bar-1.ebuild", "")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"app-misc/bar", "app-misc/foo", "dev-libs/baz", "local-apps/tool"}

	got, err := set.Packages()
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("packages %q, %v; want %q", got, err, want)
	}
}

// TestCodeReadsTheEbuildAndItsEclasses holds Code to the code that decides the metadata of an ebuild: the ebuild and
// the eclasses it inherits, with those that they inherit, from its repository and from its masters, without the
// lines that are comments. An eclass that is nowhere leaves the code incomplete.
func TestCodeReadsTheEbuildAndItsEclasses(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Ebuild(overlay, foo+"-1", nil)
	tree.File(overlayLocation+"/app-misc/foo/foo-1.ebuild", "EAPI=8\n# note\ninherit one \\\n\ttwo\n")
	tree.File(overlayLocation+"/eclass/one.eclass", "[[ ${EAPI} ]] && inherit three\nIUSE=\"a\"\n")
	tree.File(portagetest.MainLocation+"/eclass/two.eclass", "IUSE=\"b\"\n")
	tree.File(portagetest.MainLocation+"/eclass/three.eclass", "\t# c\nIUSE=\"d\"\n")

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	_, errs := set.Ebuilds(foo)
	if len(errs) != 1 || !errors.Is(errs[0], repo.ErrNoMetadata) {
		t.Fatalf("errors %v; want one of an ebuild without metadata", errs)
	}

	unread, is := errors.AsType[*repo.EbuildError](errs[0])
	if !is || unread.Error() != "app-misc/foo-1::overlay: "+repo.ErrNoMetadata.Error() {
		t.Fatalf("error %v; want that of app-misc/foo-1::overlay", errs[0])
	}

	// The files come by path: the eclasses of the main repository, then the ebuild and the eclass of the overlay.
	want := []string{
		"IUSE=\"d\"\n", "IUSE=\"b\"\n", "EAPI=8\ninherit one \\\n\ttwo\n",
		"[[ ${EAPI} ]] && inherit three\nIUSE=\"a\"\n",
	}
	if code, whole := set.Code([]*repo.EbuildError{unread}); !whole || !slices.Equal(code, want) {
		t.Errorf("code %q, whole %v; want %q, whole", code, whole, want)
	}

	tree.File(portagetest.MainLocation+"/eclass/three.eclass", "inherit four\n")

	if _, whole := set.Code([]*repo.EbuildError{unread}); whole {
		t.Error("the code is whole, though no repository holds the eclass four")
	}
}

// TestADirectoryThatCannotBeReadIsNotEmpty has the directory of a package, and that of a category, that cannot be
// listed, as one of a network file system that fails halfway; here each is a link to itself. Ebuilds and Packages
// tell it, as whoever takes the ebuilds for gone deletes the configuration that names them. A directory that is not
// there is no error.
func TestADirectoryThatCannotBeReadIsNotEmpty(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\ndev-libs\ndev-lang\n")
	tree.Ebuild(portagetest.Main, "dev-lang/bar-1", nil)

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, errs := set.Ebuilds(foo); len(errs) != 0 {
		t.Errorf("errors %v of a package that is not there; want none", errs)
	}

	_, err = set.Packages()
	if err != nil {
		t.Errorf("Packages: %v; want no error of a category without a directory", err)
	}

	vdbtest.Link(t, tree.Dir, portagetest.MainLocation+"/dev-lang/foo", "foo")

	if ebuilds, errs := set.Ebuilds("dev-lang/foo"); len(errs) != 1 {
		t.Errorf("Ebuilds = %v, %v; want the error of the directory", ebuilds, errs)
	}

	vdbtest.Link(t, tree.Dir, portagetest.MainLocation+"/dev-libs", "dev-libs")

	packages, err := set.Packages()
	if err == nil {
		t.Errorf("Packages = %v; want the error of the category", packages)
	}
}

// TestLoadTakesTheRepositoriesOfPortage holds Load to the repositories that Portage has with the same repos.conf: one
// whose section has another name than it gives itself is left out, unless the name is an alias, the masters of
// repos.conf win over those of layout.conf, and a name has a hyphen for each character that it cannot hold.
func TestLoadTakesTheRepositoriesOfPortage(t *testing.T) {
	t.Parallel()

	const (
		other     = "other"
		layout    = "masters = gentoo\n"
		otherConf = "[other]\nlocation = " + overlayLocation + "\n"
	)

	for name, test := range map[string]struct {
		repoName, layout, conf, want string
	}{
		"another name":    {repoName: overlay, layout: layout, conf: otherConf, want: ""},
		"an alias":        {repoName: overlay, layout: layout + "aliases = other\n", conf: otherConf, want: overlay},
		"alias in conf":   {repoName: overlay, layout: layout, conf: otherConf + "aliases = other\n", want: overlay},
		"masters in conf": {repoName: other, layout: layout, conf: otherConf + "masters = third\n", want: other},
		"alias of all": {
			repoName: overlay, layout: layout, conf: "[DEFAULT]\naliases = other\n" + otherConf, want: overlay,
		},
		"masters of all": {
			repoName: other, layout: layout, conf: "[DEFAULT]\nmasters = third\n" + otherConf, want: other,
		},
		"key in capitals": {
			repoName: other, layout: layout, conf: "[other]\nLocation = " + overlayLocation, want: other,
		},
		"invalid name": {
			repoName: "an.other", layout: layout, conf: "[an-other]\nlocation = " + overlayLocation, want: "an-other",
		},
	} {
		tree := portagetest.New(t)
		tree.File(overlayLocation+"/profiles/repo_name", test.repoName+"\n")
		tree.File(overlayLocation+"/metadata/layout.conf", test.layout)
		tree.File("/etc/portage/repos.conf/other.conf", test.conf)

		set, err := repo.Load(tree.Root(), nil)
		if err != nil {
			t.Fatal(err)
		}

		want := []string{test.want, portagetest.Main}
		if test.want == "" {
			want = want[1:]
		}

		if got := names(set.Repos()); !slices.Equal(got, want) {
			t.Errorf("%s: repositories %q; want %q", name, got, want)
		}

		if !strings.HasPrefix(name, "masters") {
			continue
		}

		item := set.Get(other)
		if item == nil {
			t.Fatalf("%s: no repository %s", name, other)
		}

		if !slices.Equal(item.Masters, []string{"third"}) {
			t.Errorf("%s: masters %q; want third", name, item.Masters)
		}
	}
}
