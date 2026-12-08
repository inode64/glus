package updatecmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// backslashed are the characters that bash's printf %q escapes with a backslash.
	backslashed = " \t\n!\"$&'()*,;<>?[\\]^`{|}"
	// named are the control characters that $'…' writes by letter, the letters in the same order.
	named   = "\a\b\t\n\v\f\r\x1b"
	letters = "abtnvfrE"
	// lastPrintable ends the printable ASCII characters; the C locale, which glus runs in, has no others.
	lastPrintable = '~'
)

var (
	errShellOperators = errors.New("shell operators are not supported")
	errUnbalanced     = errors.New("unbalanced quotes or unparseable value")
)

// formatCommand writes args as printf '%q ' does, so that logs and plans show commands as a shell reads them.
func formatCommand(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuote(arg)+" ")
	}

	return strings.Join(quoted, "")
}

// shellQuote quotes word as bash's printf %q does in the C locale.
func shellQuote(word string) string {
	if word == "" {
		return "''"
	}

	for index := range len(word) {
		if word[index] < ' ' || word[index] > lastPrintable {
			return ansiQuote(word)
		}
	}

	quoted := make([]byte, 0, len(word))

	for index := range len(word) {
		char := word[index]
		if strings.IndexByte(backslashed, char) >= 0 || char == '#' && index == 0 ||
			char == '~' && (index == 0 || word[index-1] == ':' || word[index-1] == '=') {
			quoted = append(quoted, '\\')
		}

		quoted = append(quoted, char)
	}

	return string(quoted)
}

// ansiQuote writes word as $'…', for words with control characters or bytes outside ASCII.
func ansiQuote(word string) string {
	quoted := []byte("$'")

	for index := range len(word) {
		char := word[index]

		switch letter := strings.IndexByte(named, char); {
		case letter >= 0:
			quoted = append(quoted, '\\', letters[letter])
		case char == '\\' || char == '\'':
			quoted = append(quoted, '\\', char)
		case char >= ' ' && char <= lastPrintable:
			quoted = append(quoted, char)
		default:
			quoted = fmt.Appendf(quoted, "\\%03o", char)
		}
	}

	return string(append(quoted, '\''))
}

// commandLabel names a command in the summary: its program, the one that env runs, and "(fetch)" after an emerge
// that only downloads.
func commandLabel(args []string) string {
	name, rest := args[0], args[1:]

	if baseName(name) == envProgram {
		for len(rest) > 0 && strings.Contains(rest[0], "=") {
			rest = rest[1:]
		}

		name = envProgram
		if len(rest) > 0 && rest[0] != "" {
			name, rest = rest[0], rest[1:]
		}
	}

	label := baseName(name)
	if strings.HasSuffix(label, emergeProgram) &&
		(slices.Contains(rest, "-f") || slices.Contains(rest, "--fetchonly")) {
		label += " (fetch)"
	}

	return label
}

// baseName is what follows the last slash, as ${name##*/} gives it.
func baseName(name string) string {
	return name[strings.LastIndexByte(name, '/')+1:]
}

// splitHook splits a hook command into its arguments as the shell would, without running or expanding anything:
// quotes and backslashes only.
func splitHook(value string) ([]string, error) {
	if strings.ContainsAny(value, ";|&<>`\n\r") || strings.Contains(value, "$(") {
		return nil, errShellOperators
	}

	return shellWords(value)
}

// shellWords splits value into words as the shell does with its quotes and backslashes, without expanding anything.
func shellWords(value string) ([]string, error) {
	var split splitter

	for index := range len(value) {
		split.take(value[index])
	}

	if split.quote != 0 || split.escaped {
		return nil, errUnbalanced
	}

	split.endWord()

	return split.args, nil
}

// splitter is the state of splitHook: the words so far, the one being read and the quote it is in.
type splitter struct {
	args             []string
	word             []byte
	quote            byte
	escaped, started bool
}

func (s *splitter) take(char byte) {
	switch {
	case s.escaped:
		// Within double quotes, a backslash only escapes the characters that are special there.
		if s.quote == '"' && strings.IndexByte("$\"\\", char) < 0 {
			s.word = append(s.word, '\\')
		}

		s.word, s.escaped = append(s.word, char), false
	case s.quote != 0:
		s.takeQuoted(char)
	case char == '\\':
		s.escaped, s.started = true, true
	case char == '\'' || char == '"':
		s.quote, s.started = char, true
	case char == ' ' || char == '\t':
		s.endWord()
	default:
		s.word, s.started = append(s.word, char), true
	}
}

// takeQuoted reads a character within quotes: single quotes keep backslashes, double quotes do not.
func (s *splitter) takeQuoted(char byte) {
	switch {
	case char == s.quote:
		s.quote = 0
	case char == '\\' && s.quote == '"':
		s.escaped = true
	default:
		s.word = append(s.word, char)
	}
}

func (s *splitter) endWord() {
	if s.started {
		s.args, s.word, s.started = append(s.args, string(s.word)), nil, false
	}
}
