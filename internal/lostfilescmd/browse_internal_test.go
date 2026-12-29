package lostfilescmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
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

const (
	// idleNote is what a service that does not run names of leftover.
	idleNote   = "/etc/init.d/foo:2 names " + leftover + ", but foo is neither started nor in a runlevel"
	idleHeader = leftover + ": deleted, named by services that do not run:"
)

// fakeActions records what the list asks for, and fails the paths of refuse. packagesOf are those of each directory,
// contents the files that read gives and write replaces, and unused what names each deleted path in services that
// do not run.
type fakeActions struct {
	packagesOf map[string][]string
	contents   map[string]string
	unused     map[string][]string
	refuse     string
	removed    []string
	excluded   []string
}

func (f *fakeActions) remove(_ context.Context, event lostfiles.Event) ([]string, error) {
	if event.Path == f.refuse {
		return nil, errRefused
	}

	f.removed = append(f.removed, event.Path)

	return f.unused[event.Path], nil
}

func (f *fakeActions) exclude(pattern string) (bool, error) {
	f.excluded = append(f.excluded, pattern)

	return true, nil
}

func (f *fakeActions) read(event lostfiles.Event) ([]byte, error) {
	if event.Path == f.refuse {
		return nil, errRefused
	}

	return []byte(f.contents[event.Path]), nil
}

// write gives the information of a file of the new content.
func (f *fakeActions) write(event lostfiles.Event, content []byte) (fs.FileInfo, error) {
	if event.Path == f.refuse {
		return nil, errRefused
	}

	f.contents[event.Path] = string(content)

	return infoOf(content)
}

// infoOf is the information of a file that holds content.
func infoOf(content []byte) (fs.FileInfo, error) {
	file := &fstest.MapFile{Data: content, Mode: 0, ModTime: time.Time{}, Sys: nil}

	info, err := fs.Stat(fstest.MapFS{"file": file}, "file")
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}

	return info, nil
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

	root := vdbtest.Root(t, dir)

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
	list.actions = &fakeActions{
		packagesOf: map[string][]string{"/etc": names},
		refuse:     "",
		removed:    nil,
		excluded:   nil,
		contents:   nil,
		unused:     nil,
	}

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

	if screen := list.View(rows, columns); list.page != nil || !strings.Contains(screen[2], fifoEntry) {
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
	list.actions = &fakeActions{
		packagesOf: packagesOf,
		refuse:     "/usr/bin",
		removed:    nil,
		excluded:   nil,
		unused:     nil,
		contents:   nil,
	}

	press(t, list, "p")

	if list.page != nil || list.status != "no package uses /etc/" {
		t.Errorf("page %v, status %q", list.page, list.status)
	}

	// The last path is the lost directory /var/cache/old/: the packages are those of the directory itself, not of
	// /var/cache, which holds it.
	press(t, list, tui.KeyEnd, "p")

	if list.page != nil || list.status != "no package uses "+cacheOld+"/" {
		t.Errorf("page %v, status %q", list.page, list.status)
	}

	press(t, list, tui.KeyHome)

	// /usr/bin/dangling, whose packages cannot be read.
	press(t, list, "j", "p")

	if list.page != nil || list.status != "packages not read: "+errRefused.Error() {
		t.Errorf("page %v, status %q", list.page, list.status)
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
	actions := &fakeActions{packagesOf: nil, refuse: cacheOld, removed: nil, excluded: nil, unused: nil, contents: nil}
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
}

// A deletion that services which do not run name tells what they name, on a page that q leaves.
func TestListTellsWhatNamesADeletedPath(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	list.actions = &fakeActions{
		packagesOf: nil, refuse: "", removed: nil, excluded: nil, unused: map[string][]string{leftover: {idleNote}},
		contents: nil,
	}

	// Down to /usr/share/foo/leftover, the seventh path.
	press(t, list, "j", "j", "j", "j", "j", "j", "d", "y")

	status := "deleted " + leftover + "/, named by services that do not run"
	if list.status != status || slices.Contains(paths(list), leftover) || list.page == nil ||
		list.page.header != "glus lostfiles  "+status ||
		!slices.Equal(list.page.lines, []string{idleHeader, "  " + idleNote}) {
		t.Fatalf("after y: %q, paths %q, page %+v", list.status, paths(list), list.page)
	}

	press(t, list, "q")

	if list.page != nil {
		t.Error("q left the page of the deletion open")
	}
}

// A refused deletion keeps the path and tells why, on a page that q leaves.
func TestListTellsWhyADeletionIsRefused(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	list.actions = &fakeActions{
		packagesOf: nil,
		refuse:     cacheOld,
		removed:    nil,
		excluded:   nil,
		unused:     nil,
		contents:   nil,
	}

	press(t, list, "G", "d", "y")

	if !strings.HasPrefix(list.status, "not deleted: refused") || !slices.Contains(paths(list), cacheOld) ||
		list.page == nil || list.page.header != "glus lostfiles  not deleted: "+cacheOld+"/" ||
		!slices.Equal(list.page.lines, []string{errRefused.Error()}) {
		t.Fatalf("refused deletion: %q, paths %q, page %+v", list.status, paths(list), list.page)
	}

	press(t, list, "q")

	if list.page != nil {
		t.Error("q left the page of the refused deletion open")
	}
}

func TestListTellsEveryUseOfARefusedPath(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	used := &lostfiles.UseError{
		Path:    leftover,
		Reasons: []string{"held open by bash (pid 200)", "/etc/conf.d/foo:1 names " + leftover + "/one"},
	}

	list.showDeletions("2 of 2 paths not deleted", []error{used, errRefused}, nil)

	screen := list.View(rows, columns)
	want := []string{
		leftover + ": in use:", "  held open by bash (pid 200)", "  /etc/conf.d/foo:1 names " + leftover + "/one",
		errRefused.Error(),
	}

	if !strings.Contains(screen[0], "2 of 2 paths not deleted") || screen[1] != "why" ||
		!slices.Equal(screen[headerLines:headerLines+len(want)], want) || screen[len(screen)-1] != refusedHelp {
		t.Errorf("page of the refused paths:\n%s", strings.Join(screen, "\n"))
	}
}

// With the question off, d deletes at once, after redrawing the screen, and the key help says so.
func TestListDeletesAtOnce(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t, atOnceFlag)
	actions := &fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil, unused: nil, contents: nil}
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

