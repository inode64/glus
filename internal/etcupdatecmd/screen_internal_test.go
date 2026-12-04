package etcupdatecmd

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/portagetest"
)

// screenOf is the list of the updates of a system, none merged yet.
func screenOf(t *testing.T, tree *portagetest.Tree) *screen {
	t.Helper()

	root := tree.Root()
	updater := etcupdate.New(root, []string{"/etc"}, []string{"/etc/env.d"})

	updates, err := updater.Find(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	report := &reporter{out: io.Discard, stderr: io.Discard, names: tui.ReadOwners(root), problems: 0, automerged: 0}

	return &screen{
		updater: updater, pending: nil, open: nil, names: report.names, root: tree.Dir, status: "",
		entries: report.prepare(updater, updates, false), lines: nil, starts: nil, cursor: 0, offset: 0, scroll: 0,
		block: 0, automerged: 0, replaced: 0, merged: 0, discarded: 0,
	}
}

func press(t *testing.T, list *screen, keys ...string) {
	t.Helper()

	for _, key := range keys {
		if list.Handle(t.Context(), key, rows, func() {}) {
			t.Fatalf("%q closed the list", key)
		}
	}
}

// plain is a line of the screen without its escape sequences.
func plain(line string) string {
	for _, sequence := range []string{tui.Reverse, tui.Bold, tui.Red, tui.Green, tui.Cyan, tui.Plain} {
		line = strings.ReplaceAll(line, sequence, "")
	}

	return strings.TrimRight(line, " ")
}

func TestListShowsTheUpdates(t *testing.T) {
	t.Parallel()

	list := screenOf(t, system(t))
	screen := list.View(rows, columns)

	if len(screen) != rows || !strings.HasPrefix(plain(screen[0]), "glus etc-update  4 updates  root ") {
		t.Fatalf("screen %q", screen)
	}

	for index, want := range []string{
		"changed /etc/a.conf  +1 -0 in 1 block, needs no review: only comments and blank lines change",
		"changed /etc/env.d/99x  +1 -1 in 1 block, in CONFIG_PROTECT_MASK",
		"changed /etc/m.conf  +2 -2 in 3 blocks",
		"new     /etc/sub/new.conf  new file: 1 line",
	} {
		if !strings.HasPrefix(plain(screen[index+1]), want) {
			t.Errorf("line %d = %q; want %q", index+1, plain(screen[index+1]), want)
		}
	}

	if !strings.HasPrefix(screen[1], tui.Reverse) || strings.HasPrefix(screen[2], tui.Reverse) {
		t.Error("the cursor is not on the first update")
	}

	press(t, list, tui.KeyEnd, tui.KeyUp, "k", tui.KeyPageDown, "g", "j")

	if list.cursor != 1 {
		t.Errorf("cursor %d; want 1", list.cursor)
	}

	for _, key := range []string{"q", tui.KeyEscape, tui.KeyInterrupt} {
		if !list.Handle(t.Context(), key, rows, func() {}) {
			t.Errorf("%q did not close the list", key)
		}
	}
}

func TestReviewShowsTheBlocks(t *testing.T) {
	t.Parallel()

	list := screenOf(t, system(t))
	press(t, list, "j", "j", tui.KeyEnter)

	screen := list.View(rows, columns)
	if !strings.HasPrefix(plain(screen[0]), "/etc/m.conf  ←  /etc/._cfg0000_m.conf  block 1 of 3") ||
		!strings.HasPrefix(plain(screen[1]), "current -rw------- ") {
		t.Fatalf("review header %q", screen[:2])
	}

	body := screen[reviewHeader : rows-footerLines]
	want := []string{"    @@ -1,5 +1,5 @@", "     line 1", "[ ] -line 2", "[ ] +line two", "     line 3"}

	for index, text := range want {
		if plain(body[index]) != text {
			t.Errorf("line %d = %q; want %q", index, plain(body[index]), text)
		}
	}

	if body[2] != tui.Reverse+keptMarker+tui.Plain+tui.Red+"-line 2"+tui.Plain {
		t.Errorf("the current block's removed line is %q", body[2])
	}

	// The second block: taken, and scrolled to.
	press(t, list, "n", " ")

	screen = list.View(rows, columns)
	if !strings.Contains(plain(screen[0]), "block 2 of 3") || !slices.ContainsFunc(screen, func(line string) bool {
		return plain(line) == "[x] +inserted"
	}) {
		t.Errorf("after taking the second block: %q", screen)
	}

	// Space again keeps it; a third time takes it back.
	press(t, list, " ")

	if list.open.take[1] {
		t.Error("a second Space did not keep the block")
	}

	press(t, list, " ")

	// Scrolling back to the top makes the first block, on the screen again, the current one.
	press(t, list, "g")

	if list.block != 0 || !list.open.take[1] || list.open.take[0] {
		t.Errorf("block %d, taken %v", list.block, list.open.take)
	}

	press(t, list, "p", "n", "n", "n", tui.KeyBacktab)

	if list.block != 1 {
		t.Errorf("block %d after moving past the ends; want 1", list.block)
	}

	press(t, list, "q")

	if list.open != nil || list.cursor != 2 {
		t.Error("q did not go back to the list")
	}
}

func TestReviewRefusesWhatCannotBeMerged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/linked", "")

	err := os.Remove(filepath.Join(tree.Dir, "etc", "linked"))
	if err != nil {
		t.Fatal(err)
	}

	err = os.Symlink("old-target", filepath.Join(tree.Dir, "etc", "linked"))
	if err == nil {
		err = os.Symlink("new-target", filepath.Join(tree.Dir, "etc", "._cfg0000_linked"))
	}

	if err != nil {
		t.Fatal(err)
	}

	list := screenOf(t, tree)
	press(t, list, "j", "j", tui.KeyEnter)

	screen := list.View(rows, columns)
	if plain(screen[2]) != "    -current: link to old-target" ||
		plain(screen[3]) != "    +update:  link to new-target" {
		t.Errorf("review of links %q", screen[2:4])
	}

	press(t, list, " ")

	if !strings.Contains(list.status, "cannot be merged in part") {
		t.Errorf("Space on links: status %q", list.status)
	}

	press(t, list, "m")

	if !strings.Contains(list.status, "cannot be merged in part") || list.pending != nil {
		t.Errorf("m on links: status %q", list.status)
	}

	// On a text file, nothing taken is nothing to merge.
	press(t, list, "q", "j", tui.KeyEnter, "m")

	if list.status != "no block is taken: Space takes the current one" {
		t.Errorf("m without blocks: status %q", list.status)
	}
}

