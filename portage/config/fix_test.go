package config_test

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	globalUse    = "/etc/portage/package.use/10_global.conf"
	localUse     = "/etc/portage/package.use/99_local.conf"
	makeConfFile = "/etc/portage/make.conf"
	fooIUSE      = "ssl doc +zlib static"
)

// TestFixTakesAwayWhatChangesNothing holds Fix to its simplification of package.use: a flag that no version
// declares goes, and one whose USE the rest of the configuration gives; of two files that set a flag alike, the
// later loses it, and the earlier keeps it.
func TestFixTakesAwayWhatChangesNothing(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)
	fixes := fix(t, tree, false)

	assertFixed(t, fixes, localUse, "")
	assertFixed(t, fixes, globalUse, "# Shared.\napp-misc/foo doc\n")

	// The fixes come in the order that Portage reads the files, though the later is judged first.
	assertFindings(t, slices.Concat(fixes[0].Findings, fixes[1].Findings), "redundant app-misc/foo ssl",
		"unused app-misc/foo gone", "redundant app-misc/foo doc", "redundant app-misc/foo zlib")
}

// TestFixMakeConf holds Fix to the lists of flags of make.conf: it sorts them and takes away what a later word
// undoes or repeats, a flag that no ebuild declares and one that the profile already gives; it keeps a flag that
// changes the USE of a package, any value of a USE_EXPAND variable that one declares, and the lines that hold
// more than words.
func TestFixMakeConf(t *testing.T) {
	t.Parallel()

	tree := makeConfTree(t)
	tree.Ebuild(
		portagetest.Main,
		"app-misc/bar-1",
		map[string]string{iuseVar: "l10n_en l10n_es", keywordsVar: stableKeywords},
	)

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, makeConfFile, "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} -doc static\"\nexport L10N=\"en es\"\n"+
		"USE=\"${USE} ${EXTRA}\"\n")
	assertFindings(t, fixes[0].Findings, "duplicate USE doc", "duplicate USE static", "duplicate L10N es",
		"redundant USE ssl", "unused USE gone")

	if want := []string{"USE on line 5 holds more than words in double quotes: a fix leaves it"}; !slices.Equal(
		fixes[0].Notes, want,
	) {
		t.Errorf("notes %q, want %q", fixes[0].Notes, want)
	}
}

// TestFixMakeConfWithoutMetadata holds Fix to the flags of make.conf when it cannot read the flags of an ebuild: it
// leaves those that the code of the ebuild or of its eclasses names, but in a comment, and judges the others; when
// it cannot tell that code, or the packages of the repositories, it judges none. It says which it leaves, and why.
func TestFixMakeConfWithoutMetadata(t *testing.T) {
	t.Parallel()

	const (
		ebuild   = portagetest.MainLocation + "/app-misc/nometa/nometa-1.ebuild"
		unjudged = "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} -doc gone ssl static\"\nexport L10N=\"en es\"\n" +
			"USE=\"${USE} ${EXTRA}\"\n"
		none = "its flags are not judged"
	)

	for name, test := range map[string]struct {
		change      func(*portagetest.Tree)
		after, note string
	}{
		"an ebuild whose code names no flag": {
			change: func(*portagetest.Tree) {},
			after: "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} -doc static\"\nexport L10N=\"\"\n" +
				"USE=\"${USE} ${EXTRA}\"\n",
			note: "",
		},
		"an ebuild and an eclass that name flags": {
			change: func(tree *portagetest.Tree) {
				// ssl is in a comment and inside another word, which name no flag.
				tree.File(ebuild, "EAPI=8\n# ssl\ninherit \\\n\tmeta\nIUSE=\"static\"\nDEPEND=\"dev-libs/openssl\"\n")
				tree.File(portagetest.MainLocation+"/eclass/meta.eclass",
					"IUSE+=\" gone\"\nfor lang in en; do IUSE+=\" l10n_${lang}\"; done\n")
			},
			after: "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} -doc gone static\"\nexport L10N=\"en es\"\n" +
				"USE=\"${USE} ${EXTRA}\"\n",
			note: "the flags gone, static, l10n_en and 1 more are not judged",
		},
		"an eclass that is gone": {
			change: func(tree *portagetest.Tree) { tree.File(ebuild, "EAPI=8\ninherit gone\n") },
			after:  unjudged, note: none,
		},
		"an eclass named with an expansion": {
			change: func(tree *portagetest.Tree) { tree.File(ebuild, "EAPI=8\n[[ ${PV} ]] && inherit ${ECLASS}\n") },
			after:  unjudged, note: none,
		},
		"no category": {
			change: func(tree *portagetest.Tree) {
				tree.File(path.Join(portagetest.MainLocation, "profiles", "categories"), "")
			},
			after: unjudged, note: none,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := makeConfTree(t)
			tree.Ebuild(portagetest.Main, "app-misc/nometa-1", nil)
			test.change(tree)

			fixes := fix(t, tree, false)
			assertFixed(t, fixes, makeConfFile, test.after)
			assertNote(t, fixes[0].Notes[1:], test.note)
		})
	}
}