// reversed are the lines of the list that show as the cursor does.
func reversed(list *browser) []int {
	var lines []int

	for index, line := range list.View(rows, columns) {
		if index > 0 && strings.HasPrefix(line, tui.Reverse) {
			lines = append(lines, index)
		}
	}

	return lines
}

func TestListSelectsWithShift(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	list.actions = &fakeActions{packagesOf: nil, contents: nil, refuse: "", removed: nil, excluded: nil, unused: nil}

	// From /etc/fifo down to /usr/bin/stray: three paths, which show as the cursor does.
	press(t, list, tui.KeyShiftDown, tui.KeyShiftDown)

	if list.status != "3 paths selected, 1: d deletes them, another key unselects them" ||
		!slices.Equal(reversed(list), []int{2, 3, 4}) {
		t.Fatalf("after Shift-↓ twice: %q, reversed lines %v", list.status, reversed(list))
	}

	// Back up with Shift, the selection shrinks; a key without Shift ends it.
	press(t, list, tui.KeyShiftUp)

	if !slices.Equal(reversed(list), []int{2, 3}) {
		t.Fatalf("after Shift-↑: reversed lines %v", reversed(list))
	}

	press(t, list, "j")

	if list.anchor != -1 || list.status != "" || !slices.Equal(reversed(list), []int{4}) {
		t.Fatalf("after j: anchor %d, %q, reversed lines %v", list.anchor, list.status, reversed(list))
	}

	// Shift with a page, Home and End; sorting ends the selection too.
	press(t, list, tui.KeyShiftPageDown)

	if first, last := list.selection(); first != 2 || last != 6 {
		t.Fatalf("after Shift-PgDn the selection is %d-%d", first, last)
	}

	press(t, list, tui.KeyShiftEnd, tui.KeyShiftHome)

	if first, last := list.selection(); first != 0 || last != 2 || list.status[:7] != "3 paths" {
		t.Fatalf("after Shift-End and Shift-Home the selection is %d-%d: %q", first, last, list.status)
	}

	press(t, list, "s")

	if list.anchor != -1 || !strings.HasPrefix(list.status, "sorted by size") {
		t.Fatalf("after s: anchor %d, %q", list.anchor, list.status)
	}
}

