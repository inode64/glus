package config_test

import (
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	userKeywords = "/etc/portage/package.accept_keywords/"
	userUse      = "/etc/portage/package.use"
	stableOne    = "app-misc/stable-1"
	testingOne   = "app-misc/testing-1"
	iuseVar      = "IUSE"
	sslFlag      = "ssl"
	// stableUse is a line of package.use with flags of each kind. "ARCH: amd64" is arch_amd64, though the profile
	// lets every ebuild use amd64.
	stableUse = "app-misc/stable gtk -gtk amd64 kernel_linux -ssl prefix abi_x86_64 ELIBC: glibc ARCH: amd64 " +
		"PYTHON_TARGETS: python3_13"
)

// reviewed is a system whose package files of /etc/portage hold a line of each kind that Check tells, and lines
// that it must not tell.
func reviewed(t *testing.T) *config.Config {
	t.Helper()

	tree := portagetest.New(t)
	implicitProfile(tree)

	for cpv, keywords := range map[string]string{
		stableOne: stableKeywords, "app-misc/stable-2": stableKeywords,
		testingOne: stableKeywords, "app-misc/testing-2": testingKeywords,
		"app-misc/live-9999": "", "app-misc/masked-1": stableKeywords,
	} {
		license := mitLicense
		if strings.HasPrefix(cpv, "app-misc/stable-") {
			license = "GPL-2 ssl? ( Proprietary )"
		}

		tree.Ebuild(
			portagetest.Main,
			cpv,
			map[string]string{keywordsVar: keywords, iuseVar: "+ssl test", licenseVar: license},
		)
	}

	tree.Ebuild(portagetest.Main, "app-misc/nometa-1", nil)
	tree.Installed(stableOne, "0", nil)
	tree.Installed("app-misc/old-1", "0", nil)
	tree.File(baseProfile+"/package.mask", "app-misc/masked\n")

	tree.File("/etc/portage/package.keywords", "app-misc/testing\n")
	tree.File(userKeywords+"a", strings.Join([]string{
		"# The first line is a comment.",
		"app-misc/stable",
		"=app-misc/testing-1 ~amd64",
		"app-misc/testing ~amd64",
		"app-misc/live **",
		"app-misc/masked -amd64 ~amd64",
		"=app-misc/stable-3",
		"=app-misc/old-1",
		"app-misc/* ~amd64",
	}, "\n")+"\n")
	tree.File(userKeywords+"b", "app-misc/testing # again\n")
	tree.File("/etc/portage/package.mask", "-app-misc/gone\n>=app-misc/testing-2\n")
	tree.File("/etc/portage/package.unmask", "app-misc/masked\napp-misc/stable\n")
	tree.File(userUse, "not/an/atom foo\napp-misc/testing ssl\napp-misc/nometa foo\n"+stableUse+"\n")
	tree.File("/etc/portage/package.license", strings.Join([]string{
		"app-misc/stable Proprietary",
		"=app-misc/stable-1 Proprietary Unused-1 @FREE",
		"app-misc/testing MIT",
		"app-misc/stable -GPL-2",
	}, "\n")+"\n")
	tree.File("/etc/portage/package.env", "app-misc/stable missing.conf present.conf\n")
	tree.File("/etc/portage/env/present.conf", "FEATURES=\"-test\"\n")

	return load(t, tree)
}

// implicitProfile lets every ebuild use the architecture, elibc_glibc, kernel_linux, prefix and abi_x86_64, which
// the base profile and that of amd64 add up.
func implicitProfile(tree *portagetest.Tree) {
	tree.File(baseProfile+"/make.defaults", `ACCEPT_LICENSE="-* @FREE"
USE_EXPAND="ELIBC KERNEL"
USE_EXPAND_IMPLICIT="ARCH ELIBC"
USE_EXPAND_UNPREFIXED="ARCH"
USE_EXPAND_VALUES_ARCH="amd64 x86"
USE_EXPAND_VALUES_ELIBC="glibc musl"
USE_EXPAND_VALUES_KERNEL="linux"
IUSE_IMPLICIT="prefix"
`)
	tree.File(path.Join(portagetest.MainLocation, "profiles", portagetest.Profile, "make.defaults"),
		"ARCH=\"amd64\"\nACCEPT_KEYWORDS=\"${ARCH}\"\nUSE_EXPAND_IMPLICIT=\"KERNEL\"\nIUSE_IMPLICIT=\"abi_x86_64\"\n")
}

func describeFindings(findings []config.Finding) []string {
	described := make([]string, 0, len(findings))
	for _, finding := range findings {
		described = append(described, finding.File+":"+strconv.Itoa(finding.Line)+" "+finding.Entry+": "+
			finding.Kind+": "+finding.Reason)
	}

	return described
}

