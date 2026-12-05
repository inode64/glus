package lostfilescmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rows       = 8
	columns    = 120
	leftover   = "/usr/share/foo/leftover"
	cacheOld   = "/var/cache/old"
	strayEntry = "/usr/bin/stray"
	dangling   = "/usr/bin/dangling"
	fifoEntry  = "/etc/fifo"
	// More lost paths of the fixture tree, to tell orders.
	pendingEntry = "/usr/share/foo/._cfg0000_a b.txt"
	kernelBuild  = "/usr/src/linux-6.6.2-gentoo"
	oddName      = "/usr/bin/\xffname"
	oldModules   = "/usr/lib/modules/5.0.0-old"
)

var errRefused = errors.New("refused")

// fakeActions records what the list asks for, and fails the paths of refuse. packagesOf are those of each directory.
type fakeActions struct {
	packagesOf map[string][]string
	refuse     string
	removed    []string
	excluded   []string
}

func (f *fakeActions) remove(_ context.Context, event lostfiles.Event) error {
	if event.Path == f.refuse {
		return errRefused
	}

	f.removed = append(f.removed, event.Path)

	return nil
}

func (f *fakeActions) exclude(pattern string) (bool, error) {
	f.excluded = append(f.excluded, pattern)

	return true, nil
}

func (f *fakeActions) packages(_ context.Context, dir string) ([]string, error) {
	if dir == f.refuse {
		return nil, errRefused
	}

	return f.packagesOf[dir], nil
}

// fixtureList scans the fixture tree into a list, as --interactive does.
func fixtureList(t *testing.T, extra ...string) (*browser, *fsroot.Root, *lostfiles.Scanner) {
	t.Helper()

	dir, mountinfo := lostfilestest.Tree(t)

	return scanList(t, dir, mountinfo, extra...)
}

// scanList scans a tree into a list.
func scanList(t *testing.T, dir, mountinfo string, extra ...string) (*browser, *fsroot.Root, *lostfiles.Scanner) {
	t.Helper()

	opts, err := parse(append([]string{rootFlag, dir, "-i"}, extra...))
	if err != nil {
		t.Fatal(err)
	}

	opts.mountInfo = mountinfo

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	files, err := loadRules(root, opts)
	if err != nil {
		t.Fatal(err)
	}

	scanner, err := lostfiles.New(t.Context(), config(root, files, opts))
	if err != nil {
		t.Fatal(err)
	}

	list, _, err := collect(t.Context(), scanner, root, opts, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	return list, root, scanner
}

func paths(list *browser) []string {
	names := make([]string, 0, len(list.items))
	for _, entry := range list.items {
		names = append(names, entry.event.Path)
	}

	return names
}

func press(t *testing.T, list *browser, keys ...string) {
	t.Helper()

	for _, key := range keys {
		if list.Handle(t.Context(), key, rows, func() {}) {
			t.Fatalf("key %q closed the list", key)
		}
	}
}

func TestListShowsTheLostPaths(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)

	screen := list.View(rows, columns)
	if len(screen) != rows {
		t.Fatalf("view has %d lines; want %d", len(screen), rows)
	}

	if !strings.Contains(screen[0], "glus lostfiles  9 lost paths  ") {
		t.Errorf("header %q", screen[0])
	}

	// The columns are named, sorted by path; the first path is selected. Each line shows permissions, owner, size,
	// date, age and path.
	if names := strings.Fields(screen[1]); !slices.Equal(names, []string{
		"mode", "owner", "size", "date", "age", "path↑",
	}) {
		t.Errorf("column names %q", screen[1])
	}

	owner := "tester:tester"
	if os.Getuid() == 0 {
		owner = "root:root"
	}

	for index, want := range map[int][]string{
		2: {tui.Reverse + "prw-------", owner, "-", "0m", fifoEntry},
		4: {"-rw-------", owner, "1", "0m", strayEntry},
	} {
		fields := strings.Fields(strings.TrimSuffix(screen[index], tui.Plain))
		if len(fields) != 7 || !slices.Equal([]string{fields[0], fields[1], fields[2], fields[5], fields[6]}, want) {
			t.Errorf("line %d %q; want %q", index, screen[index], want)
		}
	}

	// A broken link is red, and its note says why; the stray file above has no colour.
	if !strings.HasPrefix(screen[3], tui.Red) ||
		!strings.HasSuffix(screen[3], dangling+" -> missing  # broken"+tui.Plain) {
		t.Errorf("line 3 %q; want %s red and marked broken", screen[3], dangling)
	}

	press(t, list, tui.KeyEnd)

	screen = list.View(rows, columns)
	if !strings.Contains(screen[rows-footerLines-1], cacheOld+"/") {
		t.Errorf("after End the last path is not shown last:\n%s", strings.Join(screen, "\n"))
	}

	// A narrow terminal cuts the lines instead of wrapping them.
	for _, text := range list.View(rows, 30) {
		text = unstyled(text)
		if utf8.RuneCountInString(text) > 30 {
			t.Errorf("line of %d characters: %q", utf8.RuneCountInString(text), text)
		}
	}
}