// TestFixLeavesAMakeConfReadTwice holds Fix to a file of make.conf that another sources: its lists count twice, and
// stay as they are.
func TestFixLeavesAMakeConfReadTwice(t *testing.T) {
	t.Parallel()

	const sourced = "/etc/portage/make.conf/00_base"

	tree := portagetest.New(t)
	tree.File(sourced, "USE=\"static -doc\"\n")
	tree.File("/etc/portage/make.conf/10_local", "source 00_base\nUSE=\"${USE} doc ssl\"\n")

	fixes := fix(t, tree, true)
	assertFixed(t, fixes, sourced, "USE=\"static -doc\"\n")
	assertNote(t, fixes[0].Notes, "Portage reads it more than once, as another file sources it")
}

// assertNote holds notes to one that starts with want, or to none without it.
func assertNote(t *testing.T, notes []string, want string) {
	t.Helper()

	if want == "" && len(notes) > 0 || want != "" && (len(notes) != 1 || !strings.HasPrefix(notes[0], want)) {
		t.Errorf("notes %q, want one that starts with %q", notes, want)
	}
}

// TestFixKeepsRedundantFlags holds Fix to the flags that change nothing when asked to keep them: only those that no
// version declares go.
func TestFixKeepsRedundantFlags(t *testing.T) {
	t.Parallel()

	fixes := fix(t, fixTree(t), true)

	assertFixed(t, fixes, localUse, "app-misc/foo doc zlib\n")
	assertFixed(t, fixes, globalUse, "# Shared.\napp-misc/foo doc ssl\n")

	// In make.conf too, ssl stays, though the profile gives it, and what no ebuild declares goes: gone, en and es.
	fixes = fix(t, makeConfTree(t), true)
	assertFixed(t, fixes, makeConfFile, "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} -doc ssl static\"\n"+
		"export L10N=\"\"\nUSE=\"${USE} ${EXTRA}\"\n")
}

// TestFixKeepsTheOrderThatDecides holds Fix to the order of two rules with wildcards that match the same package:
// as Portage applies the first written last, ordering them by atom would change the USE, and Fix keeps their order.
func TestFixKeepsTheOrderThatDecides(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{iuseVar: fooIUSE, keywordsVar: stableKeywords})
	tree.File(localUse, "dev-lang/go doc\napp-misc/* doc\n*/foo -doc\n")
	tree.Ebuild(portagetest.Main, "dev-lang/go-1", map[string]string{iuseVar: "doc", keywordsVar: stableKeywords})

	assertFixed(t, fix(t, tree, false), localUse, "app-misc/* doc\n*/foo -doc\ndev-lang/go doc\n")
}

// TestFixKeepsTheOrderForPackagesToCome holds Fix to the order of the rules and licenses that may decide for a version
// that is not installed nor in the repositories: of two atoms as specific, Portage takes the first written.
func TestFixKeepsTheOrderForPackagesToCome(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"package.accept_keywords": "dev-python/*\n*/numpy -~amd64\n",
		"package.license":         "app-misc/* -E1 *\n",
		"package.mask":            "app-misc/*::gentoo\n-app-misc/*\n>=dev-lang/go-2::gentoo\n->=dev-lang/go-2\n",
		"package.use":             "app-misc/foo:1 -ssl\n>=app-misc/foo-1.9:1 ssl\n",
		"package.use/shared":      "app-misc/* doc\n*/foo ssl\n",
		// The first line gives its place to the third, which so wins over the second.
		"package.use/place": "*/foo\napp-misc/f* ssl\n*/foo::gentoo -ssl\n",
	} {
		tree := portagetest.New(t)
		tree.File("/etc/portage/"+name, content)

		assertFixed(t, fix(t, tree, false), "/etc/portage/"+name, content)
	}
}