func TestListDeletesTheSelection(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	unused := map[string][]string{leftover: {idleNote}}
	actions := &fakeActions{
		packagesOf: nil, contents: nil, refuse: kernelBuild, removed: nil, excluded: nil, unused: unused,
	}
	list.actions = actions

	// From /usr/bin/\xffname a page down, to the kernel tree, which is refused: d asks once for the five paths. A
	// service that does not run names the leftovers.
	press(t, list, "j", "j", "j", tui.KeyShiftPageDown, "d")

	if list.pending == nil || !strings.Contains(list.status, "Delete the 5 selected paths, ") ||
		!slices.Equal(reversed(list), []int{2, 3, 4, 5}) {
		t.Fatalf("d did not ask, or the selection is not shown: %q, reversed lines %v", list.status, reversed(list))
	}

	drawn := 0

	if list.Handle(t.Context(), "y", rows, func() { drawn++ }) || drawn != 6 {
		t.Fatalf("y closed the list, or did not show each deletion (%d)", drawn)
	}

	want := []string{oddName, oldModules, pendingEntry, leftover}
	if !slices.Equal(actions.removed, want) || list.removed != 4 || list.anchor != -1 ||
		list.status != "deleted 4 of 5 paths; not deleted: "+errRefused.Error() || list.page == nil ||
		list.page.header != "glus lostfiles  1 of 5 paths not deleted" ||
		!slices.Equal(list.page.lines, []string{errRefused.Error(), idleHeader, "  " + idleNote}) {
		t.Fatalf("after y: removed %q (%d), %q, page %+v", actions.removed, list.removed, list.status, list.page)
	}

	// The kernel tree, left on the list, takes the place of the first deleted path.
	if list.items[list.cursor].event.Path != kernelBuild {
		t.Fatalf("cursor on %s", list.items[list.cursor].event.Path)
	}
}

// A selected link goes before the unit that it leads to, here through the link /lib, and before the directory of the
// unit, whatever the order of the list.
func TestListDeletesAServiceLinkBeforeItsUnit(t *testing.T) {
	t.Parallel()

	// From Z to A, the unit comes first; from the oldest, its directory.
	for _, order := range [][]string{{"n", "g"}, {"t", "t", "g"}} {
		dir, mountinfo := lostfilestest.Tree(t)
		vdbtest.File(t, dir, "/usr/lib/systemd/system/old.service", "[Service]\nExecStart=/bin/true\n")
		vdbtest.Link(t, dir, "/etc/systemd/system/multi-user.target.wants/old.service",
			"/lib/systemd/system/old.service")

		list, root, scanner := scanList(t, dir, mountinfo, "--expand", "--no-default-rules", "/etc/systemd",
			"/usr/lib/systemd")
		list.actions = systemActions{scanner: scanner, root: root}

		press(t, list, order...)
		press(t, list, tui.KeyShiftEnd, "d", "y")

		if list.status != "deleted 5 paths" {
			t.Errorf("in the order %q: %q", order, list.status)
		}
	}
}

// With --expand, the paths that a directory holds are selected with it, and go with it.
func TestListDeletesADirectoryWithItsSelectedContents(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t, "--expand")
	actions := &fakeActions{packagesOf: nil, contents: nil, refuse: "", removed: nil, excluded: nil, unused: nil}
	list.actions = actions

	for list.items[list.cursor].event.Path != leftover {
		press(t, list, "j")
	}

	left := len(list.items) - 4

	press(t, list, tui.KeyShiftDown, tui.KeyShiftDown, tui.KeyShiftDown, "d", "y")

	if !slices.Equal(actions.removed, []string{leftover}) || list.status != "deleted 4 paths" ||
		list.removed != 4 || list.freed != 7 || list.page != nil || len(list.items) != left {
		t.Errorf("deleted %q (%d), %q, %d left; want %s alone, for its 4 paths, and %d left", actions.removed,
			list.removed, list.status, len(list.items), leftover, left)
	}
}

func TestListAsksForTheSelection(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	actions := &fakeActions{packagesOf: nil, contents: nil, refuse: "", removed: nil, excluded: nil, unused: nil}
	list.actions = actions

	// A selection that n cancels is gone; one of a single path asks as d alone does.
	press(t, list, "j", tui.KeyShiftDown, "d", "n")

	if list.anchor != -1 || list.status != "cancelled" || actions.removed != nil {
		t.Fatalf("after n: anchor %d, %q, removed %q", list.anchor, list.status, actions.removed)
	}

	press(t, list, tui.KeyHome, tui.KeyShiftUp, "d")

	if !strings.Contains(list.status, "Delete "+fifoEntry+" (special)? y/N") {
		t.Fatalf("a selection of one path: %q", list.status)
	}

	// When the list does not ask, d deletes the selection at once.
	press(t, list, "n", "c", tui.KeyShiftDown, "d")

	if list.pending != nil || list.status != "deleted 2 paths" ||
		!slices.Equal(actions.removed, []string{fifoEntry, dangling}) {
		t.Fatalf("at once: %q, removed %q", list.status, actions.removed)
	}
}