// unstyled is a line of the list without the escape sequences around it: the cursor's and the colour of its path.
func unstyled(line string) string {
	for _, style := range []string{tui.Reverse, tui.Red, tui.Yellow} {
		line = strings.TrimPrefix(line, style)
	}

	return strings.TrimSuffix(line, tui.Plain)
}

func TestLineColor(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want  string
		hints []string
		kind  lostfiles.Type
	}{
		{hints: nil, kind: lostfiles.TypeBroken, want: tui.Red},
		{hints: []string{lostfiles.HintRecorded}, kind: lostfiles.TypeBroken, want: tui.Red},
		{hints: []string{lostfiles.HintConfigPending}, kind: lostfiles.TypeFile, want: tui.Yellow},
		{hints: []string{lostfiles.HintOrphanKeepFile, lostfiles.HintInUse}, kind: lostfiles.TypeDir, want: tui.Yellow},
		{hints: []string{lostfiles.HintUnknownOwner}, kind: lostfiles.TypeFile, want: tui.Yellow},
		{hints: []string{lostfiles.HintOrphanKeepFile}, kind: lostfiles.TypeFile, want: ""},
		{hints: nil, kind: lostfiles.TypeSymlink, want: ""},
	} {
		event := lostfiles.Event{
			Info: nil, Err: nil, Dir: nil, Path: "", Target: "", Reason: "", Hints: test.hints, OpenBy: nil,
			Kind: lostfiles.EventLost, Type: test.kind,
		}
		if got := lineColor(event); got != test.want {
			t.Errorf("lineColor(%v, %v) = %q; want %q", test.kind, test.hints, got, test.want)
		}
	}
}

func TestListShowsThePackagesOfTheDirectory(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	names := []string{"app-misc/a-1", "app-misc/b-2", "app-misc/c-3", "app-misc/d-4", "app-misc/e-5"}
	list.actions = &fakeActions{packagesOf: map[string][]string{"/etc": names}, refuse: "", removed: nil, excluded: nil}

	// The first path is /etc/fifo. The packages take a while to read, so the screen says so first.
	var working string

	list.Handle(t.Context(), "p", rows, func() { working = list.status })

	if working != "working: packages that use /etc/" {
		t.Errorf("status while reading %q", working)
	}

	want := []string{
		tui.Reverse + "glus lostfiles  5 packages use /etc/" + tui.Plain, "package", names[0], names[1], names[2],
		names[3], "1-4 of 5", packagesHelp,
	}
	if screen := list.View(rows, columns); !slices.Equal(screen, want) {
		t.Errorf("screen\n%q\nwant\n%q", screen, want)
	}

	press(t, list, tui.KeyEnd, tui.KeyUp, tui.KeyDown)

	if screen := list.View(rows, columns); screen[2] != names[1] || screen[rows-2] != "2-5 of 5" {
		t.Errorf("after End the last page is not shown: %q", screen)
	}

	// Back to the lost paths, on the same path; Ctrl-C leaves the list from the packages too.
	press(t, list, "q")

	if screen := list.View(rows, columns); list.packages != nil || !strings.Contains(screen[2], fifoEntry) {
		t.Errorf("q did not go back to the lost paths: %q", screen)
	}

	press(t, list, "p")

	if !list.Handle(t.Context(), tui.KeyInterrupt, rows, func() {}) {
		t.Error("Ctrl-C did not close the list")
	}
}

