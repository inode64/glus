package config_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

const (
	packageEnvFile = "/etc/portage/package.env"
	profilesDir    = "profiles"
	slotVar        = "SLOT"
	eapiVar        = "EAPI"
	stableKeyword  = "amd64"
	testingKeyword = "~amd64"
	// useIUSE declares a flag of each source of USE that the tree of TestUseAsPortage sets.
	useIUSE = "+def1 -def2 base1 base2 leaf conf1 masked1 forced1 forcedmasked pkgmasked pkgforced stablemasked " +
		"stableforced profuse pkg1 slot2 wild1 globalflag off1 usermasked envflag repoflag overlaymasked " +
		"python_targets_python3_11 python_targets_python3_12 python_targets_python3_13 video_cards_intel " +
		"video_cards_vesa video_cards_amdgpu video_cards_fbdev l10n_es l10n_en l10n_fr test leafon"
)

// useReference prints PORTAGE_USE of each ebuild and installed package of a tree, as Portage's config.setcpv
// computes it for a package of emerge. Standard input gives the root of the tree on its first line, and then the
// repositories as repos.conf does. Installed packages of an EAPI before 5 are left out.
const useReference = `
import sys
import portage
from _emerge.Package import Package
from _emerge.RootConfig import RootConfig
root, repositories = sys.stdin.read().split("\n", 1)
trees = portage.create_trees(config_root=root, target_root=root, eprefix="",
                             env={"PORTAGE_REPOSITORIES": repositories})
trees = trees[next(iter(trees))]
settings = portage.config(clone=trees["vartree"].settings)
root_config = RootConfig(settings, trees, None)
keys = list(Package.metadata_keys)

def use(cpv, metadata):
    settings.setcpv(Package(built=False, cpv=cpv, installed=False, metadata=metadata, root_config=root_config,
                            type_name="ebuild"))
    return settings["PORTAGE_USE"]

ebuilds = trees["porttree"].dbapi
for repo in settings.repositories:
    for cp in ebuilds.cp_all(trees=[repo.location]):
        for cpv in ebuilds.cp_list(cp, mytree=repo.location):
            metadata = dict(zip(keys, ebuilds.aux_get(cpv, keys, mytree=repo.location)))
            metadata["repository"] = repo.name
            print("%s::%s\t%s" % (cpv, repo.name, use(cpv, metadata)))
installed = trees["vartree"].dbapi
for cpv in installed.cpv_all():
    metadata = dict(zip(keys, installed.aux_get(cpv, keys)))
    if metadata["EAPI"] in ("0", "1", "2", "3", "4"):
        continue
    print("%s installed\t%s" % (cpv, use(cpv, metadata)))
`

// TestUseAsPortage holds Use to PORTAGE_USE of Portage on a tree with a source of USE of each kind: make.defaults
// with USE_EXPAND, use.mask and use.force with their package and stable variants, the profile of the user,
// make.conf, the "*/*" and wildcard lines of package.use, "-*", "NAME:", package.env, IUSE defaults, and the
// profiles directory of a repository.
func TestUseAsPortage(t *testing.T) {
	t.Parallel()

	globals := portageGlobals(t)
	tree := useTree(t, globals)

	answers := useOfPortage(t, tree)
	if len(answers) == 0 {
		t.Fatal("Portage told the USE of no ebuild")
	}

	cfg := load(t, tree)

	compareInstalledUse(t, tree, cfg, answers)

	compareUse(t, cfg, answers)
}