func TestListSwitchesTheQuestion(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	actions := &fakeActions{packagesOf: nil, contents: nil, refuse: "", removed: nil, excluded: nil, unused: nil}
	list.actions = actions

	keyLine := func() string {
		lines := list.View(rows, columns)

		return lines[len(lines)-1]
	}

	if !strings.Contains(keyLine(), "d: delete  c: stop asking") {
		t.Fatalf("key line %q", keyLine())
	}

	press(t, list, "c")

	if list.status != "d deletes at once, without asking" ||
		!strings.Contains(keyLine(), "d: delete at once  c: ask first") {
		t.Fatalf("after c: %q, key line %q", list.status, keyLine())
	}

	// Down to /usr/bin/stray, which d deletes at once.
	press(t, list, "j", "j", "d")

	if list.pending != nil || !slices.Equal(actions.removed, []string{strayEntry}) {
		t.Fatalf("d asked, or deleted %q", actions.removed)
	}

	press(t, list, "c", "d")

	if list.pending == nil || len(actions.removed) != 1 {
		t.Fatalf("after c again, d did not ask: %q, deleted %q", list.status, actions.removed)
	}
}

func TestListShowsTheKeys(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)

	// ?, h and F1 show the keys, and go back to the lost paths, as q and Escape do.
	for _, keys := range [][2]string{{"?", "?"}, {"h", "q"}, {tui.KeyHelp, tui.KeyEscape}} {
		press(t, list, keys[0])

		want := []string{
			tui.Reverse + "glus lostfiles  keys" + tui.Plain, "key" + strings.Repeat(" ", 12) + "action",
			"↑ ↓ k j" + strings.Repeat(" ", 8) + "move one line",
		}
		if screen := list.View(rows, columns); !slices.Equal(screen[:3], want) || screen[rows-1] != helpPageHelp {
			t.Fatalf("after %q:\n%q\nwant\n%q", keys[0], screen, want)
		}

		press(t, list, keys[1])

		if screen := list.View(rows, columns); list.page != nil || !strings.Contains(screen[2], fifoEntry) {
			t.Fatalf("%q did not go back to the lost paths: %q", keys[1], screen)
		}
	}

	// The keys scroll; the last ones are those of the editor.
	press(t, list, "?", tui.KeyEnd)

	if screen := list.View(rows, columns); screen[rows-2] != "21-24 of 24" ||
		!strings.HasPrefix(screen[rows-3], "Esc Ctrl-C     leave the editor") {
		t.Fatalf("after End: %q", screen)
	}

	if !list.Handle(t.Context(), tui.KeyInterrupt, rows, func() {}) {
		t.Error("Ctrl-C did not close the list")
	}
}

func TestListEditsATextFile(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	contents := map[string]string{strayEntry: "x\n"}
	list.actions = &fakeActions{
		packagesOf: nil,
		contents:   contents,
		refuse:     "",
		removed:    nil,
		excluded:   nil,
		unused:     nil,
	}

	// /usr/bin/stray opens in the editor, where q is a letter. Ctrl-S saves; the list takes the new file for the one
	// the scan saw, and Escape goes back to it.
	press(t, list, "j", "j", tui.KeyEnter)

	header := tui.Reverse + "glus lostfiles  edit  line 1/2, column 1  " + strayEntry + tui.Plain

	screen := list.View(rows, columns)
	if list.editor == nil || screen[0] != header || screen[1] != tui.Reverse+"x"+tui.Plain {
		t.Fatalf("editor %q", screen)
	}

	press(t, list, tui.KeyEnd, "q", tui.KeySave)

	if contents[strayEntry] != "xq\n" || list.items[2].event.Info.Size() != 3 {
		t.Fatalf("saved %q, size %d", contents[strayEntry], list.items[2].event.Info.Size())
	}

	press(t, list, tui.KeyEscape)

	screen = list.View(rows, columns)
	if list.editor != nil || list.status != "saved "+strayEntry || !strings.Contains(screen[4], strayEntry) {
		t.Fatalf("after Escape: %q, %q", list.status, screen)
	}
}

