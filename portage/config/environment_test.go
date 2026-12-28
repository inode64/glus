package config_test

import (
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	featuresKey = "FEATURES"
	pkgdirKey   = "PKGDIR"
)

func TestEnvironmentUsesConfigRootWithoutRelocatingRepositories(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/alternate/etc/portage/make.conf", "PKGDIR=\"${EROOT}packages\"\n")
	tree.File("/alternate/etc/portage/repos.conf", "[gentoo]\nlocation = "+portagetest.MainLocation+"\n")
	vdbtest.Link(t, tree.Dir, "/alternate/etc/portage/make.profile",
		path.Join(portagetest.MainLocation, "profiles", portagetest.Profile))
	tree.File(path.Join(portagetest.MainLocation, "profiles", portagetest.Profile, "make.defaults"),
		"EMERGE_DEFAULT_OPTS=\"--jobs=3\"\n")

	got, err := config.Environment(tree.Root(), map[string]string{
		"PORTAGE_CONFIGROOT": "/alternate", "ROOT": "/target", "EPREFIX": "/prefix",
	})
	if err != nil || got[pkgdirKey] != "/target/prefix/packages" || got["EMERGE_DEFAULT_OPTS"] != "--jobs=3" {
		t.Fatalf("alternate configuration: %v, %v", got, err)
	}
}

func TestEnvironmentStacksBuildSettings(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/profile.env", "export STORE=/storage\nexport FEATURES=envd\n")
	tree.File("/usr/share/portage/config/make.globals", "FEATURES=\"sandbox buildpkg\"\nPKGDIR=\"${STORE}/global\"\n")
	tree.File(path.Join(portagetest.MainLocation, "profiles/base/make.defaults"),
		"FEATURES=\"-envd userfetch\"\nEMERGE_DEFAULT_OPTS=\"--jobs=2\"\nPROFILE_ONLY_VARIABLES=\"DISTDIR\"\n"+
			"DISTDIR=/profile/distfiles\n")
	tree.File(path.Join(portagetest.MainLocation, "profiles", portagetest.Profile, "make.defaults"),
		"FEATURES=\"-buildpkg parallel-fetch\"\nPKGDIR=\"${STORE}/profile\"\n")
	tree.File("/etc/make.conf", "FEATURES=buildpkg\n")
	tree.File("/etc/portage/make.conf", "FEATURES=\"${FEATURES} -sandbox\"\nPORTAGE_LOGDIR=\"${STORE}/logs\"\n"+
		"PKGDIR=\"${PKGDIR}/packages\"\nDISTDIR=/conf/distfiles\n")

	env := map[string]string{
		featuresKey: "-userfetch sandbox", pkgdirKey: "/environment/packages", "STORE": "/environment",
		"DISTDIR": "/environment/distfiles", "EMERGE_DEFAULT_OPTS": "",
	}
	before := maps.Clone(env)

	got, err := config.Environment(tree.Root(), env)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		pkgdirKey: "/environment/packages", "PORTAGE_LOGDIR": "/storage/logs",
		"DISTDIR": "/profile/distfiles", "EMERGE_DEFAULT_OPTS": "",
	} {
		if got[name] != want {
			t.Errorf("%s = %q; want %q", name, got[name], want)
		}
	}

	features := strings.Fields(got[featuresKey])
	slices.Sort(features)

	if !slices.Equal(features, []string{"buildpkg", "parallel-fetch", "sandbox"}) || !maps.Equal(env, before) {
		t.Errorf("features %q, environment mutated: %v", features, !maps.Equal(env, before))
	}
}

func TestEnvironmentWithoutAProfileAndResetFeatures(t *testing.T) {
	t.Parallel()

	root, err := fsroot.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	got, err := config.Environment(root, map[string]string{featuresKey: "-* buildpkg", pkgdirKey: "/packages"})
	if err != nil || got[featuresKey] != "buildpkg" || got[pkgdirKey] != "/packages" {
		t.Fatalf("no profile: %v, %v", got, err)
	}

	tree := portagetest.New(t)
	tree.File("/etc/portage/make.conf", "PKGDIR=\"$(touch /should-not-run)\"\n")

	got, err = config.Environment(tree.Root(), nil)
	if err != nil || got[pkgdirKey] != "$(touch /should-not-run)" {
		t.Fatalf("shell execution: %v, %v", got, err)
	}
}

// Portage reads profile.env without expanding anything: a "$" of a file of env.d, which env-update writes there within
// single quotes, was taken for a variable, as in make.conf, and the path lost a part.
func TestProfileEnvExpandsNothing(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/etc/profile.env", "export APP='app'\nexport CONFIG_PROTECT='/srv/$APP/conf /srv/${NOPE}x'\n")

	const protected = "/srv/$APP/conf /srv/${NOPE}x"

	got, err := config.Environment(tree.Root(), nil)
	if err != nil || got["CONFIG_PROTECT"] != protected {
		t.Errorf("Environment: CONFIG_PROTECT %q, %v; want %q", got["CONFIG_PROTECT"], err, protected)
	}

	cfg, err := config.Load(tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	if paths := cfg.ConfigProtect(); !slices.Contains(paths, "/srv/$APP/conf") {
		t.Errorf("ConfigProtect %q; want it to hold /srv/$APP/conf", paths)
	}
}