func TestListShowsNoPackages(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	packagesOf := map[string][]string{"/var/cache": {"app-misc/cache-1"}}
	list.actions = &fakeActions{packagesOf: packagesOf, refuse: "/usr/bin", removed: nil, excluded: nil}

	press(t, list, "p")

	if list.packages != nil || list.status != "no package uses /etc/" {
		t.Errorf("packages %v, status %q", list.packages, list.status)
	}

	// The last path is the lost directory /var/cache/old/: the packages are those of the directory itself, not of
	// /var/cache, which holds it.
	press(t, list, tui.KeyEnd, "p")

	if list.packages != nil || list.status != "no package uses "+cacheOld+"/" {
		t.Errorf("packages %v, status %q", list.packages, list.status)
	}

	press(t, list, tui.KeyHome)

	// /usr/bin/dangling, whose packages cannot be read.
	press(t, list, "j", "p")

	if list.packages != nil || list.status != "packages not read: "+errRefused.Error() {
		t.Errorf("packages %v, status %q", list.packages, list.status)
	}
}

func TestListMoves(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)

	for _, step := range []struct {
		key  string
		want int
	}{
		{key: tui.KeyUp, want: 0},
		{key: "j", want: 1},
		{key: tui.KeyDown, want: 2},
		{key: "k", want: 1},
		{key: tui.KeyPageDown, want: 5},
		{key: tui.KeyPageDown, want: 8},
		{key: tui.KeyPageUp, want: 4},
		{key: "g", want: 0},
		{key: "G", want: 8},
		{key: tui.KeyHome, want: 0},
	} {
		press(t, list, step.key)

		if list.cursor != step.want {
			t.Fatalf("after %q the cursor is at %d; want %d", step.key, list.cursor, step.want)
		}
	}

	for _, key := range []string{"q", tui.KeyEscape, tui.KeyInterrupt} {
		if !list.Handle(t.Context(), key, rows, func() {}) {
			t.Errorf("%q does not close the list", key)
		}
	}
}

// pathsInOrder are the lost paths of the fixture tree, as a walk of the tree lists them.
func pathsInOrder() []string {
	names := make([]string, 0, len(lostfilestest.Lost))

	for _, lost := range lostfilestest.Lost {
		_, name, _ := strings.Cut(lost, " ")
		name, _, _ = strings.Cut(name, " [")
		names = append(names, name)
	}

	return names
}

func TestListSorts(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)

	// By path at first: "/usr/bin/\xffname" after "/usr/bin/stray".
	byName := pathsInOrder()
	if !slices.Equal(paths(list), byName) {
		t.Fatalf("paths %q; want %q", paths(list), byName)
	}

	reversed := slices.Clone(byName)
	slices.Reverse(reversed)

	// The cursor stays on its path across orders.
	press(t, list, "j", "j")

	for _, step := range []struct {
		key, status, column string
		want                []string
	}{
		// 7, 5, 2 and 1 bytes, then those of none by path.
		{
			key: "s", status: "size, largest first", column: "size↓",
			want: []string{
				leftover, kernelBuild, oddName, strayEntry, fifoEntry, dangling, oldModules, pendingEntry, cacheOld,
			},
		},
		{
			key: "s", status: "size, smallest first", column: "size↑",
			want: []string{
				fifoEntry, dangling, oldModules, pendingEntry, cacheOld, strayEntry, oddName, kernelBuild, leftover,
			},
		},
		// Ties keep the order by path, also in reverse.
		{key: "o", status: "owner, A to Z", column: "owner↑", want: byName},
		{key: "o", status: "owner, Z to A", column: "owner↓", want: byName},
		{key: "n", status: "path, A to Z", column: "path↑", want: byName},
		{key: "n", status: "path, Z to A", column: "path↓", want: reversed},
	} {
		press(t, list, step.key)

		if list.status != "sorted by "+step.status || !slices.Equal(paths(list), step.want) ||
			!slices.Contains(strings.Fields(list.View(rows, columns)[1]), step.column) ||
			list.items[list.cursor].event.Path != strayEntry {
			t.Errorf("after %q: %q, %q, cursor on %s; want %q", step.key, list.status, paths(list),
				list.items[list.cursor].event.Path, step.want)
		}
	}
}