// TestPackageEnvAsPortage holds Use to PORTAGE_USE of Portage with the files of package.env: those of the "*/*" lines
// count as make.conf, below package.use; those of a package apply in order, each expanding the variables of the ones
// before it; FEATURES of either tells whether the flag test is set; and none sets a variable of the profile.
func TestPackageEnvAsPortage(t *testing.T) {
	t.Parallel()

	tree := useTree(t, portageGlobals(t))

	for name, content := range map[string]string{
		packageEnvFile: "app-misc/delta useenv.conf chain.conf\n*/* global.conf\n*/* l10n.conf\n" +
			"app-misc/beta chain.conf test.conf\napp-misc/alpha:1 test.conf notest.conf\n",
		"/etc/portage/env/global.conf": "USE=\"-conf1 -globalflag off1\"\nPYTHON_TARGETS=\"python3_11\"\nARCH=\"x86\"\n" +
			"FEATURES=\"test\"\n",
		"/etc/portage/env/l10n.conf":   "USE=\"${USE} def2\"\nL10N=\"fr\"\nFEATURES=\"-test\"\n",
		"/etc/portage/env/chain.conf":  "USE=\"${USE} -def1\"\nL10N=\"${L10N} en\"\nARCH=\"x86\"\n",
		"/etc/portage/env/test.conf":   "FEATURES=\"test\"\n",
		"/etc/portage/env/notest.conf": "FEATURES=\"${FEATURES} -test\"\n",
	} {
		tree.File(name, content)
	}

	compareUse(t, load(t, tree), useOfPortage(t, tree))
}

// MAKEOPTS is not incremental: the last file of package.env that sets it wins, and each expands the value before it.
func TestPackageVarFollowsPackageEnv(t *testing.T) {
	t.Parallel()

	tree := useTree(t, portageGlobals(t))

	for name, content := range map[string]string{
		packageEnvFile: "app-misc/alpha:1 fewer.conf\napp-misc/beta fewer.conf one.conf\n" +
			"app-misc/delta other.conf\n*/* global.conf\n",
		"/etc/portage/env/fewer.conf":  "MAKEOPTS=\"${MAKEOPTS} -j4\"\n",
		"/etc/portage/env/one.conf":    "MAKEOPTS=\"${MAKEOPTS} -j1\"\n",
		"/etc/portage/env/other.conf":  "USE=\"def1\"\n",
		"/etc/portage/env/global.conf": "MAKEOPTS=\"-j12\"\n",
	} {
		tree.File(name, content)
	}

	cfg := load(t, tree)

	for _, test := range []struct{ version, slot, want string }{
		{version: "app-misc/alpha-1", slot: "1", want: "-j12 -j4"},
		{version: "app-misc/alpha-2", slot: "2", want: "-j12"},
		{version: "app-misc/beta-1", slot: "0", want: "-j12 -j4 -j1"},
		{version: "app-misc/delta-1", slot: "0", want: "-j12"},
	} {
		cpv, err := atom.ParseCPV(test.version)
		if err != nil {
			t.Fatal(err)
		}

		var target config.Version

		target.Match = cpv.Match()
		target.Match.Slot.Main = test.slot

		if got := cfg.PackageVar(target, "MAKEOPTS"); got != test.want {
			t.Errorf("%s: %q, want %q", test.version, got, test.want)
		}
	}
}

// compareUse holds Use of the ebuilds of the main repository and the overlay to answers.
func compareUse(t *testing.T, cfg *config.Config, answers map[string]string) {
	t.Helper()

	for _, cp := range []string{"app-misc/alpha", "app-misc/beta", "app-misc/gamma", "app-misc/delta"} {
		ebuilds, errs := cfg.Repos().Ebuilds(cp)
		if len(errs) > 0 {
			t.Fatal(errs)
		}

		for _, ebuild := range ebuilds {
			key := ebuild.CPV.String() + "::" + ebuild.Repo.Name

			got, ok := cfg.Use(config.EbuildVersion(ebuild))
			if !ok {
				t.Errorf("%s: no USE", key)

				continue
			}

			want, found := answers[key]
			if !found {
				t.Errorf("%s: Portage did not tell its USE", key)

				continue
			}

			if strings.Join(got, " ") != want {
				t.Errorf("%s: USE %q; Portage %q", key, strings.Join(got, " "), want)
			}
		}
	}
}

