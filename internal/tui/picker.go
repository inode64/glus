package tui

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// pickerChrome are the lines of a Picker around its rows: the header, the status and the keys.
const pickerChrome = 3

// Choice is an item of a Picker, in or out of its action.
type Choice struct {
	// Name is how the status line names it; Row what the list shows of it, after its state.
	Name string
	Row  string
	// Locked is the state of a choice that stays out of the action whatever the keys, such as "kept", and Why tells
	// why on the status line, such as "running"; Locked is empty for a choice that the keys take in and out.
	Locked string
	Why    string
	// Out tells that it is left out of the action.
	Out bool
}

// Chosen reports whether the action includes this choice.
func (c Choice) Chosen() bool {
	return !c.Out && c.Locked == ""
}

// Line is a line of the details of a choice, with the escape sequence of its colour or none.
type Line struct {
	Style string
	Text  string
}

// Picker is a full-screen list of choices, each in or out of an action that one key runs, with the details of one
// on a page of their own. Space or x takes the choice under the cursor in or out, Enter shows its details, n and p
// the next and previous, and the key of the action closes the list, after a question when it asks one; q closes it
// without the action.
type Picker struct {
	// Header is the first line of the list, drawn again after each key, so that it can count the choices in.
	Header func() string
	// Details are the lines that tell more of the choice at index; without them Enter does nothing.
	Details func(index int) []Line
	// Confirm is the question that the action asks before it runs, answered with y; without it, it runs at once.
	Confirm func() string
	// Keys acts on the keys of the list that the picker does not take itself, such as one that sorts the choices.
	Keys func(key string)
	// In and Out are the states of the choices in and out of the action, as the rows tell them, and InNote and
	// OutNote what the status line says when a choice goes in or out, after its name. ActKey is the key of the
	// action, which In names at the foot of the list, or Acts when it does more than that.
	In, Out         string
	InNote, OutNote string
	ActKey, Acts    string
	// Toggles tells at the foot of the list what Space and x do, such as "keep/remove", Opens what Enter shows, such
	// as "paths", and MoreKeys the keys that Keys takes, such as "s: sort".
	Toggles  string
	Opens    string
	MoreKeys string
	// Elsewhere is the --root of another system than the running one, where the action does not run, or empty.
	Elsewhere string
	// Empty is what the status line says when the action has nothing to act on, which then does not run; without it,
	// the action runs all the same.
	Empty   string
	Status  string
	Choices []Choice
	// details are the lines of the choice whose index is open, which is -1 on the list.
	details []Line
	open    int
	cursor  int
	offset  int
	scroll  int
	// Linked takes in and out together the choices that are not locked and share a Name, such as the rows of one
	// package under several advisories.
	Linked bool
	// asking tells that the next key answers the question of the action.
	asking bool
	// Acted tells that the list closed to run the action.
	Acted bool
}

// NewPicker is a picker of choices, all of them in the action but the locked ones and those already out, with no
// details open. The caller sets the rest.
func NewPicker(choices []Choice) *Picker {
	return &Picker{
		Header: func() string { return "" }, Details: nil, Confirm: nil, Keys: nil,
		In: "", Out: "", InNote: "", OutNote: "", ActKey: "", Acts: "", Toggles: "", Opens: "", MoreKeys: "",
		Elsewhere: "", Empty: "", Status: "", Linked: false,
		Choices: choices, details: nil, open: -1, cursor: 0, offset: 0, scroll: 0, asking: false, Acted: false,
	}
}

// NewRemoval is a picker whose action, on r, removes the choices in it; Space keeps one out, which kept tells on the
// status line, such as "kept for this run".
func NewRemoval(choices []Choice, kept string) *Picker {
	picker := NewPicker(choices)
	picker.In, picker.Out, picker.InNote, picker.OutNote = "remove", "keep", "back in the removal", kept
	picker.ActKey, picker.Toggles = "r", "keep/remove"

	return picker
}

