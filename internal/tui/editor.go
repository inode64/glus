package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inode64/glus/internal/cli"
)

const (
	// editorChrome are the lines of the editor's screen around the text: the header, the status and the keys.
	editorChrome = 3
	tabWidth     = 8
	editorKeys   = "Ctrl-S: save  Esc: leave  ↑↓←→ PgUp PgDn Home End: move"
)

// Editor is a small editor of a text in memory, which a list shows in its place: it moves, inserts and deletes, and
// hands the text to save. The terminal's own cursor is hidden, so it draws one.
type Editor struct {
	save   func(text string) error
	title  string
	name   string
	status string
	lines  [][]rune
	// row and col are the cursor, a line and a character of it; top and left are the first line and the first
	// column shown.
	row, col, top, left int
	modified            bool
	// leaving waits for y or n: Escape came with changes that are not saved.
	leaving bool
}

// NewEditor edits text, the content of name; save writes it. The header shows title, the cursor's place and name.
func NewEditor(title, name, text string, save func(text string) error) *Editor {
	parts := strings.Split(text, "\n")

	lines := make([][]rune, 0, len(parts))
	for _, part := range parts {
		lines = append(lines, []rune(part))
	}

	return &Editor{
		save: save, title: title, name: name, status: "", lines: lines, row: 0, col: 0, top: 0, left: 0,
		modified: false, leaving: false,
	}
}

// Goto puts the cursor at the start of line, counted from 1, or of the nearest line of the text.
func (e *Editor) Goto(line int) {
	e.row, e.col = max(min(line-1, len(e.lines)-1), 0), 0
}

// Text is the text as edited: its lines joined, so that a text read and saved unchanged is the same bytes.
func (e *Editor) Text() string {
	parts := make([]string, 0, len(e.lines))
	for _, line := range e.lines {
		parts = append(parts, string(line))
	}

	return strings.Join(parts, "\n")
}

// Handle acts on key, and reports whether the editor closes.
func (e *Editor) Handle(_ context.Context, key string, rows int, _ func()) bool {
	if e.leaving {
		return e.answer(key)
	}

	e.status = ""

	switch key {
	case KeyEscape, KeyInterrupt:
		if !e.modified {
			return true
		}

		e.leaving = true
		e.status = Bold + "Save the changes? y/n; another key keeps editing" + Plain
	case KeySave:
		e.write()
	case KeyEnter:
		e.split()
	case KeyBackspace:
		e.backspace()
	case KeyDelete:
		e.deleteForward()
	case KeyTab:
		e.insert('\t')
	default:
		e.typed(key, rows)
	}

	return false
}

// View draws the editor, rows lines of at most columns characters, scrolled to show the cursor.
func (e *Editor) View(rows, columns int) []string {
	textRows := max(rows-editorChrome, 1)

	switch {
	case e.row < e.top:
		e.top = e.row
	case e.row >= e.top+textRows:
		e.top = e.row - textRows + 1
	}

	cursor := 0
	for _, char := range e.lines[e.row][:e.col] {
		cursor = advance(cursor, char)
	}

	// The columns scroll as little as the cursor needs, and not at all while it fits, so that short lines show.
	switch {
	case cursor < columns:
		e.left = 0
	case cursor < e.left:
		e.left = cursor
	case cursor >= e.left+columns:
		e.left = cursor - columns + 1
	}

	header := e.title + "  line " + strconv.Itoa(e.row+1) + "/" + strconv.Itoa(len(e.lines)) + ", column " +
		strconv.Itoa(e.col+1)
	if e.modified {
		header += "  modified"
	}

	// The name goes last: a long one is what the width of the terminal cuts, not the cursor's place.
	lines := []string{Header(header+"  "+e.name, columns)}

	for index := e.top; index < e.top+textRows; index++ {
		switch {
		case index >= len(e.lines):
			lines = append(lines, "")
		case index == e.row:
			lines = append(lines, render(e.lines[index], e.left, columns, cursor))
		default:
			lines = append(lines, render(e.lines[index], e.left, columns, -1))
		}
	}

	return append(lines, Fit(e.status, columns), Fit(editorKeys, columns))
}

// answer acts on the key that answers whether to save before leaving, and reports whether the editor closes.
func (e *Editor) answer(key string) bool {
	e.leaving = false

	switch key {
	case "y", "Y":
		return e.write()
	case "n", "N":
		return true
	default:
		e.status = ""

		return false
	}
}

// write saves the text, and reports whether it did.
func (e *Editor) write() bool {
	err := e.save(e.Text())
	if err != nil {
		e.status = "not saved: " + cli.Quote(err.Error())

		return false
	}

	e.modified = false
	e.status = "saved"

	return true
}