// TestFixOrdersTheRulesThatNoPackageShares holds Fix to the order by atom of rules with wildcards when no package can
// match two of those that it swaps.
func TestFixOrdersTheRulesThatNoPackageShares(t *testing.T) {
	t.Parallel()

	const keywords = "/etc/portage/package.accept_keywords"

	for content, want := range map[string]string{
		"gnome-base/*\nmedia-libs/libfoo*\napp-misc/foo\nmedia-libs/gst*\n": "app-misc/foo\ngnome-base/*\nmedia-libs/gst*\n" +
			"media-libs/libfoo*\n",
		// A package named gst-libfoo would match both.
		"media-libs/gst*\napp-misc/foo\nmedia-libs/*foo\n":  "media-libs/gst*\nmedia-libs/*foo\napp-misc/foo\n",
		"media-libs/gst-*\nmedia-libs/gst*\napp-misc/foo\n": "media-libs/gst-*\nmedia-libs/gst*\napp-misc/foo\n",
		"media-*/gst*\nmedia-libs/*\ndev-*/*\n":             "dev-*/*\nmedia-*/gst*\nmedia-libs/*\n",
	} {
		tree := portagetest.New(t)
		tree.File(keywords, content)

		assertFixed(t, fix(t, tree, false), keywords, want)
	}
}

// TestFixKeepsWhatPackageEnvDecides holds Fix to the flags of package.use that the files of package.env make needed:
// those of a "*/*" line come below package.use, and each file of a package adds to those before it; and to the flag
// test, which FEATURES and RESTRICT set too.
func TestFixKeepsWhatPackageEnvDecides(t *testing.T) {
	t.Parallel()

	for flags, files := range map[string]struct{ conf, packageEnv, env string }{
		"L10N: es": {conf: "", packageEnv: "*/* a.conf", env: "L10N=\"en\""},
		"zlib":     {conf: "USE=\"zlib\"", packageEnv: "app-misc/foo a.conf b.conf", env: "USE=\"-zlib\""},
		"-test":    {conf: "", packageEnv: "app-misc/foo a.conf", env: "FEATURES=\"test\""},
		"test":     {conf: "FEATURES=\"test\"", packageEnv: "", env: ""},
	} {
		tree := portagetest.New(t)
		tree.File(baseProfile+"/make.defaults", "USE_EXPAND=\"L10N\"\n")
		tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{
			iuseVar: "doc zlib test l10n_en l10n_es", keywordsVar: stableKeywords, "RESTRICT": "test",
		})
		tree.File(makeConfFile, files.conf+"\n")
		tree.File("/etc/portage/package.env", files.packageEnv+"\n")
		tree.File("/etc/portage/env/a.conf", files.env+"\n")
		tree.File("/etc/portage/env/b.conf", "USE=\"${USE} doc\"\n")
		tree.File(localUse, "app-misc/foo "+flags+"\n")

		assertFixed(t, fix(t, tree, false), localUse, "app-misc/foo "+flags+"\n")
	}
}

// TestFixKeepsTheCommentsOfWhatGoes holds Fix to the comments above a line that it takes away, which stay above the
// rule after it, or at the end.
func TestFixKeepsTheCommentsOfWhatGoes(t *testing.T) {
	t.Parallel()

	const provided = "/etc/portage/profile/package.provided"

	tree := fixTree(t)
	tree.File(globalUse, "# Title.\napp-misc/foo zlib\n# Of bar.\napp-misc/bar doc\n# Last.\napp-misc/none\n")
	tree.File(localUse, "# Local.\napp-misc/foo gone\n")
	tree.File(provided, "# Old.\napp-misc/old-1\n# None.\n-*\napp-misc/new-1\n")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, globalUse, "# Title.\n# Of bar.\napp-misc/bar doc\n# Last.\n")
	assertFixed(t, fixes, localUse, "# Local.\n")
	assertFixed(t, fixes, provided, "# Old.\n# None.\n-*\napp-misc/new-1\n")
}