// NewEmerge is a picker whose action, on e, runs emerge on the choices in it to verb them, such as "rebuild"; Space
// leaves one out.
func NewEmerge(choices []Choice, verb string) *Picker {
	picker := NewPicker(choices)
	picker.In, picker.Out, picker.InNote, picker.OutNote = verb, "excluded", "back in the "+verb,
		"left out of the "+verb
	picker.ActKey, picker.Toggles = "e", "exclude/include"

	return picker
}

// Handle acts on a key. It reports whether the list closes: with q on the list, Ctrl-C anywhere, or the action.
func (p *Picker) Handle(_ context.Context, key string, rows int, _ func()) bool {
	page := max(rows-pickerChrome, 1)

	switch {
	case key == KeyInterrupt:
		// Even at the question of the action, which it does not run.
		return true
	case p.asking:
		p.asking = false
		p.Acted = key == "y" || key == "Y"

		if !p.Acted {
			p.Status = "not done"
		}

		return p.Acted
	case key == p.ActKey && p.ActKey != "":
		return p.act()
	case p.open >= 0:
		p.handleDetails(key, page)

		return false
	}

	switch key {
	case "q", KeyEscape:
		return true
	case KeyEnter, KeyRight, "l":
		p.show(p.cursor)
	case " ", "x":
		p.Toggle(p.cursor)
	default:
		var moved bool

		p.cursor, moved = Move(key, p.cursor, len(p.Choices), page)
		if !moved && p.Keys != nil {
			p.Keys(key)
		}
	}

	return false
}

// View draws the list or the details of a choice, rows lines of at most columns characters.
func (p *Picker) View(rows, columns int) []string {
	body := max(rows-pickerChrome, 1)

	if p.open >= 0 {
		return p.viewDetails(body, columns)
	}

	p.offset = Follow(p.cursor, p.offset, body, len(p.Choices))
	width := p.stateWidth()
	lines := []string{Header(p.Header(), columns)}

	for row := range body {
		index := p.offset + row

		switch {
		case index >= len(p.Choices):
			lines = append(lines, "")
		case index == p.cursor:
			lines = append(lines, Highlight("", p.row(index, width), columns))
		default:
			lines = append(lines, Fit(p.row(index, width), columns))
		}
	}

	return append(lines, Fit(p.Status, columns), Fit(p.listKeys(), columns))
}

// Cursor is the index of the choice under the cursor.
func (p *Picker) Cursor() int {
	return p.cursor
}

// SetCursor puts the cursor on the choice at index, within the list.
func (p *Picker) SetCursor(index int) {
	p.cursor = max(min(index, len(p.Choices)-1), 0)
}

// Chosen are the indexes of the choices in the action.
func (p *Picker) Chosen() []int {
	chosen := make([]int, 0, len(p.Choices))

	for index, choice := range p.Choices {
		if choice.Chosen() {
			chosen = append(chosen, index)
		}
	}

	return chosen
}

// Pick are those of items, one for each choice and in their order, whose choices are in the action.
func (p *Picker) Pick[T any](items []T) []T {
	chosen := p.Chosen()
	picked := make([]T, 0, len(chosen))

	for _, index := range chosen {
		picked = append(picked, items[index])
	}

	return picked
}

// Toggle takes the choice at index in or out of the action, unless it is locked, and tells it on the status line.
func (p *Picker) Toggle(index int) {
	if index < 0 || index >= len(p.Choices) {
		return
	}

	choice := &p.Choices[index]

	switch {
	case choice.Locked != "":
		p.Status = choice.Name + ": " + choice.Locked
		if choice.Why != "" {
			p.Status += ": " + choice.Why
		}
	case choice.Out:
		p.set(index, false)
		p.Status = choice.Name + " " + p.InNote
	default:
		p.set(index, true)
		p.Status = choice.Name + " " + p.OutNote
	}
}

// set takes the choice at index in or out of the action, and with Linked the others of its name that are not locked.
func (p *Picker) set(index int, out bool) {
	for other := range p.Choices {
		linked := p.Linked && p.Choices[other].Locked == "" && p.Choices[other].Name == p.Choices[index].Name
		if other == index || linked {
			p.Choices[other].Out = out
		}
	}
}

