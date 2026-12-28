package historycmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	listRows    = 12
	listColumns = 120
	listHeader  = "packages"
	gccName     = "sys-devel/gcc"
	goName      = "dev-lang/go"
	// The versions to build: neither gcc's nor go's merged, and never has no merge of any.
	gccVersion   = "sys-devel/gcc-14.1.0-r3"
	goVersion    = "dev-lang/go-1.25.4"
	neverVersion = "app-misc/never-1"
)

// timesList is a list of a system with log, whose choices are the names of versions, with the key of the build times.
func timesList(t *testing.T, log string, names, versions []string) *tui.Picker {
	t.Helper()

	tree := portagetest.New(t)
	if log != "" {
		tree.File(logFile, log)
	}

	choices := make([]tui.Choice, 0, len(names))
	for _, name := range names {
		choices = append(choices, tui.Choice{Name: name, Row: name, Locked: "", Why: "", Out: false})
	}

	list := tui.NewEmerge(choices, "rebuild")
	times := AddBuildTimes(list, tree.Dir, versions, false)
	list.Header = func() string { return listHeader + times() }

	return list
}

// shown presses keys on list, and returns its header, its rows and its status line.
func shown(t *testing.T, list *tui.Picker, keys ...string) (string, []string, string) {
	t.Helper()

	for _, key := range keys {
		if list.Handle(t.Context(), key, listRows, func() {}) {
			t.Fatalf("%q closed the list", key)
		}
	}

	rows := make([]string, 0, len(list.Choices))
	for _, choice := range list.Choices {
		rows = append(rows, choice.Row)
	}

	return list.Header(), rows, list.Status
}

func TestTShowsAndHidesTheBuildTimes(t *testing.T) {
	t.Parallel()

	const pip = "dev-python/pip"

	names := []string{gccName, goName, pip, "app-misc/never", "app-misc/left"}
	// pip merged only from its binary package, while gcc did it once after building.
	log := buildsLog + `1700700000:  >>> emerge (1 of 1) dev-python/pip-26.1 to /
1700700000:  === (1 of 1) Merging Binary (dev-python/pip-26.1::/var/cache/binpkgs/dev-python/pip-26.1.tbz2)
1700700008:  ::: completed emerge (1 of 1) dev-python/pip-26.1 to /
`
	list := timesList(t, log, names, []string{
		gccVersion, goVersion, "dev-python/pip-26.1", neverVersion, "",
	})

	if header, rows, _ := shown(t, list); header != listHeader || !slices.Equal(rows, names) ||
		!strings.Contains(list.View(listRows, listColumns)[listRows-1], "  t: build time  e: rebuild") {
		t.Fatalf("before t: %q, %q", header, rows)
	}

	want := []string{
		"  1h40m0s  sys-devel/gcc", "      16s  dev-lang/go", "binary 8s  dev-python/pip", "  unknown  app-misc/never",
		"           app-misc/left",
	}

	header, rows, status := shown(t, list, "t")
	if header != listHeader+", at least 1h40m24s" || !slices.Equal(rows, want) ||
		status != "build time: the median of the last builds of each package in the emerge log" {
		t.Fatalf("t: %q, %q, %q", header, rows, status)
	}

	// The header follows what goes into the rebuild: go, never and left stay out, and gcc and pip have a time.
	if header, _, _ = shown(t, list, "j", " ", "j", "j", " ", "j", " "); header != listHeader+", about 1h40m8s" {
		t.Fatalf("with go, never and left out: %q", header)
	}

	if header, _, _ = shown(t, list, "g", " ", "j", "j", " "); header != listHeader {
		t.Fatalf("with everything out: %q", header)
	}

	header, rows, status = shown(t, list, "t")
	if header != listHeader || !slices.Equal(rows, names) || status != "" {
		t.Fatalf("t again: %q, %q, %q", header, rows, status)
	}
}

func TestTheHeaderCountsAPackageOnce(t *testing.T) {
	t.Parallel()

	// go is under two advisories, which different versions fix.
	list := timesList(t, buildsLog, []string{goName, goName}, []string{goVersion, "dev-lang/go-1.26.0"})

	if header, _, _ := shown(t, list, "t"); header != listHeader+", about 16s" {
		t.Fatalf("header %q", header)
	}
}

func TestTTellsALogThatCannotBeRead(t *testing.T) {
	t.Parallel()

	list := timesList(t, "", []string{gccName}, []string{"sys-devel/gcc-14.1.0"})

	header, rows, status := shown(t, list, "t")
	if header != listHeader || !slices.Equal(rows, []string{gccName}) ||
		!strings.HasPrefix(status, "no build times: read the log: ") || !strings.Contains(status, logFile) {
		t.Fatalf("%q, %q, %q", header, rows, status)
	}
}

func TestAListOpensWithTheBuildTimes(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File(logFile, buildsLog)

	list := tui.NewEmerge([]tui.Choice{{Name: goName, Row: goName, Locked: "", Why: "", Out: false}}, "rebuild")
	times := AddBuildTimes(list, tree.Dir, []string{goVersion}, true)

	if total, row := times(), list.Choices[0].Row; total != ", about 16s" || row != "16s  "+goName {
		t.Fatalf("total %q, row %q", total, row)
	}
}

func TestBuildTimes(t *testing.T) {
	t.Parallel()

	logged, bare := portagetest.New(t), portagetest.New(t)
	logged.File(logFile, buildsLog)

	for _, test := range []struct {
		tree            *portagetest.Tree
		total           string
		names, versions []string
		cells           []string
	}{
		{
			tree: logged, names: []string{gccName, goName}, versions: []string{gccVersion, goVersion},
			cells: []string{"1h40m0s  ", "    16s  "}, total: "about 1h40m16s",
		},
		// A package counts once, and one that builds nothing counts for nothing.
		{
			tree: logged, names: []string{goName, goName, gccName}, versions: []string{goVersion, goVersion, ""},
			cells: []string{"16s  ", "16s  ", "     "}, total: "about 16s",
		},
		{
			tree: logged, names: []string{goName, "never"}, versions: []string{goVersion, neverVersion},
			cells: []string{"    16s  ", "unknown  "}, total: "at least 16s",
		},
		{
			tree: logged, names: []string{"never"}, versions: []string{neverVersion},
			cells: []string{"unknown  "}, total: "",
		},
		// Without anything to build, a log that cannot be read does not matter.
		{tree: bare, names: []string{goName}, versions: []string{""}, cells: []string{""}, total: ""},
	} {
		cells, total := BuildTimes(test.tree.Dir, test.names, test.versions)
		if !slices.Equal(cells, test.cells) || total != test.total {
			t.Errorf("%q: %q, %q; want %q, %q", test.versions, cells, total, test.cells, test.total)
		}
	}

	cells, total := BuildTimes(bare.Dir, []string{goName}, []string{goVersion})
	if !slices.Equal(cells, []string{""}) || !strings.HasPrefix(total, "unknown: read the log: ") {
		t.Errorf("without a log: %q, %q", cells, total)
	}
}