func TestCheckTellsTheLinesToReview(t *testing.T) {
	t.Parallel()

	cfg := reviewed(t)

	cpvs := []string{stableOne, "app-misc/old-1"}
	installed := make([]atom.Match, 0, len(cpvs))

	for _, cpv := range cpvs {
		parsed, err := atom.ParseCPV(cpv)
		if err != nil {
			t.Fatal(err)
		}

		installed = append(
			installed,
			atom.Match{Slot: atom.Slot{Main: "0", Sub: ""}, Repo: portagetest.Main, CPV: parsed},
		)
	}

	review, err := cfg.Check(t.Context(), config.CheckOptions{Installed: installed, Uninstalled: false})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		userKeywords + "a:2 app-misc/stable: not-needed: not needed: each version it matches is accepted without it: 1, 2",
		userKeywords + "a:3 =app-misc/testing-1 ~amd64: not-needed: not needed: each version it matches is accepted " +
			"without it: 1",
		userKeywords + "a:7 =app-misc/stable-3: no-ebuild: nothing matches it, neither an ebuild of the repositories " +
			"nor an installed package",
		userKeywords + "a:8 =app-misc/old-1: no-ebuild: no ebuild of the repositories matches it, only the installed " +
			"app-misc/old-1",
		userKeywords + "b:1 app-misc/testing: duplicate: repeats /etc/portage/package.keywords:1",
		"/etc/portage/package.unmask:2 app-misc/stable: not-needed: not needed: no version it matches is masked: 1, 2",
		"/etc/portage/package.license:2 =app-misc/stable-1 Proprietary Unused-1 @FREE: unused: no version it matches " +
			"has Unused-1 in its LICENSE: 1",
		"/etc/portage/package.license:3 app-misc/testing MIT: not-needed: not needed: ACCEPT_LICENSE accepts every " +
			"license of each version it matches: 1, 2",
		userUse + ":1 not/an/atom foo: invalid: Portage skips it: ",
		userUse + ":4 " + stableUse + ": unused: no version it matches has the USE flags gtk, arch_amd64, " +
			"python_targets_python3_13: 1, 2",
		"/etc/portage/package.env:1 app-misc/stable missing.conf present.conf: missing-file: no file " +
			"/etc/portage/env/missing.conf",
	}

	got := describeFindings(review.Findings)
	if len(got) != len(want) {
		t.Fatalf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for index := range want {
		if !strings.HasPrefix(got[index], want[index]) {
			t.Errorf("finding %d = %q; want %q", index, got[index], want[index])
		}
	}

	if review.Lines != 23 || len(review.Problems) != 1 || !strings.Contains(review.Problems[0], "app-misc/nometa-1") {
		t.Fatalf("Check() reviewed %d lines with problems %q; want 23 and the metadata of nometa", review.Lines,
			review.Problems)
	}
}

func TestCheckTellsTheAtomsThatPortageRefusesInAFile(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	implicitProfile(tree)
	tree.Ebuild(portagetest.Main, testingOne, map[string]string{keywordsVar: testingKeywords, iuseVar: sslFlag})
	tree.Ebuild(portagetest.Main, "app-misc/other-1", map[string]string{keywordsVar: stableKeywords, iuseVar: sslFlag})

	// A line of package.mask or package.unmask is one atom; package.accept_keywords and package.use take no USE
	// dependencies, which package.env takes.
	tree.File("/etc/portage/package.mask", "app-misc/testing app-misc/other\n")
	tree.File("/etc/portage/package.unmask", "app-misc/other app-misc/testing\n")
	tree.File(userKeywords+"a", "app-misc/testing[ssl] ~amd64\n")
	tree.File(userUse, "app-misc/testing[ssl] ssl\n")
	tree.File("/etc/portage/package.env", "app-misc/other[ssl] present.conf\n")
	tree.File("/etc/portage/env/present.conf", "FEATURES=\"-test\"\n")

	cfg := load(t, tree)

	review, err := cfg.Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: false})
	if err != nil {
		t.Fatal(err)
	}

	refused := ": invalid: Portage skips it: "
	want := []string{
		userKeywords + "a:1 app-misc/testing[ssl] ~amd64" + refused + "its atom holds USE dependencies, which " +
			"this file does not take",
		"/etc/portage/package.mask:1 app-misc/testing app-misc/other" + refused + "it holds more than one atom",
		"/etc/portage/package.unmask:1 app-misc/other app-misc/testing" + refused + "it holds more than one atom",
		userUse + ":1 app-misc/testing[ssl] ssl" + refused + "its atom holds USE dependencies, which this file does " +
			"not take",
	}

	if got := describeFindings(review.Findings); !slices.Equal(got, want) {
		t.Fatalf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Nor are they applied.
	ebuilds, errs := cfg.Repos().Ebuilds("app-misc/testing")
	if len(ebuilds) != 1 {
		t.Fatalf("Ebuilds(app-misc/testing) = %v, %v", ebuilds, errs)
	}

	if masks := cfg.EbuildMasks(ebuilds[0]); len(masks) != 1 || masks[0].Kind != "keyword" {
		t.Fatalf("EbuildMasks(app-misc/testing-1) = %q", masks)
	}
}

