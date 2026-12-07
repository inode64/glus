package tui_test

import (
	"context"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
)

func TestDecodeKeys(t *testing.T) {
	t.Parallel()

	got := tui.DecodeKeys(
		[]byte("j\x1b[A\x1b[B\x1b[5~\x1b[6~\x1bOH\x1b[4~\x1b[3~\x1b[1;5Cxé\x03\x0c\r\t\x1b[Z\x1b[D\x1bOC" +
			"\x7f\b\x13\x1bOP\x1b[11~\x1b[2~\x1b[1;2A\x1b[b\x1b[5;2~\x1b[6$\x1b[1;2H\x1b[8$\x1bx\x1b"),
	)
	// Ctrl-→ and Insert are unknown sequences, which are no keys; Alt-x is Escape, then x.
	want := []string{
		"j",
		tui.KeyUp,
		tui.KeyDown,
		tui.KeyPageUp,
		tui.KeyPageDown,
		tui.KeyHome,
		tui.KeyEnd,
		tui.KeyDelete,
		"x",
		"é",
		tui.KeyInterrupt,
		tui.KeyRedraw,
		tui.KeyEnter,
		tui.KeyTab,
		tui.KeyBacktab,
		tui.KeyLeft,
		tui.KeyRight,
		tui.KeyBackspace,
		tui.KeyBackspace,
		tui.KeySave,
		tui.KeyHelp,
		tui.KeyHelp,
		tui.KeyShiftUp,
		tui.KeyShiftDown,
		tui.KeyShiftPageUp,
		tui.KeyShiftPageDown,
		tui.KeyShiftHome,
		tui.KeyShiftEnd,
		tui.KeyEscape,
		"x",
		tui.KeyEscape,
	}

	if !slices.Equal(got, want) {
		t.Errorf("DecodeKeys() = %q; want %q", got, want)
	}
}

func TestDecodeKeysSkipsTheFunctionKeysOfTheLinuxConsole(t *testing.T) {
	t.Parallel()

	// The Linux console sends F1 to F5 as "[[" and a letter: F1 is help, F2 and F5 no keys.
	got := tui.DecodeKeys([]byte("\x1b[[Ba\x1b[[Eb\x1b[[A"))
	if want := []string{"a", "b", tui.KeyHelp}; !slices.Equal(got, want) {
		t.Errorf("DecodeKeys() = %q; want %q", got, want)
	}
}

func TestRunJoinsAKeySplitBetweenReads(t *testing.T) {
	t.Parallel()

	// A slow link splits ↓, a ñ and F2 of the Linux console between reads; an Escape last is Escape.
	list := &counter{keys: nil}

	err := tui.Run(t.Context(), list, tuitest.New(3, 4, "a\x1b", "[B\xc3", "\xb1", "\x1b", "[[", "Bb\x1b"))
	if want := []string{"a", tui.KeyDown, "ñ", "b", tui.KeyEscape}; err != nil || !slices.Equal(list.keys, want) {
		t.Errorf("Run() = %v, keys %q; want %q", err, list.keys, want)
	}
}

func TestLsMode(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want string
		mode fs.FileMode
	}{
		{mode: 0o644, want: "-rw-r--r--"},
		{mode: fs.ModeDir | fs.ModeSticky | 0o777, want: "drwxrwxrwt"},
		{mode: fs.ModeDir | fs.ModeSticky | 0o776, want: "drwxrwxrwT"},
		{mode: fs.ModeSymlink | 0o777, want: "lrwxrwxrwx"},
		{mode: fs.ModeSetuid | 0o755, want: "-rwsr-xr-x"},
		{mode: fs.ModeSetgid | 0o645, want: "-rw-r-Sr-x"},
		{mode: fs.ModeNamedPipe | 0o600, want: "prw-------"},
		{mode: fs.ModeSocket | 0o755, want: "srwxr-xr-x"},
		{mode: fs.ModeDevice | fs.ModeCharDevice | 0o620, want: "crw--w----"},
		{mode: fs.ModeDevice | 0o660, want: "brw-rw----"},
	} {
		got := tui.LsMode(test.mode)
		if got != test.want {
			t.Errorf("LsMode(%v) = %q; want %q", test.mode, got, test.want)
		}
	}
}

func TestFit(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		text  string
		want  string
		width int
	}{
		{text: "short", width: 10, want: "short"},
		{text: "exact", width: 5, want: "exact"},
		{text: "más largo", width: 5, want: "más …"},
		{text: "any", width: 0, want: ""},
	} {
		got := tui.Fit(test.text, test.width)
		if got != test.want {
			t.Errorf("Fit(%q, %d) = %q; want %q", test.text, test.width, got, test.want)
		}
	}
}