func TestListSortsByDate(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	now := time.Now()

	// A directory counts with the newest change below it: /var/cache/old holds a new file.
	for name, ago := range map[string]time.Duration{
		strayEntry: 3 * 24 * time.Hour, fifoEntry: 2 * time.Hour, cacheOld: 5 * 24 * time.Hour,
	} {
		err := os.Chtimes(filepath.Join(dir, name), now.Add(-ago), now.Add(-ago))
		if err != nil {
			t.Fatal(err)
		}
	}

	list, _, _ := scanList(t, dir, mountinfo)

	// The newest first: the two old paths last, with their ages.
	press(t, list, "t")

	last := len(list.items) - 1
	if got := paths(list)[last-1:]; !slices.Equal(got, []string{fifoEntry, strayEntry}) ||
		list.status != "sorted by date, newest first" {
		t.Errorf("by date: %q, %q", list.status, paths(list))
	}

	for index, want := range map[int]string{last - 1: "2h", last: "3d"} {
		if fields := strings.Fields(list.line(list.items[index])); fields[5] != want {
			t.Errorf("line %q; want the age %s", list.line(list.items[index]), want)
		}
	}

	press(t, list, "t")

	if got := paths(list)[:2]; !slices.Equal(got, []string{strayEntry, fifoEntry}) {
		t.Errorf("oldest first: %q", paths(list))
	}
}

func TestListSortsByOwner(t *testing.T) {
	t.Parallel()

	// Paths given out of order are listed in order all the same.
	dir, mountinfo := lostfilestest.Tree(t)
	list, _, _ := scanList(t, dir, mountinfo, "/var", "/usr/bin")

	if want := []string{dangling, strayEntry, oddName, cacheOld}; !slices.Equal(paths(list), want) {
		t.Fatalf("paths %q; want %q", paths(list), want)
	}

	// Every owner of the tree is the same: tell two apart.
	list.items[1].owner, list.items[2].owner = "zz:zz", "aa:aa"

	press(t, list, "o")

	if want := []string{oddName, dangling, cacheOld, strayEntry}; !slices.Equal(paths(list), want) {
		t.Errorf("by owner: %q; want %q", paths(list), want)
	}
}

func TestComparePaths(t *testing.T) {
	t.Parallel()

	// Each pair in order, and reversed.
	for _, test := range []struct {
		one, other string
		want       int
	}{
		{one: "/a/b", other: "/a-b", want: -1},
		{one: "/c", other: "/c/d", want: -1},
		{one: "/e/f", other: "/e/g", want: -1},
		{one: "/h", other: "/h", want: 0},
	} {
		if got, back := comparePaths(test.one, test.other), comparePaths(test.other, test.one); got != test.want ||
			back != -test.want {
			t.Errorf("comparePaths(%q, %q) = %d, reversed %d; want %d", test.one, test.other, got, back, test.want)
		}
	}
}

