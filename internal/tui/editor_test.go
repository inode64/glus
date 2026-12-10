package tui_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/tui"
)

var errFull = errors.New("disk full")

// saves records the texts that an editor saves, and fails while fail is set.
type saves struct {
	texts []string
	fail  bool
}

func (s *saves) save(text string) error {
	if s.fail {
		return errFull
	}

	s.texts = append(s.texts, text)

	return nil
}

// keys hands keys to editor, and reports whether one closed it.
func keys(t *testing.T, editor *tui.Editor, pressed ...string) bool {
	t.Helper()

	for index, key := range pressed {
		if editor.Handle(t.Context(), key, 6, func() {}) {
			if index != len(pressed)-1 {
				t.Fatalf("key %d %q closed the editor before the last one", index, key)
			}

			return true
		}
	}

	return false
}

func TestEditorEdits(t *testing.T) {
	t.Parallel()

	editor := tui.NewEditor("title", "name", "ab\ncd\n", (&saves{fail: false, texts: nil}).save)

	steps := []struct {
		want string
		keys []string
	}{
		{keys: []string{tui.KeyEnd, "x", tui.KeyRedraw, "\x01"}, want: "abx\ncd\n"},
		// Down keeps the character of the cursor, within the shorter line.
		{keys: []string{tui.KeyDown, tui.KeyBackspace}, want: "abx\nc\n"},
		{keys: []string{tui.KeyLeft, tui.KeyBackspace}, want: "abxc\n"},
		{keys: []string{tui.KeyEnter, tui.KeyTab, "é"}, want: "abx\n\téc\n"},
		// Right goes on to the next line; Delete at the end of the last line deletes nothing.
		{keys: []string{tui.KeyRight, tui.KeyRight, tui.KeyDelete}, want: "abx\n\téc\n"},
		{keys: []string{tui.KeyLeft, tui.KeyDelete}, want: "abx\n\téc"},
		{keys: []string{tui.KeyPageUp, tui.KeyHome, tui.KeyBackspace, tui.KeyDelete}, want: "bx\n\téc"},
	}
	for _, step := range steps {
		if keys(t, editor, step.keys...) {
			t.Fatalf("%q closed the editor", step.keys)
		}

		if got := editor.Text(); got != step.want {
			t.Fatalf("after %q the text is %q; want %q", step.keys, got, step.want)
		}
	}
}

func TestEditorSaves(t *testing.T) {
	t.Parallel()

	saved := &saves{fail: false, texts: nil}
	editor := tui.NewEditor("title", "name", "a", saved.save)

	// Unchanged, Escape leaves at once.
	if !keys(t, editor, tui.KeyEscape) || saved.texts != nil {
		t.Fatalf("Escape did not leave an unchanged text, or saved it: %q", saved.texts)
	}

	editor = tui.NewEditor("title", "name", "a", saved.save)

	saved.fail = true

	if keys(t, editor, "b", tui.KeySave) || !strings.Contains(editor.View(6, 80)[4], "not saved: disk full") {
		t.Fatalf("a failed save: %q", editor.View(6, 80))
	}

	saved.fail = false

	if keys(t, editor, tui.KeySave) || !slices.Equal(saved.texts, []string{"ba"}) {
		t.Fatalf("Ctrl-S saved %q", saved.texts)
	}

	if view := editor.View(6, 80); view[4] != "saved" || strings.Contains(view[0], "modified") {
		t.Fatalf("after the save: %q", view)
	}
}

func TestEditorAsksBeforeLeaving(t *testing.T) {
	t.Parallel()

	saved := &saves{fail: false, texts: nil}
	editor := tui.NewEditor("title", "name", "a", saved.save)

	// With changes, Escape asks: another key goes back to the text without typing, n leaves without saving.
	if keys(t, editor, "b", "c", tui.KeyEscape) || !strings.Contains(editor.View(6, 80)[4], "Save the changes?") {
		t.Fatalf("Escape with changes did not ask: %q", editor.View(6, 80))
	}

	if keys(t, editor, "k") || editor.Text() != "bca" {
		t.Fatalf("another key than y or n: %q", editor.Text())
	}

	if !keys(t, editor, tui.KeyInterrupt, "n") || saved.texts != nil {
		t.Fatalf("n saved, or did not leave: %q", saved.texts)
	}

	// y saves, then leaves; when the save fails, it stays.
	editor = tui.NewEditor("title", "name", "a", saved.save)
	saved.fail = true

	if keys(t, editor, "d", tui.KeyEscape, "y") {
		t.Fatal("y left after a failed save")
	}

	saved.fail = false

	if !keys(t, editor, tui.KeyEscape, "Y") || !slices.Equal(saved.texts, []string{"da"}) {
		t.Fatalf("y saved %q", saved.texts)
	}
}

func TestEditorView(t *testing.T) {
	t.Parallel()

	editor := tui.NewEditor("glus", "/etc/a.conf", "a\tb\x01c\n2\n3\n4", (&saves{fail: false, texts: nil}).save)

	// The tab reaches column 8 and the control character shows as ^A; the cursor is on the first character, and the
	// terminal's width cuts the line.
	want := []string{
		tui.Reverse + "glus  line 1/4, colum…" + tui.Plain, tui.Reverse + "a" + tui.Plain + "       b^Ac",
		"2", "3", "", tui.Fit("Ctrl-S: save  Esc: leave  ↑↓←→ PgUp PgDn Home End: move", 22),
	}
	if view := editor.View(6, 22); !slices.Equal(view, want) {
		t.Fatalf("view\n%q\nwant\n%q", view, want)
	}

	// At the end of a line wider than the terminal, the columns scroll to show the cursor after the last character.
	keys(t, editor, tui.KeyEnd)

	if view := editor.View(6, 10); view[1] != "     b^Ac"+tui.Reverse+" "+tui.Plain {
		t.Fatalf("scrolled line %q", view[1])
	}

	// The lines scroll to show the cursor; the header says where it is, and that the text changed.
	keys(t, editor, tui.KeyPageDown, "x")

	view := editor.View(6, 60)
	if view[0] != tui.Reverse+"glus  line 4/4, column 3  modified  /etc/a.conf"+tui.Plain ||
		!slices.Equal(view[1:4], []string{"2", "3", "4x" + tui.Reverse + " " + tui.Plain}) {
		t.Fatalf("view %q", view)
	}
}

func TestEditorGoesToALine(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want string
		line int
	}{
		{line: 2, want: "a\nxb\nc"},
		// Past the end, the last line; before the start, the first.
		{line: 9, want: "a\nb\nxc"},
		{line: 0, want: "xa\nb\nc"},
	} {
		editor := tui.NewEditor("title", "name", "a\nb\nc", (&saves{fail: false, texts: nil}).save)
		editor.Goto(test.line)
		keys(t, editor, "x")

		if editor.Text() != test.want {
			t.Errorf("Goto(%d), x = %q; want %q", test.line, editor.Text(), test.want)
		}
	}
}