func TestActionsAskFirst(t *testing.T) {
	t.Parallel()

	tree := system(t)
	list := screenOf(t, tree)

	press(t, list, "d")

	if list.status != "Discard the update of /etc/a.conf, keeping the file as it is? y/N" {
		t.Fatalf("question %q", list.status)
	}

	drawn := 0
	if list.Handle(t.Context(), "y", rows, func() { drawn++ }) || drawn != 1 {
		t.Fatalf("y closed the list or drew %d times", drawn)
	}

	if list.status != "kept /etc/a.conf, discarded its update" || exists(tree, "/etc/._cfg0000_a.conf") ||
		len(list.entries) != 3 || list.discarded != 1 {
		t.Errorf("after the discard: %q, %d entries", list.status, len(list.entries))
	}

	// An update that changed since it was read is not replaced.
	tree.File(maskedConf, "X=edited\n")
	press(t, list, "a", "y")

	if !strings.HasPrefix(list.status, "not replaced: ") || len(list.entries) != 3 ||
		read(t, tree, maskedConf) != "X=edited\n" {
		t.Errorf("after replacing an edited file: %q", list.status)
	}

	// Any key but y cancels.
	press(t, list, "a", tui.KeyEnter)

	if list.status != "cancelled" || list.open != nil {
		t.Errorf("after cancelling: %q", list.status)
	}

	// The merge question tells which mode the file keeps.
	err := os.Chmod(filepath.Join(tree.Dir, "etc", "._cfg0000_m.conf"), 0o400)
	if err != nil {
		t.Fatal(err)
	}

	list = screenOf(t, tree)
	press(t, list, "j", tui.KeyEnter, " ", "m")

	if list.status != "Write /etc/m.conf with 1 of 3 blocks of the update, keeping -rw------- "+
		list.names.Of(list.open.change.Update.LiveInfo)+"? y/N" {
		t.Errorf("merge question %q", list.status)
	}
}

func TestListTellsANewMode(t *testing.T) {
	t.Parallel()

	tree := system(t)

	err := os.Chmod(filepath.Join(tree.Dir, "etc", "._cfg0000_m.conf"), 0o400)
	if err != nil {
		t.Fatal(err)
	}

	list := screenOf(t, tree)
	owner := list.names.Of(list.entries[2].change.Update.LiveInfo)

	want := "+2 -2 in 3 blocks, -rw------- " + owner + " → -r-------- " + owner
	if line := plain(list.View(rows, columns)[3]); !strings.HasSuffix(line, want) {
		t.Errorf("line %q; want it to end with %q", line, want)
	}
}

func TestPrintable(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"a\tb":       "a       b",
		"ab\t\tc":    "ab              c",
		"crlf\r":     "crlf^M",
		"del\x7f":    "del^?",
		"bad\xffend": "bad�end",
		"ñ\tx":       "ñ       x",
	} {
		if got := printable(text); got != want {
			t.Errorf("printable(%q) = %q; want %q", text, got, want)
		}
	}
}
