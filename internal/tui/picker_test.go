package tui_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/tui"
)

const pickerRows = 6

// picker has three choices, the last locked, with details for each, a question before its action, and an action
// that needs one choice in at least.
func picker() *tui.Picker {
	list := tui.NewRemoval([]tui.Choice{
		{Name: "a", Row: "first", Locked: "", Why: "", Out: false},
		{Name: "b", Row: "second", Locked: "", Why: "", Out: true},
		{Name: "c", Row: "third", Locked: "kept", Why: "running", Out: false},
	}, "left out")
	list.InNote, list.Opens = "back in", "the lines"
	list.Header = func() string { return "header" }
	list.Details = func(index int) []tui.Line {
		return []tui.Line{{Style: tui.Red, Text: list.Choices[index].Name + " 1"}, {Style: "", Text: "2"}}
	}
	list.Empty = "nothing to remove"
	list.Confirm = func() string { return "Remove " + list.Choices[list.Chosen()[0]].Name + "?" }

	return list
}

// pick hands keys to list, and reports whether the last closed it; one before it must not.
func pick(t *testing.T, list *tui.Picker, keys ...string) bool {
	t.Helper()

	for index, key := range keys {
		if list.Handle(t.Context(), key, pickerRows, func() {}) {
			if index != len(keys)-1 {
				t.Fatalf("key %d %q closed the picker before the last one", index, key)
			}

			return true
		}
	}

	return false
}

func TestPickerShowsTheStatesOfTheChoices(t *testing.T) {
	t.Parallel()

	list := picker()
	screen := list.View(pickerRows, 40)

	want := []string{
		tui.Reverse + "header" + tui.Plain,
		tui.Reverse + "remove  first" + strings.Repeat(" ", 27) + tui.Plain,
		"keep    second",
		"kept    third",
		"",
		"↑↓ PgUp PgDn Home End: move  Enter: the…",
	}
	if !slices.Equal(screen, want) {
		t.Fatalf("screen %q", screen)
	}

	if !slices.Equal(list.Chosen(), []int{0}) {
		t.Fatalf("chosen %v", list.Chosen())
	}

	// A locked choice stays out, and says why.
	pick(t, list, "j", " ", "j", "x")

	if !slices.Equal(list.Chosen(), []int{0, 1}) || list.Status != "c: kept: running" {
		t.Fatalf("chosen %v, status %q", list.Chosen(), list.Status)
	}

	pick(t, list, "k", " ")

	if !slices.Equal(list.Chosen(), []int{0}) || list.Status != "b left out" {
		t.Fatalf("chosen %v, status %q", list.Chosen(), list.Status)
	}
}

func TestPickerActsAfterItsQuestion(t *testing.T) {
	t.Parallel()

	list := picker()
	if pick(t, list, "r", "n") || list.Acted || list.Status != "not done" {
		t.Fatalf("n answered the question: acted %t, status %q", list.Acted, list.Status)
	}

	if !pick(t, list, "r") && list.Status != "Remove a? y/N" {
		t.Fatalf("status %q", list.Status)
	}

	if !pick(t, list, "y") || !list.Acted {
		t.Fatal("y did not close the picker to act")
	}

	// Nothing in: the check keeps the action from running.
	list = picker()
	if pick(t, list, " ", "r") || list.Status != "nothing to remove" {
		t.Fatalf("status %q", list.Status)
	}

	// Without a question, the action runs at once, from the details too.
	list = picker()
	list.Confirm = nil

	if !pick(t, list, tui.KeyEnter, "r") || !list.Acted {
		t.Fatal("r did not close the picker")
	}

	// On the root of another system, the action does not run.
	list = picker()
	list.Elsewhere = "/mnt/gentoo"

	if pick(t, list, "r") || list.Acted ||
		list.Status != "r acts on the running system alone, not on --root /mnt/gentoo" {
		t.Fatalf("on another root: status %q", list.Status)
	}
}

func TestPickerWithoutEmptyActsWithNothingIn(t *testing.T) {
	t.Parallel()

	list := picker()
	list.Empty = ""
	list.Confirm = func() string { return "Keep all?" }

	if !pick(t, list, " ", "r", "y") || !list.Acted {
		t.Fatalf("status %q", list.Status)
	}
}