// Enter opens no path but a file, of text, valid UTF-8 without NUL bytes, that is not too large and can be read.
func TestListEditsOnlyTextFiles(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t)
	contents := map[string]string{}
	list.actions = &fakeActions{
		packagesOf: nil,
		contents:   contents,
		refuse:     pendingEntry,
		removed:    nil,
		excluded:   nil,
		unused:     nil,
	}

	large, err := infoOf(make([]byte, 2*maxEditBytes))
	if err != nil {
		t.Fatal(err)
	}

	list.items[2].event.Info = large
	notText := "not a text file: " + displayName(list.items[3].event)

	// down is the number of lines from /etc/fifo to the path, and text what oddName holds.
	for _, test := range []struct {
		text, want string
		down       int
	}{
		{text: "", down: 0, want: "not a file to edit: " + fifoEntry + " (special)"},
		{text: "", down: 1, want: "not a file to edit: " + dangling + " (broken)"},
		{
			text: "", down: 2,
			want: "too large to edit: " + strayEntry + " holds " + cli.Human(2*maxEditBytes) + ", over " +
				cli.Human(maxEditBytes),
		},
		{text: "\xff", down: 3, want: notText},
		{text: "a\x00b", down: 3, want: notText},
		{text: "", down: 5, want: "not read: " + errRefused.Error()},
	} {
		contents[oddName] = test.text

		press(t, list, tui.KeyHome)

		for range test.down {
			press(t, list, "j")
		}

		press(t, list, tui.KeyEnter)

		if list.editor != nil || list.status != test.want {
			t.Errorf("Enter %d lines down: %q; want %q", test.down, list.status, test.want)
		}
	}
}

func TestSystemActionsReadAndWrite(t *testing.T) {
	t.Parallel()

	list, root, scanner := fixtureList(t)
	actions := systemActions{scanner: scanner, root: root}
	event := list.items[2].event

	content, err := actions.read(event)
	if err != nil || string(content) != "x" {
		t.Fatalf("read %s = %q, %v", strayEntry, content, err)
	}

	info, err := actions.write(event, []byte("new\n"))
	if err != nil || info.Size() != 4 || info.Mode() != event.Info.Mode() {
		t.Fatalf("write %s = %v, %v; want 4 bytes of mode %v", strayEntry, info, err, event.Info.Mode())
	}

	content, err = root.ReadFile(strayEntry)
	if err != nil || string(content) != "new\n" {
		t.Fatalf("%s holds %q, %v", strayEntry, content, err)
	}

	// The file that the scan saw is gone: what read and write take for it is refused.
	_, err = actions.read(event)
	if !errors.Is(err, lostfiles.ErrChanged) {
		t.Errorf("read of a replaced file: %v", err)
	}

	_, err = actions.write(event, nil)
	if !errors.Is(err, lostfiles.ErrChanged) {
		t.Errorf("write of a replaced file: %v", err)
	}

	// With what write returned, the new file counts as the one the scan saw: a deletion is not refused.
	event.Info = info

	_, err = actions.remove(t.Context(), event)
	if err != nil {
		t.Errorf("remove after write: %v", err)
	}

	// The link /usr/bin/dangling is not followed.
	_, err = actions.read(list.items[1].event)
	if err == nil {
		t.Error("read followed a link")
	}
}

func TestListExcludes(t *testing.T) {
	t.Parallel()

	list, _, _ := fixtureList(t, "--expand")
	actions := &fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil, unused: nil, contents: nil}
	list.actions = actions

	// /usr/bin/dangling, a broken link, which a scan reports all the same: not excluded.
	press(t, list, "j", "x")

	if list.status != "not excluded: a scan reports a broken link even where a rule hides it" ||
		len(actions.excluded) != 0 || !slices.Contains(paths(list), dangling) {
		t.Fatalf("x on a broken link: status %q, excluded %q", list.status, actions.excluded)
	}

	// /usr/bin/stray, a file: excluded at once.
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

	want := []string{strayEntry, leftover + "/", cacheOld + "/"}
	if !slices.Equal(actions.excluded, want) {
		t.Errorf("excluded %q; want %q", actions.excluded, want)
	}

	for _, name := range paths(list) {
		if name == strayEntry || strings.HasPrefix(name, leftover) || strings.HasPrefix(name, cacheOld) {
			t.Errorf("%s is still listed", name)
		}
	}

	// A root wider than the screen does not hide the count.
	list.root = strings.Repeat("/root", columns)

	if list.excluded != 3 || !strings.Contains(list.View(rows, columns)[0], "excluded 3") {
		t.Errorf("excluded count %d", list.excluded)
	}
}