// counter closes on "q" and counts the other keys.
type counter struct {
	keys []string
}

func (c *counter) View(rows, columns int) []string {
	return []string{strings.Join(c.keys, ","), strings.Repeat("x", columns), strings.Repeat("y", rows)}
}

func (c *counter) Handle(_ context.Context, key string, _ int, _ func()) bool {
	if key == "q" {
		return true
	}

	c.keys = append(c.keys, key)

	return false
}

func TestRunDrawsAfterEachKeyUntilOneCloses(t *testing.T) {
	t.Parallel()

	term := tuitest.New(3, 4, "ab", "\x1b[A", "q", "never")
	list := &counter{keys: nil}

	err := tui.Run(t.Context(), list, term)
	if err != nil || !slices.Equal(list.keys, []string{"a", "b", tui.KeyUp}) {
		t.Fatalf("Run() = %v, keys %q", err, list.keys)
	}

	if !strings.HasSuffix(term.Screen.String(), "\x1b[Ha,b,up\x1b[K\r\nxxxx\x1b[K\r\nyyy\x1b[K\x1b[J") {
		t.Errorf("screen %q", term.Screen.String())
	}

	// The end of the keys closes the list too.
	list = &counter{keys: nil}

	err = tui.Run(t.Context(), list, tuitest.New(3, 4, "z"))
	if err != nil || !slices.Equal(list.keys, []string{"z"}) {
		t.Errorf("Run() = %v, keys %q", err, list.keys)
	}
}

func TestMoveStaysWithinTheList(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		key       string
		from, to  int
		movesWell bool
	}{
		{key: "j", from: 3, to: 4, movesWell: true},
		{key: tui.KeyUp, from: 0, to: 0, movesWell: true},
		{key: tui.KeyPageDown, from: 5, to: 9, movesWell: true},
		{key: tui.KeyPageUp, from: 5, to: 1, movesWell: true},
		{key: "G", from: 0, to: 9, movesWell: true},
		{key: tui.KeyHome, from: 7, to: 0, movesWell: true},
		{key: "x", from: 12, to: 9, movesWell: false},
	} {
		if to, moves := tui.Move(test.key, test.from, 10, 4); to != test.to || moves != test.movesWell {
			t.Errorf("%s from %d: %d, %t; want %d, %t", test.key, test.from, to, moves, test.to, test.movesWell)
		}
	}
}

func TestSessionTakesTheTerminalAndGivesItBack(t *testing.T) {
	t.Parallel()

	term := tuitest.New(3, 4, "a", "q")
	list := &counter{keys: nil}

	err := tui.Session(t.Context(), list, term)
	if err != nil || !term.Started || !term.Closed || !slices.Equal(list.keys, []string{"a"}) {
		t.Fatalf("Session() = %v, started %t, closed %t, keys %q", err, term.Started, term.Closed, list.keys)
	}
}

func TestPrintableShowsNoControlCharacter(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"a\tb":        "a       b",
		"ab\t\tc":     "ab              c",
		"crlf\r":      "crlf^M",
		"del\x7f":     "del^?",
		"csi\u009b2J": "csi^?2J",
		"bad\xffend":  "bad�end",
		"ñ\tx":        "ñ       x",
		"^\tx":        "^       x",
	} {
		if got := tui.Printable(text); got != want {
			t.Errorf("Printable(%q) = %q; want %q", text, got, want)
		}
	}
}

func TestFollowKeepsTheCursorOnTheScreen(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ cursor, offset, rows, count, want int }{
		{cursor: 5, offset: 0, rows: 10, count: 20, want: 0},
		{cursor: 12, offset: 0, rows: 10, count: 20, want: 3},
		{cursor: 2, offset: 5, rows: 10, count: 20, want: 2},
		// A list that got shorter scrolls back, so that the screen stays full.
		{cursor: 9, offset: 8, rows: 5, count: 10, want: 5},
		{cursor: 0, offset: 3, rows: 10, count: 4, want: 0},
	} {
		if got := tui.Follow(test.cursor, test.offset, test.rows, test.count); got != test.want {
			t.Errorf("Follow(%d, %d, %d, %d) = %d; want %d", test.cursor, test.offset, test.rows, test.count, got,
				test.want)
		}
	}
}

func TestHighlightFillsTheRow(t *testing.T) {
	t.Parallel()

	if got := tui.Highlight("", "ab", 4); got != tui.Reverse+"ab  "+tui.Plain {
		t.Errorf("Highlight() = %q", got)
	}

	if got := tui.Highlight(tui.Bold, "abcdef", 4); got != tui.Reverse+tui.Bold+"abc…"+tui.Plain {
		t.Errorf("Highlight() of a long row = %q", got)
	}
}
