package tui

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// The keys DecodeKeys names; any other key is the character it types.
const (
	KeyUp       = "up"
	KeyDown     = "down"
	KeyLeft     = "left"
	KeyRight    = "right"
	KeyPageUp   = "pgup"
	KeyPageDown = "pgdn"
	KeyHome     = "home"
	KeyEnd      = "end"
	// KeyShiftUp and the five keys after it are the moves with Shift.
	KeyShiftUp       = "shift-up"
	KeyShiftDown     = "shift-down"
	KeyShiftPageUp   = "shift-pgup"
	KeyShiftPageDown = "shift-pgdn"
	KeyShiftHome     = "shift-home"
	KeyShiftEnd      = "shift-end"
	KeyDelete        = "delete"
	KeyEnter         = "enter"
	KeyTab           = "tab"
	KeyBacktab       = "backtab"
	KeyEscape        = "esc"
	KeyBackspace     = "backspace"
	KeyHelp          = "f1"
	KeyInterrupt     = "ctrl-c"
	KeyRedraw        = "ctrl-l"
	KeySave          = "ctrl-s"
)

// Follow is the first line to show of a list of count lines, rows of them at once, so that the line at cursor shows:
// it scrolls from offset as little as the cursor needs, and never past the end of the list.
func Follow(cursor, offset, rows, count int) int {
	switch {
	case cursor < offset:
		offset = cursor
	case cursor >= offset+rows:
		offset = cursor - rows + 1
	}

	return max(min(offset, count-rows), 0)
}

// Move is position after key in a list of count lines that shows page of them at once, always within the list, and
// whether key moves: up and down, by a page, to the first line and to the last, also with the keys of less.
func Move(key string, position, count, page int) (int, bool) {
	moved := true

	switch key {
	case KeyUp, "k":
		position--
	case KeyDown, "j":
		position++
	case KeyPageUp:
		position -= page
	case KeyPageDown:
		position += page
	case KeyHome, "g":
		position = 0
	case KeyEnd, "G":
		position = count - 1
	default:
		moved = false
	}

	return max(min(position, count-1), 0), moved
}

// DecodeKeys names the keys that one read from the terminal holds.
func DecodeKeys(data []byte) []string {
	sequences := map[string]string{
		"\x1b[A": KeyUp, "\x1b[B": KeyDown, "\x1bOA": KeyUp, "\x1bOB": KeyDown,
		"\x1b[C": KeyRight, "\x1b[D": KeyLeft, "\x1bOC": KeyRight, "\x1bOD": KeyLeft, "\x1b[Z": KeyBacktab,
		"\x1b[5~": KeyPageUp, "\x1b[6~": KeyPageDown, "\x1b[3~": KeyDelete,
		"\x1b[H": KeyHome, "\x1b[F": KeyEnd, "\x1bOH": KeyHome, "\x1bOF": KeyEnd,
		"\x1b[1~": KeyHome, "\x1b[4~": KeyEnd, "\x1b[7~": KeyHome, "\x1b[8~": KeyEnd,
		// The moves with Shift, as xterm and rxvt send them.
		"\x1b[1;2A": KeyShiftUp, "\x1b[1;2B": KeyShiftDown, "\x1b[5;2~": KeyShiftPageUp, "\x1b[6;2~": KeyShiftPageDown,
		"\x1b[1;2H": KeyShiftHome, "\x1b[1;2F": KeyShiftEnd,
		"\x1b[a": KeyShiftUp, "\x1b[b": KeyShiftDown, "\x1b[5$": KeyShiftPageUp, "\x1b[6$": KeyShiftPageDown,
		"\x1b[7$": KeyShiftHome, "\x1b[8$": KeyShiftEnd,
		// F1 of xterm, of the VT220 and of the Linux console.
		"\x1bOP": KeyHelp, "\x1b[11~": KeyHelp, "\x1b[[A": KeyHelp,
	}

	var keys []string

	for len(data) > 0 {
		matched := false

		for sequence, key := range sequences {
			if strings.HasPrefix(string(data), sequence) {
				keys, data, matched = append(keys, key), data[len(sequence):], true

				break
			}
		}

		if matched {
			continue
		}

		switch char, size := utf8.DecodeRune(data); char {
		case '\x1b':
			// An unknown sequence, such as Insert, F2 or Ctrl-→, is skipped whole: neither its letters act as keys
			// nor it as Escape, which leaves a list or the editor.
			rest := skipSequence(data[size:])
			if len(rest) == len(data)-size {
				keys = append(keys, KeyEscape)
			}

			data = rest
		case '\x03':
			keys, data = append(keys, KeyInterrupt), data[size:]
		case '\x0c':
			keys, data = append(keys, KeyRedraw), data[size:]
		case '\x13':
			keys, data = append(keys, KeySave), data[size:]
		case '\x7f', '\b':
			keys, data = append(keys, KeyBackspace), data[size:]
		case '\r', '\n':
			keys, data = append(keys, KeyEnter), data[size:]
		case '\t':
			keys, data = append(keys, KeyTab), data[size:]
		default:
			keys, data = append(keys, string(char)), data[size:]
		}
	}

	return keys
}

// skipSequence skips the rest of an escape sequence: "[" or "O", parameters, and a final letter or "~"; or, from the
// Linux console, "[[" and a letter, as F2 sends.
func skipSequence(data []byte) []byte {
	if len(data) == 0 || (data[0] != '[' && data[0] != 'O') {
		return data
	}

	if len(data) > 1 && data[0] == '[' && data[1] == '[' {
		if len(data) < len("[[B") {
			return nil
		}

		return data[len("[[B"):]
	}

	for index := 1; index < len(data); index++ {
		if data[index] >= 0x40 && data[index] <= 0x7e {
			return data[index+1:]
		}
	}

	return nil
}

// splitKeys splits data, what reads from the terminal brought, into the keys it holds whole and what it ends with of
// a key that a next read completes: the start of an escape sequence, or of a character of UTF-8.
func splitKeys(data []byte) ([]byte, []byte) {
	// skipSequence tells a sequence without its final byte yet by nil.
	escape := bytes.LastIndexByte(data, '\x1b')
	if rest := data[escape+1:]; escape >= 0 &&
		(len(rest) == 0 || (rest[0] == '[' || rest[0] == 'O') && skipSequence(rest) == nil) {
		return data[:escape], data[escape:]
	}

	start := len(data) - 1
	for start > 0 && start > len(data)-utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}

	if start >= 0 && !utf8.FullRune(data[start:]) {
		return data[:start], data[start:]
	}

	return data, nil
}