// compareInstalledUse holds Use of the installed packages of tree to answers.
func compareInstalledUse(t *testing.T, tree *portagetest.Tree, cfg *config.Config, answers map[string]string) {
	t.Helper()

	database, err := vdb.Open(tree.Root())
	if err != nil {
		t.Fatal(err)
	}

	packages, err := database.Packages(t.Context())
	if err != nil || len(packages) != 2 {
		t.Fatalf("installed %v, %v; want 2", packages, err)
	}

	for _, pkg := range packages {
		key := pkg.CPV.String() + " installed"
		iuse, defaults := repo.SplitIUSE(database.Var(pkg, iuseVar))

		got, ok := cfg.Use(config.Version{
			Match: pkg.Match(), EAPI: database.Var(pkg, eapiVar), License: "", IUSE: iuse, IUSEDefaults: defaults,
			Keywords: strings.Fields(database.Var(pkg, keywordsVar)),
		})
		if !ok {
			t.Errorf("%s: no USE", key)

			continue
		}

		if want := answers[key]; strings.Join(got, " ") != want {
			t.Errorf("%s: USE %q; Portage %q", key, strings.Join(got, " "), want)
		}
	}
}

// useTree builds the tree of TestUseAsPortage, with make.globals of Portage, which it reads from its own location.
func useTree(t *testing.T, globals string) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.File("/usr/share/portage/config/make.globals", globals)

	for name, content := range useFiles() {
		tree.File(name, content)
	}

	for cpv, vars := range map[string]map[string]string{
		"app-misc/alpha-1": {slotVar: "1", keywordsVar: stableKeyword},
		"app-misc/alpha-2": {slotVar: "2", keywordsVar: testingKeyword},
		"app-misc/alpha-3": {slotVar: "2", keywordsVar: stableKeyword},
		"app-misc/beta-1":  {keywordsVar: stableKeyword},
		"app-misc/gamma-1": {keywordsVar: testingKeyword},
		"app-misc/delta-1": {keywordsVar: stableKeyword, eapiVar: "7"},
	} {
		vars[iuseVar] = useIUSE
		tree.Ebuild(portagetest.Main, cpv, vars)
	}

	// The USE of an installed package is the one it was built with; Portage leaves it aside when told the package is
	// to be built again, as the comparison does.
	tree.Installed("app-misc/alpha-2", "2", map[string]string{
		iuseVar: useIUSE + " gone", keywordsVar: stableKeyword, eapiVar: "8", "repository": portagetest.Main,
		"USE": "gone",
	})
	tree.Installed("app-misc/old-1", "0", map[string]string{
		iuseVar: "+def1 leaf", keywordsVar: stableKeyword, eapiVar: "6", "USE": "def1",
	})
	tree.Ebuild(overlay, "app-misc/alpha-1",
		map[string]string{slotVar: "1", keywordsVar: stableKeyword, iuseVar: useIUSE})

	return tree
}