// typed inserts the character that key types, or moves the cursor.
func (e *Editor) typed(key string, rows int) {
	char, size := utf8.DecodeRuneInString(key)
	if size == len(key) && char != utf8.RuneError && !unicode.IsControl(char) {
		e.insert(char)

		return
	}

	e.move(key, max(rows-editorChrome, 1))
}

func (e *Editor) insert(char rune) {
	e.lines[e.row] = slices.Insert(e.lines[e.row], e.col, char)
	e.col++
	e.modified = true
}

// split breaks the line at the cursor, which goes to the start of the new line.
func (e *Editor) split() {
	line := e.lines[e.row]
	e.lines[e.row] = line[:e.col:e.col]
	e.lines = slices.Insert(e.lines, e.row+1, slices.Clone(line[e.col:]))
	e.row, e.col = e.row+1, 0
	e.modified = true
}

// backspace deletes the character before the cursor, or joins the line to the one above it.
func (e *Editor) backspace() {
	switch {
	case e.col > 0:
		e.lines[e.row] = slices.Delete(e.lines[e.row], e.col-1, e.col)
		e.col--
	case e.row > 0:
		e.row--
		e.col = len(e.lines[e.row])
		e.join()
	default:
		return
	}

	e.modified = true
}

// deleteForward deletes the character under the cursor, or joins the next line to the cursor's.
func (e *Editor) deleteForward() {
	switch {
	case e.col < len(e.lines[e.row]):
		e.lines[e.row] = slices.Delete(e.lines[e.row], e.col, e.col+1)
	case e.row < len(e.lines)-1:
		e.join()
	default:
		return
	}

	e.modified = true
}

// join appends the line after the cursor's to it.
func (e *Editor) join() {
	next := e.row + 1
	e.lines[e.row] = append(e.lines[e.row], e.lines[next]...)
	e.lines = slices.Delete(e.lines, next, next+1)
}

// move moves the cursor by key, page lines for a page. Left and right go on to the line above or below.
func (e *Editor) move(key string, page int) {
	switch key {
	case KeyUp:
		e.row--
	case KeyDown:
		e.row++
	case KeyPageUp:
		e.row -= page
	case KeyPageDown:
		e.row += page
	case KeyHome:
		e.col = 0
	case KeyEnd:
		e.col = len(e.lines[e.row])
	case KeyLeft:
		e.step(-1)
	case KeyRight:
		e.step(1)
	}

	e.row = max(min(e.row, len(e.lines)-1), 0)
	e.col = max(min(e.col, len(e.lines[e.row])), 0)
}

// step moves the cursor one character back or forth, across the end of a line.
func (e *Editor) step(delta int) {
	e.col += delta

	switch {
	case e.col < 0 && e.row > 0:
		e.row--
		e.col = len(e.lines[e.row])
	case e.col > len(e.lines[e.row]) && e.row < len(e.lines)-1:
		e.row++
		e.col = 0
	}
}

// advance is the column after char, drawn at column: a tab reaches the next tab stop, and a control character takes
// two columns, as "^X".
func advance(column int, char rune) int {
	switch {
	case char == '\t':
		return column + tabWidth - column%tabWidth
	case unicode.IsControl(char):
		return column + len("^X")
	default:
		return column + 1
	}
}

// render draws the columns of line from left, columns wide, with the cursor at column cursor unless it is negative.
// A control character shows as "^X", so that none acts on the terminal.
func render(line []rune, left, columns, cursor int) string {
	var (
		cells  []string
		column int
	)

	put := func(cell string) {
		switch {
		case column < left || column >= left+columns:
		case column == cursor:
			cells = append(cells, Reverse+cell+Plain)
		default:
			cells = append(cells, cell)
		}

		column++
	}

	for _, char := range line {
		next := advance(column, char)

		switch {
		case char == '\t':
			for column < next {
				put(" ")
			}
		case unicode.IsControl(char):
			put("^")
			put(string(caret(char)))
		default:
			put(string(char))
		}
	}

	// At the end of the line, the cursor is on the column after it.
	if cursor == column {
		put(" ")
	}

	return strings.Join(cells, "")
}

// Printable makes a line of a file safe to show as the editor draws it: tabs become spaces up to the next tab stop,
// control characters, the C1 codes among them, read as "^X", and bytes that are not UTF-8 as "�".
func Printable(text string) string {
	shown := make([]byte, 0, len(text))
	column := 0

	for _, char := range strings.ToValidUTF8(text, "�") {
		next := advance(column, char)

		switch {
		case char == '\t':
			shown = append(shown, strings.Repeat(" ", next-column)...)
		case unicode.IsControl(char):
			shown = utf8.AppendRune(append(shown, '^'), caret(char))
		default:
			shown = utf8.AppendRune(shown, char)
		}

		column = next
	}

	return string(shown)
}

// caret is the letter after "^" that shows a control character: "^@" to "^_" for the C0 codes, "^?" for the others.
func caret(char rune) rune {
	if char < ' ' {
		return char + '@'
	}

	return '?'
}