// Trigger: X on a lost file of a directory of /etc that also holds a broken link, as the link of a service that is
// gone: a scan reports the link even where a rule hides the directory, but it left the list, which ended with status 0.
func TestListKeepsTheBrokenLinksOfAnExcludedDirectory(t *testing.T) {
	t.Parallel()

	const link, file = "/etc/own/gone.service", "/etc/own/notes"

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Link(t, dir, link, "/usr/lib/systemd/system/gone.service")
	vdbtest.File(t, dir, file, "")
	vdbtest.Link(t, dir, "/usr/share/own/gone", "missing")
	vdbtest.File(t, dir, "/usr/share/own/notes", "")

	list, _, _ := scanList(t, dir, mountinfo, "--expand")
	list.actions = &fakeActions{
		packagesOf: nil, refuse: "", removed: nil, excluded: nil, unused: nil, contents: nil,
	}

	for _, name := range []string{file, "/usr/share/own/notes"} {
		list.cursor = slices.Index(paths(list), name)
		press(t, list, "X", "y")
	}

	want, _, _ := scanList(t, dir, mountinfo, "--expand", "-e", "/etc/own/", "-e", "/usr/share/own/")
	if got := paths(list); !slices.Equal(got, paths(want)) {
		t.Errorf("list %q; want %q, what a scan with the exclusions reports", got, paths(want))
	}
}

func TestLiteralPattern(t *testing.T) {
	t.Parallel()

	if got := literalPattern(`/a*b/c?[d]\e`); got != `/a\*b/c\?\[d]\\e` {
		t.Errorf("literalPattern() = %q", got)
	}
}

func TestSystemActionsPackages(t *testing.T) {
	t.Parallel()

	_, root, scanner := fixtureList(t)

	// bash records /bin, which is /usr/bin, and baselayout the link /bin to it.
	names, err := systemActions{scanner: scanner, root: root}.packages(t.Context(), "/usr/bin")
	if err != nil || !slices.Equal(names, []string{"app-shells/bash-5.2_p37", "sys-apps/baselayout-2.18"}) {
		t.Errorf("packages of /usr/bin = %q, %v", names, err)
	}
}

// TestInteractiveDeletesAndExcludesForReal runs --interactive on the fixture tree with the real actions.
func TestInteractiveDeletesAndExcludesForReal(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Dir(t, dir, "/etc/portage")

	// Down to /usr/bin/stray, edit it to "xyz" and save, leave the editor, and delete it: the list takes the saved
	// file for the one the scan saw. The cursor is then on the next path. Down to /usr/lib/modules/5.0.0-old,
	// exclude it; the kernel tree is recorded, so its deletion is refused; quit.
	term := tuitest.New(rows, columns, "jj", "\r", "\x1b[F", "yz", "\x13", "\x1b", "d", "y", "j", "x", "jj",
		"\x1b[3~", "y", "q")

	var stdout, stderr bytes.Buffer

	opts, err := parse([]string{rootFlag, dir, "--interactive"})
	if err != nil {
		t.Fatal(err)
	}

	opts.mountInfo = mountinfo
	opts.console = term.Opener()

	root := vdbtest.Root(t, dir)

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

	content, err := root.ReadFile(gentooSettings)
	if err != nil || string(content) != "exclude:\n  - /usr/lib/modules/5.0.0-old/\n" {
		t.Errorf("settings %q, %v", content, err)
	}

	if !strings.Contains(term.Screen.String(), "not deleted: /usr/src/linux-6.6.2-gentoo: not lost: recorded by") {
		t.Error("the refused deletion is not explained on the screen")
	}

	if !strings.HasSuffix(stderr.String(), "glus lostfiles: deleted 1 path (3), excluded 1, 7 lost paths left\n") {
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
	opts.console = tuitest.NoTerminal()

	root := vdbtest.Root(t, dir)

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
		&fakeActions{packagesOf: nil, refuse: "", removed: nil, excluded: nil, unused: nil, contents: nil},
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
