package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	overlay         = "overlay"
	overlayLocation = "/var/db/repos/overlay"
	makeConf        = "/etc/portage/make.conf"
	baseProfile     = "/var/db/repos/gentoo/profiles/base"
	stableKeywords  = "amd64 x86"
	testingKeywords = "~amd64 ~x86"
	keywordsVar     = "KEYWORDS"
	licenseVar      = "LICENSE"
	mitLicense      = "MIT"
	eula            = "EULA"
	vim             = "app-editors/vim"
	git             = "dev-vcs/git"
	goAtom          = ">=dev-lang/go-1.25"
)

func load(t *testing.T, tree *portagetest.Tree) *config.Config {
	t.Helper()

	cfg, err := config.Load(tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	return cfg
}

// masks words the masks of the ebuild cpv::repo as "kind detail; kind detail", empty when it is visible.
func masks(t *testing.T, cfg *config.Config, cpv, repoName string) string {
	t.Helper()

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		t.Fatal(err)
	}

	ebuilds, errs := cfg.Repos().Ebuilds(parsed.CP())
	if len(errs) > 0 {
		t.Fatal(errs)
	}

	for _, ebuild := range ebuilds {
		if ebuild.CPV == parsed && ebuild.Repo.Name == repoName {
			found := cfg.EbuildMasks(ebuild)

			words := make([]string, 0, len(found))
			for _, mask := range found {
				words = append(words, mask.String())
			}

			return strings.Join(words, "; ")
		}
	}

	t.Fatalf("no ebuild %s::%s", cpv, repoName)

	return ""
}

