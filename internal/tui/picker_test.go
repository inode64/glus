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
	list := tui.NewPicker([]tui.Choice{
		{Name: "a", Row: "first", Locked: "", Why: "", Out: false},
		{Name: "b", Row: "second", Locked: "", Why: "", Out: true},
		{Name: "c", Row: "third", Locked: "kept", Why: "running", Out: false},
	})
	list.In, list.Out, list.InNote, list.OutNote = "remove", "keep", "back in", "left out"
	list.ActKey, list.ListKeys, list.DetailKeys = "r", "list keys", "detail keys"
	list.Header = func() string { return "header" }
	list.Details = func(index int) []tui.Line {
		return []tui.Line{{Style: tui.Red, Text: list.Choices[index].Name + " 1"}, {Style: "", Text: "2"}}
	}
	list.Check = func() string {
		if len(list.Chosen()) == 0 {
			return "nothing to remove"
		}

		return ""
	}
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
		"list keys",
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
}

func TestPickerShowsTheDetails(t *testing.T) {
	t.Parallel()

	list := picker()
	pick(t, list, tui.KeyEnter)

	want := []string{
		tui.Reverse + "remove  first  1 of 3" + tui.Plain, tui.Red + "a 1" + tui.Plain, "2", "", "detail keys",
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