// useFiles are the profile and configuration files of the tree of TestUseAsPortage, by path.
func useFiles() map[string]string {
	base := path.Join(portagetest.MainLocation, profilesDir, "base")
	leaf := path.Join(portagetest.MainLocation, profilesDir, portagetest.Profile)

	return map[string]string{
		base + "/eapi": "5\n",
		base + "/make.defaults": `ACCEPT_LICENSE="-* @FREE"
USE="base1 base2 -off1"
USE_EXPAND="VIDEO_CARDS PYTHON_TARGETS L10N"
VIDEO_CARDS="vesa fbdev"
USE_EXPAND_IMPLICIT="ARCH ELIBC"
USE_EXPAND_UNPREFIXED="ARCH"
USE_EXPAND_VALUES_ARCH="amd64 x86"
USE_EXPAND_VALUES_ELIBC="glibc"
IUSE_IMPLICIT="prefix"
PROFILE_ONLY_VARIABLES="ARCH ELIBC USE_EXPAND_IMPLICIT USE_EXPAND_UNPREFIXED USE_EXPAND_VALUES_ARCH"
`,
		base + "/use.mask":                 "masked1\nforcedmasked\nNOT:valid\n",
		base + "/use.force":                "forced1\nforcedmasked\n",
		base + "/package.use.mask":         "app-misc/alpha pkgmasked\n",
		base + "/package.use.force":        ">=app-misc/alpha-2 pkgforced\n",
		base + "/use.stable.mask":          "stablemasked\n",
		base + "/package.use.stable.force": "app-misc/alpha stableforced\n",
		base + "/package.use":              "app-misc/alpha profuse -base2\napp-misc/beta PYTHON_TARGETS: python3_11\n",
		leaf + "/eapi":                     "5\n",
		leaf + "/make.defaults": "ARCH=\"amd64\"\nACCEPT_KEYWORDS=\"${ARCH}\"\nUSE=\"${USE} -base1 leaf leafon\"\n" +
			"VIDEO_CARDS=\"-vesa intel\"\n",
		leaf + "/use.mask":                                      "-masked1\n",
		leaf + "/package.use":                                   "app-misc/alpha -leafon\n",
		"/etc/portage/profile/use.mask":                         "usermasked\n",
		"/etc/portage/profile/package.use":                      "app-misc/beta PYTHON_TARGETS: python3_12\n",
		portagetest.MainLocation + "/profiles/categories":       "app-misc\n",
		overlayLocation + "/profiles/categories":                "app-misc\n",
		overlayLocation + "/profiles/use.mask":                  "overlaymasked\n",
		overlayLocation + "/profiles/make.defaults":             "USE=\"repoflag\"\n",
		portagetest.MainLocation + "/profiles/package.use.mask": "app-misc/gamma wild1\n",
		"/etc/portage/make.conf": "USE=\"${USE} conf1 -leaf python_targets_* -l10n_*\"\n" +
			"VIDEO_CARDS=\"amdgpu\"\nPYTHON_TARGETS=\"python3_13\"\nL10N=\"es en\"\nARCH=\"x86\"\n",
		"/etc/portage/package.use/a": "*/* globalflag\napp-misc/alpha pkg1 -profuse\napp-misc/alpha:2 slot2\n" +
			">=app-misc/alpha-2 -pkg1\napp-misc/* wild1\n",
		"/etc/portage/package.use/b": "app-misc/beta L10N: -es fr\napp-misc/beta usermasked\n" +
			"app-misc/gamma -* off1 masked1\n",
		packageEnvFile:                 "app-misc/delta useenv.conf\n",
		"/etc/portage/env/useenv.conf": "USE=\"envflag -base2\"\nPYTHON_TARGETS=\"python3_11\"\n",
	}
}

// portageGlobals is make.globals of Portage, which reads its own whatever the root; the test is skipped where
// Python cannot import Portage, or fails with GLUS_REQUIRE_PORTAGE set.
func portageGlobals(t *testing.T) string {
	t.Helper()

	unavailable := t.Skip
	if os.Getenv("GLUS_REQUIRE_PORTAGE") != "" {
		unavailable = t.Fatal
	}

	output, err := exec.CommandContext(t.Context(), "python3", "-I", "-c",
		"import os, portage.const\nprint(os.path.join(portage.const.GLOBAL_CONFIG_PATH, 'make.globals'))").Output()
	if err != nil {
		unavailable("Python cannot import Portage: ", err)
	}

	content, err := os.ReadFile(strings.TrimSpace(string(output)))
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

// useOfPortage runs useReference on tree, and returns PORTAGE_USE by "cpv::repository".
func useOfPortage(t *testing.T, tree *portagetest.Tree) map[string]string {
	t.Helper()

	main, other := filepath.Join(tree.Dir, portagetest.MainLocation), filepath.Join(tree.Dir, overlayLocation)
	input := fmt.Sprintf("%s\n[DEFAULT]\nmain-repo = %s\n\n[%[2]s]\nlocation = %s\n\n"+
		"[%s]\nlocation = %s\nmasters = %[2]s\n", tree.Dir, portagetest.Main, main, overlay, other)

	var stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), "python3", "-I", "-c", useReference)
	cmd.Stdin = strings.NewReader(input)
	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("Portage: %v: %s", err, stderr.String())
	}

	answers := map[string]string{}

	for line := range strings.Lines(string(output)) {
		key, use, found := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if found {
			answers[key] = use
		}
	}

	if stderr.Len() > 0 {
		t.Logf("Portage warned: %s", stderr.String())
	}

	return answers
}