// TestFixKeepsRepeatedEnvFiles holds Fix to the files of package.env as often as they are named: each sees the
// variables of those before it, so that CFLAGS="${CFLAGS} -g" twice is not once.
func TestFixKeepsRepeatedEnvFiles(t *testing.T) {
	t.Parallel()

	const packageEnv = "/etc/portage/package.env"

	tree := fixTree(t)
	tree.File(packageEnv, "app-misc/foo a.conf b.conf\napp-misc/bar a.conf\napp-misc/foo a.conf b.conf\n")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, packageEnv, "app-misc/bar a.conf\napp-misc/foo a.conf b.conf a.conf b.conf\n")
}

// TestStaleMetadataIsNotRead holds Check and Fix to an ebuild that changed since its entry of the cache was written,
// which Portage does not take: the lines of its package are not judged, and the flags of make.conf that its code names
// stay.
func TestStaleMetadataIsNotRead(t *testing.T) {
	t.Parallel()

	tree := makeConfTree(t)
	tree.File(path.Join(portagetest.MainLocation, "app-misc/foo/foo-1.ebuild"), "EAPI=8\nIUSE=\"ssl newflag\"\n")
	tree.File(makeConfFile, "USE=\"gone newflag\"\n")
	tree.File(localUse, "app-misc/foo newflag\n")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, localUse, "app-misc/foo newflag\n")
	assertFixed(t, fixes, makeConfFile, "USE=\"newflag\"\n")

	review, err := load(t, tree).Check(t.Context(), config.CheckOptions{Installed: nil, Uninstalled: false})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"app-misc/foo-1::gentoo: the metadata cache is older than the ebuild"}
	if len(review.Findings) != 0 || !slices.Equal(review.Problems, want) {
		t.Errorf("review %+v, want the problems %q alone", review, want)
	}
}

// TestFixSkips holds Fix to the files it is told to leave: with a reason it tells it, without one it says nothing.
func TestFixSkips(t *testing.T) {
	t.Parallel()

	tree := fixTree(t)

	cfg := load(t, tree)

	fixes, err := cfg.Fix(t.Context(), config.FixOptions{
		Skip: func(file string) (string, bool) {
			if file == localUse {
				return "it is a link", true
			}

			return "", file == globalUse
		},
		Installed: nil, Ebuilds: nil, KeepRedundant: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(fixes) != 1 || fixes[0].File != localUse || fixes[0].Kept != "it is a link" {
		t.Errorf("fixes %+v, want %s kept as a link", fixes, localUse)
	}
}

// TestFixOfAFileOfTwoPaths holds Fix to a file that two paths of /etc/portage lead to: it is fixed once, and a flag
// that it seems to repeat, as Portage reads it twice, stays.
func TestFixOfAFileOfTwoPaths(t *testing.T) {
	t.Parallel()

	const words = "/etc/portage/package.keywords/words"

	tree := fixTree(t)
	tree.File(words, "app-misc/foo ~amd64\napp-misc/bar ~amd64\n")
	vdbtest.Link(t, tree.Dir, "/etc/portage/package.accept_keywords", "package.keywords")
	tree.File(globalUse, "app-misc/foo static\n")
	tree.File(localUse, "")
	vdbtest.Link(t, tree.Dir, "/etc/portage/package.use/20_link.conf", "10_global.conf")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, words, "app-misc/bar ~amd64\napp-misc/foo ~amd64\n")

	if len(fixes) != 3 || fixes[1].After != "app-misc/foo static\n" {
		t.Errorf("fixes %+v, want one of %s and one of %s, that keeps static", fixes, words, globalUse)
	}
}

// TestFixTakesAwayAChain holds Fix to the flags that change nothing only once another went: a local flag that
// undoes a shared one, which the profile or the ebuild already give, and a flag of package.use that undoes one of
// make.conf. One Fix takes them all away, and a second finds nothing.
func TestFixTakesAwayAChain(t *testing.T) {
	t.Parallel()

	tree := makeConfTree(t)
	tree.File(makeConfFile, "USE=\"${USE} -doc\"\n")
	tree.File(globalUse, "app-misc/foo -ssl\n")
	tree.File(localUse, "app-misc/foo doc ssl\n")

	fixes := fix(t, tree, false)
	assertFixed(t, fixes, globalUse, "")
	assertFixed(t, fixes, localUse, "")
	assertFixed(t, fixes, makeConfFile, "USE=\"${USE}\"\n")
	assertFindings(t, slices.Concat(fixes[0].Findings, fixes[1].Findings, fixes[2].Findings),
		"redundant app-misc/foo -ssl", "redundant app-misc/foo doc", "redundant app-misc/foo ssl", "redundant USE -doc")

	for _, item := range fixes {
		tree.File(item.File, item.After)
	}

	for _, item := range fix(t, tree, false) {
		if item.After != item.Before {
			t.Errorf("a second fix changes %s from %q to %q", item.File, item.Before, item.After)
		}
	}
}

// TestFixKeepsTheEbuildsItRead holds Fix to the ebuilds that it keeps for the next Fix: those it read, though
// they changed since.
func TestFixKeepsTheEbuildsItRead(t *testing.T) {
	t.Parallel()

	tree := makeConfTree(t)
	ebuilds := config.NewEbuilds()
	first := fixWith(t, tree, ebuilds, false)

	err := os.RemoveAll(filepath.Join(tree.Dir, portagetest.MainLocation, "app-misc"))
	if err != nil {
		t.Fatal(err)
	}

	again := fixWith(t, tree, ebuilds, false)
	if !slices.EqualFunc(first, again, func(one, other config.FileFix) bool {
		return one.After == other.After && slices.Equal(one.Notes, other.Notes)
	}) {
		t.Fatalf("again %+v, first %+v", again, first)
	}

	if afresh := fix(t, tree, false); slices.EqualFunc(first, afresh, func(one, other config.FileFix) bool {
		return one.After == other.After && slices.Equal(one.Notes, other.Notes)
	}) {
		t.Fatalf("without the ebuilds, %+v", afresh)
	}
}

// fixTree is a tree whose profile sets ssl, with app-misc/foo-1 of IUSE fooIUSE, and two files of package.use that
// repeat each other.
func fixTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(baseProfile+"/make.defaults", "USE=\"ssl\"\n")
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{iuseVar: fooIUSE, keywordsVar: stableKeywords})
	tree.File(globalUse, "# Shared.\napp-misc/foo ssl doc\n")
	tree.File(localUse, "app-misc/foo doc zlib gone\n")

	return tree
}

