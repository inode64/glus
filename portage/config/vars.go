package config

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/inode64/glus/fsroot"
)

const (
	// maxSourceDepth bounds nested "source" lines, so a file that sources itself fails instead of looping.
	maxSourceDepth = 8
	// syntaxContext is how many characters of a line a syntax error quotes.
	syntaxContext = 20
	// escapeLength is the length of a backslash and the character it escapes.
	escapeLength = 2
)

// ErrSyntax reports a configuration file that Portage would not read either.
var ErrSyntax = errors.New("invalid syntax")

// varParser reads the shell-like assignments of make.conf and make.defaults, as Portage's getconfig does:
// VAR=value, quotes, ${VAR} and $VAR expansion, "export" and "source".
type varParser struct {
	root *fsroot.Root
	// expand are the values that references to variables not set in the file expand to.
	expand map[string]string
	values map[string]string
	depth  int
}

// ReadVars reads the shell-like assignments of a file as Portage reads make.conf, without running anything:
// VAR=value, quotes, $VAR and ${VAR}, "export" and "source". References to variables that the file does not set
// expand to the values of expand. A missing file sets nothing; any other statement is an ErrSyntax.
func ReadVars(root *fsroot.Root, name string, expand map[string]string) (map[string]string, error) {
	return readVars(root, name, expand)
}

// readVars reads a variable file, or every file of a directory in name order. A missing file sets nothing.
func readVars(root *fsroot.Root, name string, expand map[string]string) (map[string]string, error) {
	parser := &varParser{root: root, expand: expand, values: map[string]string{}, depth: 0}

	err := parser.readPath(name)
	if err != nil {
		return nil, err
	}

	return parser.values, nil
}

func (p *varParser) readPath(name string) error {
	info, err := p.root.Lstat(name)
	if err != nil {
		return nil //nolint:nilerr // A missing file sets no variables.
	}

	if !info.IsDir() {
		return p.readFile(name)
	}

	for _, file := range listDir(p.root, name) {
		err = p.readFile(file)
		if err != nil {
			return err
		}
	}

	return nil
}

func (p *varParser) readFile(name string) error {
	content, err := p.root.ReadFile(name)
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	err = p.parse(name, []rune(string(content)))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	return nil
}

func (p *varParser) parse(name string, text []rune) error {
	for position := skipBlank(text, 0); position < len(text); position = skipBlank(text, position) {
		next, err := p.statement(name, text, position)
		if err != nil {
			return err
		}

		position = next
	}

	return nil
}

// statement reads the comment, export, source or assignment at position and returns where the next one starts.
func (p *varParser) statement(name string, text []rune, position int) (int, error) {
	if text[position] == '#' {
		return skipLine(text, position), nil
	}

	word, next := readName(text, position)

	switch word {
	case "export":
		return next, nil
	case "source", ".":
		value, after, err := p.readValue(text, skipSpaces(text, next))
		if err != nil {
			return 0, err
		}

		return after, p.source(name, value)
	}

	if word == "" || next >= len(text) || text[next] != '=' {
		context := string(text[position:min(len(text), position+syntaxContext)])

		return 0, fmt.Errorf("%w near %q", ErrSyntax, context)
	}

	value, after, err := p.readValue(text, next+1)
	if err != nil {
		return 0, err
	}

	p.values[word] = value

	return after, nil
}

func (p *varParser) source(from, name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: source without a file", ErrSyntax)
	case p.depth >= maxSourceDepth:
		return fmt.Errorf("%w: sources nested too deep", ErrSyntax)
	}

	if !strings.HasPrefix(name, "/") {
		name = path.Join(path.Dir(from), name)
	}

	p.depth++
	err := p.readPath(name)
	p.depth--

	return err
}

// readValue reads a word: unquoted text, '…' and "…" parts up to unquoted space or the end of the text.
func (p *varParser) readValue(text []rune, position int) (string, int, error) {
	var value []rune

	for position < len(text) && !unicode.IsSpace(text[position]) {
		var (
			part []rune
			err  error
		)

		part, position, err = p.readPart(text, position)
		if err != nil {
			return "", 0, err
		}

		value = append(value, part...)
	}

	return string(value), position, nil
}

// readPart reads one part of a word: a quoted string, an escaped character, an expansion or a character.
func (p *varParser) readPart(text []rune, position int) ([]rune, int, error) {
	switch char := text[position]; {
	case char == '\'':
		end := indexRune(text, position+1, '\'')
		if end < 0 {
			return nil, 0, fmt.Errorf("%w: unterminated '", ErrSyntax)
		}

		return text[position+1 : end], end + 1, nil
	case char == '"':
		return p.readDoubleQuoted(text, position+1)
	case char == '\\' && position+1 < len(text):
		if text[position+1] == '\n' {
			return nil, position + escapeLength, nil
		}

		return text[position+1 : position+escapeLength], position + escapeLength, nil
	case char == '$':
		expanded, end := p.expandAt(text, position)

		return []rune(expanded), end, nil
	default:
		return text[position : position+1], position + 1, nil
	}
}

func (p *varParser) readDoubleQuoted(text []rune, position int) ([]rune, int, error) {
	var value []rune

	for position < len(text) {
		char := text[position]

		switch {
		case char == '"':
			return value, position + 1, nil
		case char == '\\' && position+1 < len(text):
			value = append(value, unescape(text[position+1])...)
			position += escapeLength
		case char == '$':
			expanded, end := p.expandAt(text, position)
			value, position = append(value, []rune(expanded)...), end
		default:
			value, position = append(value, char), position+1
		}
	}

	return nil, 0, fmt.Errorf("%w: unterminated \"", ErrSyntax)
}

// unescape is what a backslash and next stand for within double quotes: next alone for the characters the shell
// escapes there, nothing for a line continuation, and both otherwise.
func unescape(next rune) []rune {
	switch {
	case strings.ContainsRune("$`\"\\", next):
		return []rune{next}
	case next == '\n':
		return nil
	default:
		return []rune{'\\', next}
	}
}

// expandAt expands $VAR or ${VAR} at position; a lone "$" stays.
func (p *varParser) expandAt(text []rune, position int) (string, int) {
	if position+1 < len(text) && text[position+1] == '{' {
		start := position + len("${")

		end := indexRune(text, start, '}')
		if end < 0 {
			return "$", position + 1
		}

		return p.lookup(string(text[start:end])), end + 1
	}

	name, end := readName(text, position+1)
	if name == "" {
		return "$", position + 1
	}

	return p.lookup(name), end
}

func (p *varParser) lookup(name string) string {
	if value, found := p.values[name]; found {
		return value
	}

	return p.expand[name]
}

func readName(text []rune, position int) (string, int) {
	start := position
	for position < len(text) && (text[position] == '_' || unicode.IsLetter(text[position]) ||
		(position > start && unicode.IsDigit(text[position]))) {
		position++
	}

	if position == start && position < len(text) && text[position] == '.' {
		return ".", position + 1
	}

	return string(text[start:position]), position
}

func skipBlank(text []rune, position int) int {
	for position < len(text) && unicode.IsSpace(text[position]) {
		position++
	}

	return position
}

func skipSpaces(text []rune, position int) int {
	for position < len(text) && (text[position] == ' ' || text[position] == '\t') {
		position++
	}

	return position
}

func skipLine(text []rune, position int) int {
	for position < len(text) && text[position] != '\n' {
		position++
	}

	return position
}

func indexRune(text []rune, position int, target rune) int {
	for ; position < len(text); position++ {
		if text[position] == target {
			return position
		}
	}

	return -1
}