// act reports whether the list closes to run the action, at once or after its question. Else it tells why not.
func (p *Picker) act() bool {
	if p.Elsewhere != "" {
		p.Status = p.ActKey + " acts on the running system alone, not on --root " + p.Elsewhere

		return false
	}

	if p.Empty != "" && len(p.Chosen()) == 0 {
		p.Status = p.Empty

		return false
	}

	if p.Confirm != nil {
		p.asking = true
		p.Status = p.Confirm() + " y/N"

		return false
	}

	p.Acted = true

	return true
}

func (p *Picker) handleDetails(key string, page int) {
	switch key {
	case "q", KeyEscape, KeyLeft, "h":
		p.open = -1
	case " ", "x":
		p.Toggle(p.open)
		// The details may tell what the action does with the choice.
		p.details = p.Details(p.open)
	case "n", KeyTab:
		p.show(p.open + 1)
	case "p", KeyBacktab:
		p.show(p.open - 1)
	default:
		// The last position shows the last page of the details.
		p.scroll, _ = Move(key, p.scroll, len(p.details)-page+1, page)
	}
}

// show opens the details of the choice at index, when there is one and the picker has details, and puts the cursor
// of the list on it.
func (p *Picker) show(index int) {
	if p.Details == nil || index < 0 || index >= len(p.Choices) {
		return
	}

	p.open, p.cursor, p.scroll = index, index, 0
	p.details = p.Details(index)
}

// viewDetails draws the details of the open choice, from the line scrolled to.
func (p *Picker) viewDetails(body, columns int) []string {
	header := fmt.Sprintf("%s  %s  %d of %d", p.state(p.open), p.Choices[p.open].Row, p.open+1, len(p.Choices))
	lines := []string{Header(header, columns)}

	for row := range body {
		index := p.scroll + row
		if index >= len(p.details) {
			lines = append(lines, "")

			continue
		}

		line := p.details[index]

		text := Fit(line.Text, columns)
		if line.Style != "" {
			text = line.Style + text + Plain
		}

		lines = append(lines, text)
	}

	return append(lines, Fit(p.Status, columns), Fit(p.detailKeys(), columns))
}

// listKeys are the keys at the foot of the list.
func (p *Picker) listKeys() string {
	keys := []string{"↑↓ PgUp PgDn Home End: move"}
	if p.Details != nil {
		keys = append(keys, "Enter: "+p.Opens)
	}

	keys = append(keys, "Space x: "+p.Toggles)
	if p.MoreKeys != "" {
		keys = append(keys, p.MoreKeys)
	}

	return strings.Join(append(keys, p.ActKey+": "+cmp.Or(p.Acts, p.In), "q: quit"), "  ")
}

// detailKeys are the keys at the foot of the details.
func (p *Picker) detailKeys() string {
	return "↑↓ PgUp PgDn Home End: scroll  n p: next/previous  Space x: " + p.Toggles + "  " + p.ActKey + ": " +
		cmp.Or(p.Acts, p.In) + "  q: back"
}

// row is the line of the choice at index on the list: its state, in a column width wide, and its row.
func (p *Picker) row(index, width int) string {
	return fmt.Sprintf("%-"+strconv.Itoa(width)+"s  %s", p.state(index), p.Choices[index].Row)
}

func (p *Picker) state(index int) string {
	choice := p.Choices[index]

	switch {
	case choice.Locked != "":
		return choice.Locked
	case choice.Out:
		return p.Out
	default:
		return p.In
	}
}

// stateWidth is the width of the column of the states: that of the longest.
func (p *Picker) stateWidth() int {
	width := max(utf8.RuneCountInString(p.In), utf8.RuneCountInString(p.Out))

	for _, choice := range p.Choices {
		width = max(width, utf8.RuneCountInString(choice.Locked))
	}

	return width
}