// makeConfTree is a tree whose profile sets ssl and has L10N in USE_EXPAND, with app-misc/foo-1 that declares doc on
// by default, and a make.conf with lists to fix.
func makeConfTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.File(path.Join(portagetest.MainLocation, "profiles", "categories"), "app-misc\n")
	tree.File(baseProfile+"/make.defaults", "USE=\"ssl\"\nUSE_EXPAND=\"L10N\"\n")
	tree.Ebuild(
		portagetest.Main,
		"app-misc/foo-1",
		map[string]string{iuseVar: "ssl +doc static", keywordsVar: stableKeywords},
	)
	tree.File(makeConfFile, "# Local.\nCFLAGS=\"-O2\"\nUSE=\"${USE} static ssl gone doc -doc static\"\n"+
		"export L10N=\"es en es\"\nUSE=\"${USE} ${EXTRA}\"\n")

	return tree
}

func fix(t *testing.T, tree *portagetest.Tree, keepRedundant bool) []config.FileFix {
	t.Helper()

	return fixWith(t, tree, nil, keepRedundant)
}

func fixWith(t *testing.T, tree *portagetest.Tree, ebuilds *config.Ebuilds, keepRedundant bool) []config.FileFix {
	t.Helper()

	fixes, err := load(t, tree).Fix(t.Context(), config.FixOptions{
		Skip:      func(string) (string, bool) { return "", false },
		Installed: nil, Ebuilds: ebuilds, KeepRedundant: keepRedundant,
	})
	if err != nil {
		t.Fatal(err)
	}

	return fixes
}

func assertFixed(t *testing.T, fixes []config.FileFix, file, want string) {
	t.Helper()

	index := slices.IndexFunc(fixes, func(item config.FileFix) bool { return item.File == file })
	if index < 0 {
		t.Fatalf("%s: not fixed", file)
	}

	if got := fixes[index]; got.After != want || got.Kept != "" {
		t.Errorf("%s:\n%s\nkept %q\nwant:\n%s", file, got.After, got.Kept, want)
	}

	if strings.Contains(fixes[index].After, "\n\n\n") {
		t.Errorf("%s: blank lines left", file)
	}
}

func assertFindings(t *testing.T, findings []config.Finding, want ...string) {
	t.Helper()

	got := make([]string, 0, len(findings))
	for _, item := range findings {
		got = append(got, item.Kind+" "+item.Entry)
	}

	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}