func TestListDeletesAfterAYes(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	actions := &fakeActions{packagesOf: nil, refuse: cacheOld, removed: nil, excluded: nil}
	list.actions = actions

	// Down to /usr/share/foo/leftover, the seventh path.
	press(t, list, "j", "j", "j", "j", "j", "j", "d")

	if !strings.Contains(list.status, "Delete "+leftover+"/ (dir, 3 entries, 7)? y/N") {
		t.Fatalf("question %q", list.status)
	}

	press(t, list, "n")

	if list.status != "cancelled" || len(actions.removed) > 0 {
		t.Fatalf("after n: %q, removed %q", list.status, actions.removed)
	}

	drawn := 0

	press(t, list, tui.KeyDelete)

	if list.Handle(t.Context(), "y", rows, func() { drawn++ }) || drawn != 1 {
		t.Fatalf("y closed the list or did not redraw before the deletion (%d)", drawn)
	}

	if !slices.Equal(actions.removed, []string{leftover}) || slices.Contains(paths(list), leftover) ||
		list.status != "deleted "+leftover+"/" || list.removed != 1 || list.freed != 7 {
		t.Fatalf("after y: %q, removed %q, %d (%d bytes)", list.status, actions.removed, list.removed, list.freed)
	}

	// A refused deletion keeps the path and tells why.
	press(t, list, "G", "d", "y")

	if !strings.HasPrefix(list.status, "not deleted: refused") || !slices.Contains(paths(list), cacheOld) {
		t.Errorf("refused deletion: %q, paths %q", list.status, paths(list))
	}
}

// With the question off, d deletes at once, after redrawing the screen, and the key help says so.
func TestListDeletesAtOnce(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t, atOnceFlag)
	actions := &fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil}
	list.actions = actions

	lines := list.View(rows, columns)
	if help := unstyled(lines[len(lines)-1]); !strings.Contains(help, "d: delete at once") {
		t.Fatalf("key help %q", help)
	}

	// Down to /usr/share/foo/leftover, the seventh path.
	press(t, list, "j", "j", "j", "j", "j", "j")

	drawn := 0

	if list.Handle(t.Context(), "d", rows, func() { drawn++ }) || drawn != 1 || list.pending != nil {
		t.Fatalf("d closed the list, asked, or did not redraw before the deletion (%d)", drawn)
	}

	if !slices.Equal(actions.removed, []string{leftover}) || slices.Contains(paths(list), leftover) ||
		list.status != "deleted "+leftover+"/" || list.removed != 1 {
		t.Fatalf("after d: %q, removed %q, %d", list.status, actions.removed, list.removed)
	}
}

func TestListExcludes(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t, "--expand")
	actions := &fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil}
	list.actions = actions

	// /usr/bin/dangling, a file: excluded at once.
	press(t, list, "j", "x")

	// /usr/share/foo/leftover, a directory listed with its contents: the pattern ends in "/", and the contents go
	// with it.
	for list.items[list.cursor].event.Path != leftover {
		press(t, list, "j")
	}

	press(t, list, "x")

	// The directory of /var/cache/old/data asks first.
	press(t, list, "G", "X")

	if !strings.Contains(list.status, "Exclude /var/cache/old/ and everything below it") {
		t.Fatalf("question %q", list.status)
	}

	press(t, list, "y")

	want := []string{dangling, leftover + "/", cacheOld + "/"}
	if !slices.Equal(actions.excluded, want) {
		t.Errorf("excluded %q; want %q", actions.excluded, want)
	}

	for _, name := range paths(list) {
		if name == dangling || strings.HasPrefix(name, leftover) || strings.HasPrefix(name, cacheOld) {
			t.Errorf("%s is still listed", name)
		}
	}

	// A root wider than the screen does not hide the count.
	list.root = strings.Repeat("/root", columns)

	if list.excluded != 3 || !strings.Contains(list.View(rows, columns)[0], "excluded 3") {
		t.Errorf("excluded count %d", list.excluded)
	}
}