func TestLinkedChoicesGoInAndOutTogether(t *testing.T) {
	t.Parallel()

	list := tui.NewEmerge([]tui.Choice{
		{Name: "a", Row: "1", Locked: "", Why: "", Out: false},
		{Name: "b", Row: "2", Locked: "", Why: "", Out: false},
		{Name: "a", Row: "3", Locked: "", Why: "", Out: false},
		{Name: "a", Row: "4", Locked: "no fix", Why: "", Out: false},
	}, "upgrade")
	list.Linked = true

	pick(t, list, " ")

	if !slices.Equal(list.Chosen(), []int{1}) || list.Status != "a left out of the upgrade" {
		t.Fatalf("out: chosen %v, status %q", list.Chosen(), list.Status)
	}

	pick(t, list, "G", "k", " ")

	if !slices.Equal(list.Chosen(), []int{0, 1, 2}) {
		t.Fatalf("in: chosen %v", list.Chosen())
	}
}

func TestPickerQuitsWithCtrlCAtItsQuestion(t *testing.T) {
	t.Parallel()

	list := picker()
	if !pick(t, list, "r", tui.KeyInterrupt) || list.Acted {
		t.Fatalf("Ctrl-C at the question: acted %t, status %q", list.Acted, list.Status)
	}
}

func TestPickerTellsItsKeys(t *testing.T) {
	t.Parallel()

	list := picker()
	list.MoreKeys = "s: sort"

	if got := list.View(pickerRows, 200)[pickerRows-1]; got != "↑↓ PgUp PgDn Home End: move  Enter: the lines  "+
		"Space x: keep/remove  s: sort  r: remove  q: quit" {
		t.Errorf("list keys %q", got)
	}

	pick(t, list, tui.KeyEnter)

	if got := list.View(pickerRows, 200)[pickerRows-1]; got != "↑↓ PgUp PgDn Home End: scroll  n p: next/previous  "+
		"Space x: keep/remove  r: remove  q: back" {
		t.Errorf("detail keys %q", got)
	}

	// Without details, Enter shows nothing and the keys do not tell it.
	emerge := tui.NewEmerge([]tui.Choice{{Name: "a", Row: "first", Locked: "", Why: "", Out: false}}, "rebuild")
	if got := emerge.View(pickerRows, 200)[pickerRows-1]; got != "↑↓ PgUp PgDn Home End: move  "+
		"Space x: exclude/include  e: rebuild  q: quit" {
		t.Errorf("emerge keys %q", got)
	}

	pick(t, emerge, " ")

	if emerge.Status != "a left out of the rebuild" || emerge.View(pickerRows, 200)[1] != tui.Reverse+"excluded  first"+
		strings.Repeat(" ", 185)+tui.Plain {
		t.Errorf("status %q, screen %q", emerge.Status, emerge.View(pickerRows, 200))
	}

	emerge.Acts = "tell the run"
	if got := emerge.View(pickerRows, 200)[pickerRows-1]; !strings.HasSuffix(got, "  e: tell the run  q: quit") {
		t.Errorf("keys %q", got)
	}
}

func TestPickerShowsTheDetails(t *testing.T) {
	t.Parallel()

	list := picker()
	pick(t, list, tui.KeyEnter)

	want := []string{
		tui.Reverse + "remove  first  1 of 3" + tui.Plain, tui.Red + "a 1" + tui.Plain, "2", "",
		"↑↓ PgUp PgDn Home End: scroll  n p: nex…",
	}
	if screen := list.View(pickerRows-1, 40); !slices.Equal(screen, want) {
		t.Fatalf("details %q", screen)
	}

	// n and p go to the next and previous choices, x takes the one open in, and q goes back to the list.
	pick(t, list, "n", "n", "n", "p", "x")

	if screen := list.View(pickerRows, 40); screen[0] != tui.Reverse+"remove  second  2 of 3"+tui.Plain ||
		list.Status != "b back in" {
		t.Fatalf("details %q, status %q", screen, list.Status)
	}

	if pick(t, list, "q") || list.View(pickerRows, 40)[0] != tui.Reverse+"header"+tui.Plain {
		t.Fatal("q did not go back to the list")
	}

	if !pick(t, list, "q") || list.Acted {
		t.Fatal("q did not close the list without the action")
	}

	if list = picker(); !pick(t, list, tui.KeyEnter, tui.KeyInterrupt) || list.Acted {
		t.Fatal("Ctrl-C did not close the details")
	}
}