func TestVarsFollowShellSyntax(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(makeConf, `# comment
export FEATURES="a b" # trailing comment
QUOTED='single $ARCH'
EXPANDED="arch=${ARCH} $FEATURES \"q\" \$x"
JOINED=one"two"'three'
ESCAPED=a\ b\$c\\
HASH=a#b
CONTINUED="line \
next"
SPACED = "x y"
TABBED	=	z
source extra.conf
`)
	tree.File("/etc/portage/extra.conf", "SOURCED=yes\n")

	vars := load(t, tree).Vars
	want := map[string]string{
		featuresKey: "a b", "QUOTED": "single amd64", "EXPANDED": `arch=amd64 a b "q" $x`,
		"JOINED": "onetwothree", "CONTINUED": "line next", "SOURCED": "yes", "ARCH": "amd64",
		"ESCAPED": `a b$c\`, "HASH": "a", "SPACED": "x y", "TABBED": "z",
	}

	for name, value := range want {
		if vars[name] != value {
			t.Errorf("%s = %q; want %q", name, vars[name], value)
		}
	}
}

func TestConfigProtectStacksFromProfileEnv(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/profile.env", "export CONFIG_PROTECT='/usr/lib64/app/apprc /opt/dropped'\n"+
		"export CONFIG_PROTECT_MASK='/etc/sandbox.d'\n")
	tree.File("/usr/share/portage/config/make.globals", "CONFIG_PROTECT=\"/etc\"\nCONFIG_PROTECT_MASK=\"/etc/env.d\"\n")
	tree.File(baseProfile+"/make.defaults", "CONFIG_PROTECT=\"/usr/share/config\"\n")
	tree.File(makeConf, "CONFIG_PROTECT=\"-/opt/dropped /var/bind\"\nCONFIG_PROTECT_MASK=\"-* /etc/gconf\"\n")

	cfg := load(t, tree)

	protect := []string{"/usr/lib64/app/apprc", "/etc", "/usr/share/config", "/var/bind"}
	if !slices.Equal(cfg.ConfigProtect(), protect) {
		t.Errorf("ConfigProtect() = %q; want %q", cfg.ConfigProtect(), protect)
	}

	if !slices.Equal(cfg.ConfigProtectMask(), []string{"/etc/gconf"}) {
		t.Errorf("ConfigProtectMask() = %q; want /etc/gconf alone", cfg.ConfigProtectMask())
	}
}

func TestMakeConfDirectory(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(makeConf+"/20-late.conf", "B=\"${A}2\"\nACCEPT_KEYWORDS=\"~amd64\"\n")
	tree.File(makeConf+"/10-early.conf", "A=1\nB=x\n")
	tree.File(makeConf+"/.hidden", "B=hidden\n")
	tree.File(makeConf+"/30-backup.conf~", "B=backup\n")

	cfg := load(t, tree)
	if cfg.Vars["B"] != "12" {
		t.Errorf("B = %q; want the files read in name order without hidden ones and backups", cfg.Vars["B"])
	}

	if got := cfg.AcceptKeywords(); !slices.Equal(got, []string{"amd64", "~amd64"}) {
		t.Errorf("ACCEPT_KEYWORDS %v; want amd64 ~amd64", got)
	}
}

func TestVarsRejectBrokenFiles(t *testing.T) {
	t.Parallel()

	for _, content := range []string{
		"A=\"open\n", "A='open\n", "not an assignment\n", "source self.conf\n", "source\nA=1\n",
	} {
		tree := portagetest.New(t)
		tree.File(makeConf, content)
		tree.File("/etc/portage/self.conf", "source self.conf\n")

		_, err := config.Load(tree.Root())
		if !errors.Is(err, config.ErrSyntax) {
			t.Errorf("Load(%q): %v; want ErrSyntax", content, err)
		}

		_, err = config.Vars(tree.Root())
		if !errors.Is(err, config.ErrSyntax) {
			t.Errorf("Vars(%q): %v; want ErrSyntax", content, err)
		}
	}
}

func TestVarsNeedNoProfile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/usr/share/portage/config/make.globals",
		"DISTDIR=\"/var/cache/distfiles\"\nPKGDIR=\"/var/cache/binpkgs\"\n")
	vdbtest.File(t, dir, makeConf, "PORTDIR=\"/usr/portage\"\nDISTDIR=\"${PORTDIR}/distfiles\"\n")

	root := vdbtest.Root(t, dir)

	vars, err := config.Vars(root)
	if err != nil {
		t.Fatal(err)
	}

	if vars["DISTDIR"] != "/usr/portage/distfiles" || vars[pkgdirKey] != "/var/cache/binpkgs" {
		t.Errorf("DISTDIR %q, PKGDIR %q; want make.conf over make.globals", vars["DISTDIR"], vars[pkgdirKey])
	}
}

func TestProfileStack(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.File(overlayLocation+"/metadata/layout.conf", "masters = gentoo\nprofile-formats = portage-2\n")
	tree.File(overlayLocation+"/profiles/mine/parent", "gentoo:default/linux/amd64\n")
	tree.File(overlayLocation+"/profiles/mine/make.defaults", "ACCEPT_KEYWORDS=\"-${ARCH} ~${ARCH}\"\n")
	tree.File("/etc/portage/profile/make.defaults", "")
	tree.File(makeConf, "ACCEPT_KEYWORDS=\"x86\"\n")

	tree.SetProfile(overlayLocation + "/profiles/mine")

	cfg := load(t, tree)
	want := []string{
		baseProfile, "/var/db/repos/gentoo/profiles/default/linux/amd64", overlayLocation + "/profiles/mine",
		"/etc/portage/profile",
	}

	if got := cfg.ProfileDirs(); !slices.Equal(got, want) {
		t.Errorf("profile %v; want %v", got, want)
	}

	if got := cfg.AcceptKeywords(); !slices.Equal(got, []string{"~amd64", "x86"}) {
		t.Errorf("ACCEPT_KEYWORDS %v; want the incremental result ~amd64 x86", got)
	}
}

func TestProfileOfOldSystems(t *testing.T) {
	t.Parallel()

	// Portage still reads /etc/make.profile when /etc/portage/make.profile is no directory: missing, or pointing to
	// one that is gone.
	for name, link := range map[string]string{"missing": "", "broken": "../../var/db/repos/gone"} {
		tree := portagetest.New(t)

		err := os.Remove(filepath.Join(tree.Dir, "etc", "portage", "make.profile"))
		if err != nil {
			t.Fatal(err)
		}

		if link != "" {
			vdbtest.Link(t, tree.Dir, "/etc/portage/make.profile", link)
		}

		vdbtest.Link(t, tree.Dir, "/etc/make.profile", "../var/db/repos/gentoo/profiles/"+portagetest.Profile)

		cfg := load(t, tree)
		if got := cfg.ProfileDirs(); len(got) == 0 ||
			got[len(got)-1] != "/var/db/repos/gentoo/profiles/"+portagetest.Profile {
			t.Errorf("%s: profile %v; want the one of /etc/make.profile last", name, got)
		}
	}
}

func TestDirsNameATreeThatIsNotThere(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Repo("remote", "/srv/nfs/overlay", portagetest.Main)
	tree.File(makeConf, "PORTDIR_OVERLAY=\"/usr/local/portage relative\"\n")
	vdbtest.Link(t, tree.Dir, "/etc/make.profile", "/var/db/repos/old/profiles/default")

	// The main repository and an overlay are gone, as below a mount point of NFS that is not mounted: Load fails,
	// and repos.conf and the link of the profile still name them.
	for _, gone := range []string{portagetest.MainLocation, "/srv/nfs/overlay"} {
		err := os.RemoveAll(filepath.Join(tree.Dir, filepath.FromSlash(gone)))
		if err != nil {
			t.Fatal(err)
		}
	}

	_, err := config.Load(tree.Root())
	if !errors.Is(err, config.ErrProfile) {
		t.Errorf("Load without the main repository: %v; want ErrProfile", err)
	}

	got := config.Dirs(tree.Root())
	want := []string{
		"/srv/nfs/overlay", "/usr/local/portage", portagetest.MainLocation,
		portagetest.MainLocation + "/profiles/" + portagetest.Profile, "/var/db/repos/old/profiles/default",
		overlayLocation,
	}

	if !slices.Equal(got, want) {
		t.Errorf("Dirs %v; want %v", got, want)
	}
}

func TestOwnProfileNamesItsParentByRepository(t *testing.T) {
	t.Parallel()

	// A profile of its own, outside every repository, may name a parent as "repo:path", as Portage allows parent
	// colons in any profile that no repository's profile-formats restricts.
	tree := portagetest.New(t)

	err := os.Remove(filepath.Join(tree.Dir, "etc", "portage", "make.profile"))
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/etc/portage/make.profile/parent", portagetest.Main+":"+portagetest.Profile+"\n")

	cfg := load(t, tree)
	if got := cfg.ProfileDirs(); len(got) < 2 || got[len(got)-1] != "/etc/portage/make.profile" ||
		got[len(got)-2] != "/var/db/repos/gentoo/profiles/"+portagetest.Profile {
		t.Errorf("profile %v; want gentoo's %s before /etc/portage/make.profile", got, portagetest.Profile)
	}
}

func TestProfileErrors(t *testing.T) {
	t.Parallel()

	looping := portagetest.New(t)
	looping.File(baseProfile+"/parent", "../default/linux/amd64\n")

	missing := portagetest.New(t)
	missing.File(baseProfile+"/parent", "unknown:path\n")

	for name, tree := range map[string]*portagetest.Tree{"loop": looping, "missing": missing} {
		_, err := config.Load(tree.Root())
		if !errors.Is(err, config.ErrProfile) {
			t.Errorf("%s: %v; want ErrProfile", name, err)
		}
	}
}

func TestKeywords(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	for cpv, keywords := range map[string]string{
		"app-misc/stable-1": stableKeywords, "app-misc/testing-1": testingKeywords, "app-misc/none-1": "",
		"app-misc/any-1": "*", "app-misc/other-1": "~arm64", "app-misc/unkeyworded-1": "-* ~arm64",
		"app-misc/default-1": testingKeywords, "app-misc/stars-1": "~arm64",
	} {
		tree.Ebuild(portagetest.Main, cpv, map[string]string{keywordsVar: keywords})
	}

	tree.File("/etc/portage/package.accept_keywords/test", `app-misc/default
app-misc/none **
app-misc/stars ~*
=app-misc/other-2 ~arm64
`)

	cfg := load(t, tree)
	want := map[string]string{
		"app-misc/stable-1": "", "app-misc/testing-1": "keyword " + testingKeywords,
		"app-misc/default-1": "", "app-misc/none-1": "", "app-misc/any-1": "",
		"app-misc/other-1": "keyword ~arm64", "app-misc/unkeyworded-1": "keyword ~arm64",
		"app-misc/stars-1": "",
	}

	for cpv, mask := range want {
		if got := masks(t, cfg, cpv, portagetest.Main); got != mask {
			t.Errorf("%s: %q; want %q", cpv, got, mask)
		}
	}
}

// TestALineWithoutKeywordsAddsNothingToOthersOfItsAtom holds the keywords of an atom to those of all its lines, which
// Portage joins, package.keywords first: a bare line stands for the testing keywords only when no other has any.
func TestALineWithoutKeywordsAddsNothingToOthersOfItsAtom(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywordsVar: testingKeywords})
	tree.Ebuild(portagetest.Main, "app-misc/bar-1", map[string]string{keywordsVar: testingKeywords})
	tree.File("/etc/portage/package.keywords", "app-misc/foo\napp-misc/bar\n")
	tree.File("/etc/portage/package.accept_keywords", "app-misc/foo ~arm\napp-misc/bar\n")

	cfg := load(t, tree)

	if got := masks(t, cfg, "app-misc/foo-1", portagetest.Main); got != "keyword "+testingKeywords {
		t.Errorf("foo-1: %q; want ~arm alone accepted", got)
	}

	if got := masks(t, cfg, "app-misc/bar-1", portagetest.Main); got != "" {
		t.Errorf("bar-1: %q; want it accepted", got)
	}
}

func TestEbuildWithoutKeywordsNeedsDoubleStar(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/live-9999", map[string]string{keywordsVar: ""})

	if got := masks(t, load(t, tree), "app-misc/live-9999", portagetest.Main); got != "keyword **" {
		t.Errorf("live ebuild: %q; want keyword **", got)
	}
}

func TestMasksFollowRepositoriesAndUser(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)

	for _, cpv := range []string{"app-misc/foo-1", "app-misc/foo-2", "app-misc/bar-1", "app-misc/baz-1"} {
		tree.Ebuild(portagetest.Main, cpv, map[string]string{keywordsVar: stableKeywords})
		tree.Ebuild(overlay, cpv, map[string]string{keywordsVar: stableKeywords})
	}

	// The main repository's masks hold for its own ebuilds only; the overlay inherits them, but drops one.
	tree.File("/var/db/repos/gentoo/profiles/package.mask", "# masked\n>=app-misc/foo-2\napp-misc/bar\n")
	tree.File(overlayLocation+"/profiles/package.mask", "-app-misc/bar\n")
	tree.File(baseProfile+"/package.mask", "app-misc/baz\n")
	tree.File("/etc/portage/package.mask", "=app-misc/foo-1::overlay\n")
	tree.File("/etc/portage/package.unmask", "app-misc/baz::overlay\n")

	cfg := load(t, tree)
	want := map[string]string{
		"app-misc/foo-2::gentoo":  "package.mask (>=app-misc/foo-2::gentoo in /var/db/repos/gentoo/profiles/package.mask)",
		"app-misc/foo-2::overlay": "package.mask (>=app-misc/foo-2::overlay in /var/db/repos/gentoo/profiles/package.mask)",
		"app-misc/foo-1::gentoo":  "",
		"app-misc/foo-1::overlay": "package.mask (=app-misc/foo-1::overlay in /etc/portage/package.mask)",
		"app-misc/bar-1::gentoo":  "package.mask (app-misc/bar::gentoo in /var/db/repos/gentoo/profiles/package.mask)",
		"app-misc/bar-1::overlay": "",
		"app-misc/baz-1::gentoo":  "package.mask (app-misc/baz in " + baseProfile + "/package.mask)",
		"app-misc/baz-1::overlay": "",
	}

	for name, mask := range want {
		cpv, repoName, _ := strings.Cut(name, "::")
		if got := masks(t, cfg, cpv, repoName); got != mask {
			t.Errorf("%s: %q; want %q", name, got, mask)
		}
	}
}

func TestUserMaskCancelsProfileMask(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
	tree.Ebuild(portagetest.Main, "app-misc/bar-1", map[string]string{keywordsVar: stableKeywords})
	tree.File(baseProfile+"/package.mask", "app-misc/foo\n")
	tree.File("/var/db/repos/gentoo/profiles/package.mask", "app-misc/bar\n")
	// The repository's mask reads "app-misc/bar::gentoo"; "-app-misc/bar" removes it all the same.
	tree.File("/etc/portage/package.mask", "-app-misc/foo\n-app-misc/bar\n")

	cfg := load(t, tree)
	for _, cpv := range []string{"app-misc/foo-1", "app-misc/bar-1"} {
		if got := masks(t, cfg, cpv, portagetest.Main); got != "" {
			t.Errorf("%s: %q; want the mask removed", cpv, got)
		}
	}
}

// TestAResetOfMasksIsNone holds "-*" in package.mask and package.unmask to no atom, which Portage skips: the lines
// before it stay.
func TestAResetOfMasksIsNone(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
	tree.Ebuild(portagetest.Main, "app-misc/bar-1", map[string]string{keywordsVar: stableKeywords})
	tree.File(portagetest.MainLocation+"/profiles/package.mask", "app-misc/foo\n")
	tree.File(baseProfile+"/package.mask", "app-misc/bar\n")
	tree.File("/etc/portage/package.mask", "-*\n")
	tree.File("/etc/portage/package.unmask", "app-misc/bar\n-*\n")

	cfg := load(t, tree)

	if got := masks(t, cfg, "app-misc/foo-1", portagetest.Main); !strings.HasPrefix(got, "package.mask ") {
		t.Errorf("foo-1: %q; want it masked", got)
	}

	if got := masks(t, cfg, "app-misc/bar-1", portagetest.Main); got != "" {
		t.Errorf("bar-1: %q; want it unmasked", got)
	}
}

func TestUserMaskRemovalKeepsOtherRepositories(t *testing.T) {
	t.Parallel()

	// The overlay inherits the main repository's mask as "app-misc/foo::overlay". A removal that names a
	// repository drops that repository's mask alone, as Portage's stack_lists ignores the repository only for a
	// removal without one.
	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
	tree.Ebuild(overlay, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
	tree.File("/var/db/repos/gentoo/profiles/package.mask", "app-misc/foo\n")
	tree.File("/etc/portage/package.mask", "-app-misc/foo::gentoo\n")

	cfg := load(t, tree)
	if got := masks(t, cfg, "app-misc/foo-1", portagetest.Main); got != "" {
		t.Errorf("gentoo: %q; want the mask removed", got)
	}

	want := "package.mask (app-misc/foo::overlay in /var/db/repos/gentoo/profiles/package.mask)"
	if got := masks(t, cfg, "app-misc/foo-1", overlay); got != want {
		t.Errorf("overlay: %q; want %q", got, want)
	}
}

func TestRepositoryWithoutProfilesInheritsMasks(t *testing.T) {
	t.Parallel()

	// An overlay without a profiles directory, named by its layout.conf, still takes its master's masks, as
	// Portage's repos_with_profiles yields every available repository.
	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)

	err := os.RemoveAll(filepath.Join(tree.Dir, overlayLocation, "profiles"))
	if err != nil {
		t.Fatal(err)
	}

	tree.File(overlayLocation+"/metadata/layout.conf", "masters = gentoo\nrepo-name = "+overlay+"\n")
	tree.Ebuild(overlay, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
	tree.File("/var/db/repos/gentoo/profiles/package.mask", "app-misc/foo\n")

	want := "package.mask (app-misc/foo::overlay in /var/db/repos/gentoo/profiles/package.mask)"
	if got := masks(t, load(t, tree), "app-misc/foo-1", overlay); got != want {
		t.Errorf("overlay without profiles: %q; want %q", got, want)
	}
}

func TestSpecificPackageLicenseOverridesWildcards(t *testing.T) {
	t.Parallel()

	// "*/*" goes first wherever it is written, as Portage moves it into ACCEPT_LICENSE and orders the rest from the
	// least specific atom: its "-*" leaves the license that the line of the package accepts.
	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "sys-kernel/linux-firmware-1",
		map[string]string{keywordsVar: stableKeywords, licenseVar: "linux-fw-redistributable"})
	tree.File(makeConf, "ACCEPT_LICENSE=\"*\"\n")
	tree.File("/etc/portage/package.license",
		"sys-kernel/linux-firmware linux-fw-redistributable\n*/* -* @FREE\n")

	if got := masks(t, load(t, tree), "sys-kernel/linux-firmware-1", portagetest.Main); got != "" {
		t.Errorf("linux-firmware: %q; want its license accepted", got)
	}
}

// TestGlobalPackageLicenseIsAcceptLicense holds the "*/*" lines of package.license to ACCEPT_LICENSE, which they add
// to, and below those with other wildcards, wherever each is written.
func TestGlobalPackageLicenseIsAcceptLicense(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/eula-1", map[string]string{keywordsVar: stableKeywords, licenseVar: eula})
	tree.Ebuild(portagetest.Main, "app-misc/free-1",
		map[string]string{keywordsVar: stableKeywords, licenseVar: mitLicense})
	tree.File("/etc/portage/package.license", "*/* -EULA\n*/eula EULA\n*/* -MIT\n")

	cfg := load(t, tree)

	if got := masks(t, cfg, "app-misc/eula-1", portagetest.Main); got != "" {
		t.Errorf("eula-1: %q; want its license accepted", got)
	}

	if got := masks(t, cfg, "app-misc/free-1", portagetest.Main); got != "license MIT" {
		t.Errorf("free-1: %q; want its license refused", got)
	}
}

func TestLicenses(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	for cpv, license := range map[string]string{
		"app-misc/free-1": "GPL-2 MIT", "app-misc/eula-1": eula, "app-misc/either-1": "|| ( EULA MIT )",
		"app-misc/both-1": "|| ( EULA ( MIT Other ) )", "app-misc/allowed-1": eula,
		"app-misc/conditional-1": "MIT bundled? ( EULA )", "app-misc/broken-1": "|| ( MIT",
	} {
		tree.Ebuild(portagetest.Main, cpv, map[string]string{keywordsVar: stableKeywords, licenseVar: license})
	}

	tree.File("/etc/portage/package.license", "app-misc/allowed EULA\n")

	cfg := load(t, tree)
	want := map[string]string{
		"app-misc/free-1": "", "app-misc/eula-1": "license EULA", "app-misc/either-1": "",
		"app-misc/both-1": "license EULA Other", "app-misc/allowed-1": "", "app-misc/conditional-1": "",
		"app-misc/broken-1": "license invalid LICENSE || ( MIT",
	}

	for cpv, mask := range want {
		if got := masks(t, cfg, cpv, portagetest.Main); got != mask {
			t.Errorf("%s: %q; want %q", cpv, got, mask)
		}
	}

	installed := atom.Match{
		CPV:  atom.CPV{Category: "app-misc", Name: "conditional", Version: "1", Revision: ""},
		Slot: atom.Slot{Main: "0", Sub: ""}, Repo: portagetest.Main,
	}

	got := cfg.InstalledMasks(installed, "8", "MIT bundled? ( EULA )", []string{"bundled"})
	if len(got) != 1 || got[0].String() != "license EULA" {
		t.Errorf("installed with USE=bundled: %v; want the EULA license missing", got)
	}
}

func TestAcceptLicenseOfMakeConf(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/eula-1", map[string]string{keywordsVar: stableKeywords, licenseVar: "EULA"})
	tree.Ebuild(
		portagetest.Main,
		"app-misc/free-1",
		map[string]string{keywordsVar: stableKeywords, licenseVar: mitLicense},
	)
	tree.File(makeConf, "ACCEPT_LICENSE=\"* -@FREE\"\n")

	cfg := load(t, tree)
	if got := masks(t, cfg, "app-misc/eula-1", portagetest.Main); got != "" {
		t.Errorf("eula-1: %q; want it accepted by *", got)
	}

	if got := masks(t, cfg, "app-misc/free-1", portagetest.Main); got != "license MIT" {
		t.Errorf("free-1: %q; want -@FREE to drop MIT", got)
	}
}

func TestLicenseGroupsOfTheUser(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(
		portagetest.Main,
		"app-misc/tool-1",
		map[string]string{keywordsVar: stableKeywords, licenseVar: "Vendor-EULA"},
	)
	tree.File("/etc/portage/license_groups", "MINE Vendor-EULA\n")
	tree.File(makeConf, "ACCEPT_LICENSE=\"@MINE\"\n")

	if got := masks(t, load(t, tree), "app-misc/tool-1", portagetest.Main); got != "" {
		t.Errorf("tool-1: %q; want it accepted by the group of /etc/portage/license_groups", got)
	}
}

func TestLinksToDirectoriesOfTheUserConfiguration(t *testing.T) {
	t.Parallel()

	// /etc/portage/package.accept_keywords and make.conf are links to directories, and so is an entry of the
	// first: Portage stats each path, and reads them as the directories they lead to.
	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/linked-1", map[string]string{keywordsVar: testingKeywords})
	tree.Ebuild(portagetest.Main, "app-misc/nested-1", map[string]string{keywordsVar: testingKeywords})
	tree.Ebuild(
		portagetest.Main,
		"app-misc/vendor-1",
		map[string]string{keywordsVar: stableKeywords, licenseVar: "Vendor"},
	)
	tree.File("/srv/shared/keywords/linked", "app-misc/linked ~amd64\n")
	tree.File("/srv/shared/nested/nested", "app-misc/nested ~amd64\n")
	tree.File("/srv/shared/make.conf/licenses", "ACCEPT_LICENSE=\"*\"\n")
	vdbtest.Link(t, tree.Dir, "/etc/portage/package.accept_keywords", "../../srv/shared/keywords")
	vdbtest.Link(t, tree.Dir, "/srv/shared/keywords/nested", "../nested")
	vdbtest.Link(t, tree.Dir, makeConf, "/srv/shared/make.conf")

	cfg := load(t, tree)
	for _, cpv := range []string{"app-misc/linked-1", "app-misc/nested-1", "app-misc/vendor-1"} {
		if got := masks(t, cfg, cpv, portagetest.Main); got != "" {
			t.Errorf("%s: %q; want it accepted through the links", cpv, got)
		}
	}
}

func TestEAPI(t *testing.T) {
	t.Parallel()

	for eapi, supported := range map[string]bool{
		"": true, "0": true, "8": true, "9": true, "10": false, "08": false,
		"x": false, "-1": false,
	} {
		if config.SupportedEAPI(eapi) != supported {
			t.Errorf("SupportedEAPI(%q) = %v", eapi, !supported)
		}
	}

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/future-1", map[string]string{keywordsVar: stableKeywords, "EAPI": "99"})

	if got := masks(t, load(t, tree), "app-misc/future-1", portagetest.Main); got != "EAPI 99 is not supported" {
		t.Errorf("future-1: %q", got)
	}
}

func setNames(t *testing.T, cfg *config.Config, name string) []string {
	t.Helper()

	deps, err := cfg.Set(name)
	if err != nil {
		t.Fatalf("@%s: %v", name, err)
	}

	list := make([]string, 0, len(deps))
	for _, dep := range deps {
		list = append(list, dep.String())
	}

	return list
}

func TestTheProfileOfTheUserAddsToProfileSet(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(baseProfile+"/packages", "app-misc/fromrepo\n")
	tree.File("/etc/portage/profile/packages", "app-misc/fromuser\n*sys-apps/usersystem\n")

	cfg := load(t, tree)
	for name, want := range map[string][]string{
		config.SetProfile: {"app-misc/fromrepo", "app-misc/fromuser"},
		config.SetSystem:  {"sys-apps/usersystem"},
	} {
		if got := setNames(t, cfg, name); !slices.Equal(got, want) {
			t.Errorf("@%s = %v; want %v", name, got, want)
		}
	}
}

func TestSets(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(baseProfile+"/packages", "*sys-apps/baselayout\n*sys-apps/old\nsys-apps/profile-only\n")
	tree.File("/var/db/repos/gentoo/profiles/default/linux/amd64/packages", "-*sys-apps/old\n*app-shells/bash\n")
	tree.File("/var/lib/portage/world", "app-editors/vim\n# comment\nnot an atom\n")
	tree.File("/var/lib/portage/world_sets", "@mine\n")
	tree.File("/etc/portage/sets/mine", "dev-vcs/git\n@nested\n")
	tree.File("/etc/portage/sets/nested", ">=dev-lang/go-1.25\n")
	tree.File("/etc/portage/sets/loop", "@loop\n")

	cfg := load(t, tree)
	tests := map[string][]string{
		config.SetSystem:   {"sys-apps/baselayout", "app-shells/bash"},
		config.SetProfile:  {"sys-apps/profile-only"},
		config.SetSelected: {vim, git, goAtom},
		config.SetWorld: {
			"sys-apps/profile-only", vim, git, goAtom, "sys-apps/baselayout",
			"app-shells/bash",
		},
		config.SetSelectedPackages: {vim},
		config.SetSelectedSets:     {git, goAtom},
	}

	for name, want := range tests {
		if got := setNames(t, cfg, name); !slices.Equal(got, want) {
			t.Errorf("@%s = %v; want %v", name, got, want)
		}
	}

	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], "/var/lib/portage/world") {
		t.Errorf("warnings %v; want one for the invalid world entry", cfg.Warnings)
	}

	for _, name := range []string{"unknown", "loop", "../world"} {
		_, err := cfg.Set(name)
		if !errors.Is(err, config.ErrUnknownSet) {
			t.Errorf("@%s: %v; want ErrUnknownSet", name, err)
		}
	}
}

func TestSetsTellAWorldThatCannotBeReached(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	selected, err := config.Selected(tree.Root(), config.WorldFile)
	if len(selected) != 0 || err != nil {
		t.Errorf("a missing world: %v, %v; want none", selected, err)
	}

	// A loop of links stands in for /var/lib/portage, 2770 root:portage, which a user outside the group cannot
	// search: its world is not missing, but unknown.
	vdbtest.Link(t, tree.Dir, "/var/lib/portage", "portage")

	_, err = config.Selected(tree.Root(), config.WorldFile)
	if err == nil {
		t.Error("a world that cannot be reached read as empty")
	}

	_, err = load(t, tree).Set(config.SetSelected)
	if err == nil {
		t.Error("@selected read as empty with a world that cannot be reached")
	}
}

func TestGlusConfExpandsAsTheShellDid(t *testing.T) {
	t.Parallel()

	const (
		name = "/etc/portage/glus.conf"
		opts = "OPTS"
	)

	tree := portagetest.New(t)
	tree.File(name, `EMPTY=""
OPTS="${OPTS:+${OPTS} }--usepkg=n"
SET="${HOME:+home} ${UNSET:+no}${EMPTY+empty}${EMPTY:+no}"
DEFAULT="${UNSET-a} ${EMPTY-b} ${EMPTY:-c} ${HOME:-d}"
NESTED=${UNSET:-"x y" ${HOME}}
`)

	for _, test := range []struct {
		env  map[string]string
		want map[string]string
	}{
		{
			env: map[string]string{"HOME": "/root"},
			want: map[string]string{
				opts: "--usepkg=n", "SET": "home empty", "DEFAULT": "a  c /root", "NESTED": "x y /root",
			},
		},
		// As with "set -a; . glus.conf", the options of the environment go first.
		{env: map[string]string{opts: "-v"}, want: map[string]string{opts: "-v --usepkg=n"}},
	} {
		vars, err := config.ReadVars(tree.Root(), name, test.env)
		if err != nil {
			t.Fatal(err)
		}

		for variable, value := range test.want {
			if vars[variable] != value {
				t.Errorf("%s = %q with %v; want %q", variable, vars[variable], test.env, value)
			}
		}
	}
}

func TestGlusConfRefusesWhatItCannotExpand(t *testing.T) {
	t.Parallel()

	for _, content := range []string{
		"A=${B#x}\n", "A=${B:=x}\n", "A=${#B}\n", "A=${B\n", "A=\"${B:-x\"\n", "A=${B:-x\n", "A=${}\n",
	} {
		tree := portagetest.New(t)
		tree.File("/etc/portage/glus.conf", content)

		_, err := config.ReadVars(tree.Root(), "/etc/portage/glus.conf", nil)
		if !errors.Is(err, config.ErrSyntax) {
			t.Errorf("ReadVars(%q): %v; want ErrSyntax", content, err)
		}
	}
}

func TestExpandShellExpandsAsDoubleQuotes(t *testing.T) {
	t.Parallel()

	const opts = "${EMERGE_OPTS:+${EMERGE_OPTS} }--usepkg=n"

	vars := map[string]string{"EMERGE_OPTS": "-v", "EMPTY": ""}

	for value, want := range map[string]string{
		opts:                     "-v --usepkg=n",
		"${EMPTY:+$EMPTY }-q":    "-q",
		"${UNSET-fallback}":      "fallback",
		"${EMPTY-fallback}":      "",
		"'single' $UNSET x":      "'single'  x",
		`\$EMERGE_OPTS \" \\ \x`: `$EMERGE_OPTS " \ \x`,
		"cost $ 5":               "cost $ 5",
	} {
		got, err := config.ExpandShell(value, vars)
		if err != nil || got != want {
			t.Errorf("ExpandShell(%q) = %q, %v; want %q", value, got, err, want)
		}
	}

	for _, value := range []string{`a "b"`, "${B#x}", "${B:-x", "${}"} {
		_, err := config.ExpandShell(value, vars)
		if !errors.Is(err, config.ErrSyntax) {
			t.Errorf("ExpandShell(%q): %v; want ErrSyntax", value, err)
		}
	}
}

// TestRepositoryUnmasksItsPackages has an overlay that takes the masks of its master and unmasks one of its own
// packages in its profiles/package.unmask, as portage(5) offers to a repository of Portage's format: Portage accepts
// the package of the overlay, and that of the master stays masked. An overlay in the format of the PMS, which has no
// such file, unmasks nothing.
func TestRepositoryUnmasksItsPackages(t *testing.T) {
	t.Parallel()

	for formats, masked := range map[string]bool{
		"": false, "profile-formats = portage-2\n": false, "profile-formats = pms\n": true,
	} {
		tree := portagetest.New(t)
		tree.Repo(overlay, overlayLocation, portagetest.Main)
		tree.File(overlayLocation+"/metadata/layout.conf", "masters = gentoo\n"+formats)
		tree.File(portagetest.MainLocation+"/profiles/package.mask", "app-misc/foo\n")
		tree.File(overlayLocation+"/profiles/package.unmask", "app-misc/foo\n")
		tree.Ebuild(overlay, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})
		tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywordsVar: stableKeywords})

		cfg := load(t, tree)
		if got := masks(t, cfg, "app-misc/foo-1", overlay); (got != "") != masked {
			t.Errorf("%q: masks of the overlay's package %q; want masked %v", formats, got, masked)
		}

		if got := masks(t, cfg, "app-misc/foo-1", portagetest.Main); got == "" {
			t.Errorf("%q: the package of the main repository is not masked", formats)
		}
	}
}

// TestVarsReadAsPortage holds make.conf to what Portage's getconfig reads where a shell reads another thing: a #
// after a closing quote starts a comment, as in USE="ssl"#doc, and the variables within single quotes expand.
func TestVarsReadAsPortage(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(makeConf, "QUOTED=\"ssl\"#doc\nLIST='${QUOTED} \\$x \\\"y\\\\ \\\nz'\nPLAIN=a#b\n")

	vars := load(t, tree).Vars
	for name, want := range map[string]string{"QUOTED": "ssl", "LIST": `ssl $x \"y\ z`, "PLAIN": "a"} {
		if vars[name] != want {
			t.Errorf("%s = %q; want %q", name, vars[name], want)
		}
	}
}