func TestLiteralPattern(t *testing.T) {
	t.Parallel()

	if got := literalPattern(`/a*b/c?[d]\e`); got != `/a\*b/c\?\[d]\\e` {
		t.Errorf("literalPattern() = %q", got)
	}
}

// TestInteractiveDeletesAndExcludesForReal runs --interactive on the fixture tree with the real actions.
func TestSystemActionsPackages(t *testing.T) {
	t.Parallel()

	_, root, scanner := fixtureList(t)

	// bash records /bin, which is /usr/bin, and baselayout the link /bin to it.
	names, err := systemActions{scanner: scanner, root: root}.packages(t.Context(), "/usr/bin")
	if err != nil || !slices.Equal(names, []string{"app-shells/bash-5.2_p37", "sys-apps/baselayout-2.18"}) {
		t.Errorf("packages of /usr/bin = %q, %v", names, err)
	}
}

func TestInteractiveDeletesAndExcludesForReal(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Dir(t, dir, "/etc/portage")

	// Down to /usr/bin/stray, delete it; the cursor is then on the next path. Down to /usr/lib/modules/5.0.0-old,
	// exclude it; the kernel tree is recorded, so its deletion is refused; quit.
	term := tuitest.New(rows, columns, "jj", "d", "y", "j", "x", "jj", "\x1b[3~", "y", "q")

	var stdout, stderr bytes.Buffer

	opts, err := parse([]string{rootFlag, dir, "--interactive"})
	if err != nil {
		t.Fatal(err)
	}

	opts.mountInfo = mountinfo
	opts.console = func() (tui.Console, error) { return term, nil }

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	files, err := loadRules(root, opts)
	if err != nil {
		t.Fatal(err)
	}

	scanner, err := lostfiles.New(t.Context(), config(root, files, opts))
	if err != nil {
		t.Fatal(err)
	}

	status := browse(t.Context(), scanner, root, opts, &stderr, systemActions{scanner: scanner, root: root})

	if status != cli.ExitFound || !term.Started || !term.Closed || stdout.Len() > 0 {
		t.Fatalf("browse = %d, started %t, closed %t\n%s", status, term.Started, term.Closed, stderr.String())
	}

	_, err = root.Lstat(strayEntry)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s still exists: %v", strayEntry, err)
	}

	content, err := root.ReadFile(settingsFile)
	if err != nil || string(content) != "exclude:\n  - /usr/lib/modules/5.0.0-old/\n" {
		t.Errorf("settings %q, %v", content, err)
	}

	if !strings.Contains(term.Screen.String(), "not deleted: /usr/src/linux-6.6.2-gentoo: not lost: recorded by") {
		t.Error("the refused deletion is not explained on the screen")
	}

	if !strings.HasSuffix(stderr.String(), "glus lostfiles: deleted 1 paths (1), excluded 1, 7 lost paths left\n") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestInteractiveNeedsATerminal(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)

	var stdout, stderr bytes.Buffer

	// The tests run without a controlling terminal, or with one that is not theirs; either way the opener is
	// replaced, so the scan never draws on it.
	opts, err := parse([]string{rootFlag, dir, "-i"})
	if err != nil {
		t.Fatal(err)
	}

	opts.mountInfo = mountinfo
	opts.console = func() (tui.Console, error) { return nil, tui.ErrNoTerminal }

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	scanner, err := lostfiles.New(t.Context(), config(root, nil, opts))
	if err != nil {
		t.Fatal(err)
	}

	status := browse(
		t.Context(),
		scanner,
		root,
		opts,
		&stderr,
		&fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil},
	)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), "--interactive needs a terminal") ||
		stdout.Len() > 0 {
		t.Errorf("browse without a terminal = %d, %q", status, stderr.String())
	}

	for _, args := range [][]string{{"-i", "--json"}, {"-i", "-0"}, {"-i", "--long"}, {"-i", explainFlag, "/x"}} {
		_, err := parse(args)
		if !errors.Is(err, errUsage) {
			t.Errorf("parse(%q) = %v; want a usage error", args, err)
		}
	}
}
