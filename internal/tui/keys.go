package tui

import (
	"strings"
	"unicode/utf8"
)

// The keys DecodeKeys names; any other key is the character it types.
const (
	KeyUp        = "up"
	KeyDown      = "down"
	KeyLeft      = "left"
	KeyRight     = "right"
	KeyPageUp    = "pgup"
	KeyPageDown  = "pgdn"
	KeyHome      = "home"
	KeyEnd       = "end"
	KeyDelete    = "delete"
	KeyEnter     = "enter"
	KeyTab       = "tab"
	KeyBacktab   = "backtab"
	KeyEscape    = "esc"
	KeyInterrupt = "ctrl-c"
	KeyRedraw    = "ctrl-l"
)

// DecodeKeys names the keys that one read from the terminal holds.
func DecodeKeys(data []byte) []string {
	sequences := map[string]string{
		"\x1b[A": KeyUp, "\x1b[B": KeyDown, "\x1bOA": KeyUp, "\x1bOB": KeyDown,
		"\x1b[C": KeyRight, "\x1b[D": KeyLeft, "\x1bOC": KeyRight, "\x1bOD": KeyLeft, "\x1b[Z": KeyBacktab,
		"\x1b[5~": KeyPageUp, "\x1b[6~": KeyPageDown, "\x1b[3~": KeyDelete,
		"\x1b[H": KeyHome, "\x1b[F": KeyEnd, "\x1bOH": KeyHome, "\x1bOF": KeyEnd,
		"\x1b[1~": KeyHome, "\x1b[4~": KeyEnd, "\x1b[7~": KeyHome, "\x1b[8~": KeyEnd,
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
			keys = append(keys, KeyEscape)
			// An unknown sequence is skipped whole, so its letters do not act as keys.
			data = skipSequence(data[size:])
		case '\x03':
			keys, data = append(keys, KeyInterrupt), data[size:]
		case '\x0c':
			keys, data = append(keys, KeyRedraw), data[size:]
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

// skipSequence skips the rest of an escape sequence: "[" or "O", parameters, and a final letter or "~".
func skipSequence(data []byte) []byte {
	if len(data) == 0 || (data[0] != '[' && data[0] != 'O') {
		return data
	}

	for index := 1; index < len(data); index++ {
		if data[index] >= 0x40 && data[index] <= 0x7e {
			return data[index+1:]
		}
	}

	return nil
}