func TestTheWildcardAtomOfLiveEbuildsAcceptsTheirKeywords(t *testing.T) {
	t.Parallel()

	// The example of portage(5), which accepts every live ebuild whatever its keywords.
	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/live-9999", map[string]string{keywordsVar: ""})
	tree.File(userKeywords+"live", "=*/*-*9999* **\n")

	cfg := load(t, tree)

	ebuilds, errs := cfg.Repos().Ebuilds("app-misc/live")
	if len(ebuilds) != 1 {
		t.Fatalf("Ebuilds(app-misc/live) = %v, %v", ebuilds, errs)
	}

	if masks := cfg.EbuildMasks(ebuilds[0]); len(masks) != 0 || len(cfg.Warnings) != 0 {
		t.Errorf("EbuildMasks(app-misc/live-9999) = %q, warnings %q", masks, cfg.Warnings)
	}

	review, err := cfg.Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: false})
	if err != nil || len(review.Findings) != 0 {
		t.Errorf("Check() = %q, %v", describeFindings(review.Findings), err)
	}
}

func TestCheckTakesTheBuildOfABinaryPackageWherePortageTakesIt(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	implicitProfile(tree)
	tree.Ebuild(portagetest.Main, testingOne, map[string]string{keywordsVar: testingKeywords, iuseVar: sslFlag})

	// "=" takes the third build of the binary package alone, which no ebuild is; ">=" leaves the build aside.
	tree.File("/etc/portage/package.mask", "=app-misc/testing-1-3\n")
	tree.File(userKeywords+"a", ">=app-misc/testing-1-3 ~amd64\n")
	tree.File("/etc/portage/package.license", "=app-misc/testing-1-3 MIT\n")
	tree.File(userUse, "=app-misc/testing-1-03 ssl\n")

	cfg := load(t, tree)

	review, err := cfg.Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: false})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"/etc/portage/package.license:1 =app-misc/testing-1-3 MIT: invalid: Portage skips it: its atom names a " +
			"build of a binary package, which this file does not take",
		userUse + ":1 =app-misc/testing-1-03 ssl: invalid: Portage skips it: invalid package name: " +
			"\"app-misc/testing-1-03\" has no version: atom \"=app-misc/testing-1-03\"",
	}

	if got := describeFindings(review.Findings); !slices.Equal(got, want) {
		t.Fatalf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	ebuilds, errs := cfg.Repos().Ebuilds("app-misc/testing")
	if len(ebuilds) != 1 {
		t.Fatalf("Ebuilds(app-misc/testing) = %v, %v", ebuilds, errs)
	}

	if masks := cfg.EbuildMasks(ebuilds[0]); len(masks) != 0 {
		t.Fatalf("EbuildMasks(app-misc/testing-1) = %q; want none", masks)
	}

	// Of the lines that a build does not keep from parsing, only that of package.license is skipped.
	if len(cfg.Warnings) != 1 || !strings.HasPrefix(cfg.Warnings[0], "/etc/portage/package.license: ") {
		t.Fatalf("Warnings = %q; want that of package.license", cfg.Warnings)
	}
}

func TestCheckJudgesALineAfterThoseThatUndoIt(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	implicitProfile(tree)
	tree.Ebuild(
		portagetest.Main,
		stableOne,
		map[string]string{keywordsVar: stableKeywords, iuseVar: "gd", licenseVar: mitLicense},
	)

	// Portage joins the lines of an atom in order, and the last word wins: the third line of package.use turns gd
	// back on, and only the fourth repeats it.
	tree.File(userUse+"/10", "app-misc/stable gd\napp-misc/stable -gd\n")
	tree.File(userUse+"/99", "app-misc/stable gd\napp-misc/stable gd\n")
	// The second line accepts what the first takes away.
	tree.File(userKeywords+"a", "app-misc/stable -amd64\n")
	tree.File(userKeywords+"b", "app-misc/stable amd64\n")
	tree.File("/etc/portage/package.license", "app-misc/stable -MIT\n=app-misc/stable-1 MIT\n")

	review, err := load(t, tree).Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: false})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{userUse + "/99:2 app-misc/stable gd: duplicate: repeats " + userUse + "/99:1"}
	if got := describeFindings(review.Findings); !slices.Equal(got, want) {
		t.Fatalf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCheckTellsUninstalledEntriesOnRequest(t *testing.T) {
	t.Parallel()

	review, err := reviewed(t).Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: true})
	if err != nil {
		t.Fatal(err)
	}

	var uninstalled []string

	for _, finding := range review.Findings {
		if finding.Kind == config.FindingUninstalled {
			uninstalled = append(uninstalled, finding.File+":"+strconv.Itoa(finding.Line))
		}
	}

	// Neither the mask of testing-2 nor the lines told for another reason.
	want := []string{
		"/etc/portage/package.keywords:1", userKeywords + "a:4", userKeywords + "a:5", userKeywords + "a:6",
		"/etc/portage/package.unmask:1", "/etc/portage/package.license:1", "/etc/portage/package.license:4",
		userUse + ":2", "/etc/portage/package.env:1",
	}
	if !slices.Equal(uninstalled, want) {
		t.Fatalf("uninstalled entries = %q; want %q", uninstalled, want)
	}
}

func TestCheckStopsWhenCanceled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := reviewed(t).Check(ctx, config.CheckOptions{Installed: nil, Uninstalled: false})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Check() error = %v; want context.Canceled", err)
	}
}