// TestVarsNeedTheFilesTheySource has a make.conf that sources a file that is not there, as one below a directory that
// is not mounted: Portage fails, and the USE and the licenses that the file sets are unknown, not empty.
func TestVarsNeedTheFilesTheySource(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(makeConf, "source /srv/shared/make.conf\nUSE=\"${USE} ssl\"\n")

	_, err := config.Load(tree.Root())
	if !errors.Is(err, config.ErrSyntax) || !strings.Contains(err.Error(), "/srv/shared/make.conf") {
		t.Errorf("Load: %v; want the error of the file that is not there", err)
	}
}

// TestMakeConfEntriesThatLeadNowhere has a make.conf with a link to a file that is not there and one that leads to
// itself. Portage goes on without them, and stops at an entry that it cannot read for another reason: what that one
// sets is unknown, and with the default of DISTDIR or PKGDIR glus eclean would clean another directory.
func TestMakeConfEntriesThatLeadNowhere(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(makeConf+"/10_dirs", "DISTDIR=\"/srv/distfiles\"\n")
	vdbtest.Link(t, tree.Dir, makeConf+"/20_gone", "/srv/gone")
	vdbtest.Link(t, tree.Dir, makeConf+"/30_loop", "30_loop")

	vars, err := config.Vars(tree.Root())
	if err != nil || vars["DISTDIR"] != "/srv/distfiles" {
		t.Errorf("Vars: DISTDIR %q, %v; want that of the other file", vars["DISTDIR"], err)
	}

	// No user can read a name this long, not even root.
	vdbtest.Link(t, tree.Dir, makeConf+"/40_unread", "/etc/"+strings.Repeat("x", 300))

	_, err = config.Vars(tree.Root())
	if err == nil || !strings.Contains(err.Error(), "40_unread") {
		t.Errorf("Vars: %v; want the error of the entry that cannot be read", err)
	}
}

// TestAProfileWhoseParentsCannotBeReadIsNotWhole has a profile whose file of parents is there and cannot be read, as
// one that a damaged file system holds. What its parents set is unknown: the answers without them are those of another
// profile, with which a fix of config-check takes away flags that change something.
func TestAProfileWhoseParentsCannotBeReadIsNotWhole(t *testing.T) {
	t.Parallel()

	const dir = portagetest.MainLocation + "/profiles/leaf"

	tree := portagetest.New(t)
	tree.File(dir+"/make.defaults", "USE=\"leaf\"\n")
	tree.SetProfile(dir)

	// The link leads to itself, which no user can read.
	err := os.Symlink("parent", filepath.Join(tree.Dir, dir, "parent"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = config.Load(tree.Root())
	if !errors.Is(err, config.ErrProfile) {
		t.Errorf("Load = %v; want %v", err, config.ErrProfile)
	}
}
