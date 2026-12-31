package config

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/conffile"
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
	// overrides hold, by file, what to read in place of what it holds.
	overrides map[string]string
	// spans are the assignments read, in order, and refs the variables that the value being read expands.
	spans []varSpan
	refs  []string
	depth int
	// shell reads ${VAR-word}, ${VAR:-word}, ${VAR+word} and ${VAR:+word}, and refuses any other expansion in
	// braces, for files that shells sourced. Portage does not read them in make.conf.
	shell bool
}

// varSpan is an assignment of the variable name in file: its value as written, raw, the variables it expands, and
// where it is, in characters: the name starts at start, the value at value, and the statement ends at end.
type varSpan struct {
	file, name, raw   string
	refs              []string
	start, value, end int
}

// ReadVars reads the shell-like assignments of a file that shells used to source, without running anything:
// VAR=value, quotes, $VAR and ${VAR}, ${VAR-word}, ${VAR:-word}, ${VAR+word} and ${VAR:+word}, "export" and
// "source". References to variables that the file does not set expand to the values of expand. A missing file sets
// nothing; any other statement or expansion is an ErrSyntax.
func ReadVars(root *fsroot.Root, name string, expand map[string]string) (map[string]string, error) {
	return parseVars(root, name, expand, true)
}

// ExpandShell expands value as a shell expands a double-quoted word, with the values of vars: $VAR, ${VAR},
// ${VAR-word}, ${VAR:-word}, ${VAR+word} and ${VAR:+word}. A backslash escapes $, `, " and \, and a " needs one.
func ExpandShell(value string, vars map[string]string) (string, error) {
	parser := &varParser{
		root: nil, expand: vars, values: map[string]string{}, overrides: nil, spans: nil, refs: nil, depth: 0,
		shell: true,
	}

	text := append([]rune(value), '"')

	expanded, end, err := parser.readDoubleQuoted(text, 0)
	if err != nil {
		return "", err
	}

	if end != len(text) {
		return "", fmt.Errorf("%w: escape the \" in %q", ErrSyntax, value)
	}

	return string(expanded), nil
}

// readVars reads a variable file as Portage does, or every file of a directory in name order. A missing file sets
// nothing.
func readVars(root *fsroot.Root, name string, expand map[string]string) (map[string]string, error) {
	return parseVars(root, name, expand, false)
}

func parseVars(root *fsroot.Root, name string, expand map[string]string, shell bool) (map[string]string, error) {
	parser := &varParser{
		root: root, expand: expand, values: map[string]string{}, overrides: nil, spans: nil, refs: nil, depth: 0,
		shell: shell,
	}

	err := parser.readPath(name)
	if err != nil {
		return nil, err
	}

	return parser.values, nil
}

// readPath reads a file of variables, or the files of a directory. As in Portage, a missing one and a link that leads
// nowhere set none. What another one that cannot be read sets is unknown, and an error.
func (p *varParser) readPath(name string) error {
	for file, err := range conffile.Files(p.root, name) {
		if fsroot.Absent(err) || errors.Is(err, fsroot.ErrLoop) {
			continue
		}

		if err == nil {
			err = p.readFile(file)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func (p *varParser) readFile(name string) error {
	content, overridden := p.overrides[name]
	if !overridden {
		read, err := p.root.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}

		content = string(read)
	}

	err := p.parse(name, []rune(content))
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

	// Portage reads its files with shlex, where "=" is a token of its own: blanks may surround it. A shell would
	// run "VAR = value" as a command.
	if !p.shell {
		next = skipSpaces(text, next)
	}

	if word == "" || next >= len(text) || text[next] != '=' {
		context := string(text[position:min(len(text), position+syntaxContext)])

		return 0, fmt.Errorf("%w near %q", ErrSyntax, context)
	}

	start := next + 1
	if !p.shell {
		start = skipSpaces(text, start)
	}

	p.refs = nil

	value, after, err := p.readValue(text, start)
	if err != nil {
		return 0, err
	}

	p.values[word] = value
	p.spans = append(p.spans, varSpan{
		file: name, name: word, raw: string(text[start:after]), refs: p.refs, start: position, value: start, end: after,
	})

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

	// Portage fails without the file, whose variables are then unknown; a shell goes on.
	_, err := p.root.Stat(name)
	if err != nil && !p.shell {
		return fmt.Errorf("%w: source: %w", ErrSyntax, err)
	}

	p.depth++
	err = p.readPath(name)
	p.depth--

	return err
}

// readValue reads a word: unquoted text, '…' and "…" parts up to unquoted space or the end of the text. For Portage,
// though not for a shell, an unquoted # ends it too, and starts a comment.
func (p *varParser) readValue(text []rune, position int) (string, int, error) {
	var value []rune

	for position < len(text) && !unicode.IsSpace(text[position]) && (p.shell || text[position] != '#') {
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

		value, err := p.expandSingleQuoted(text[position+1 : end])

		return value, end + 1, err
	case char == '"':
		return p.readDoubleQuoted(text, position+1)
	case char == '\\' && position+1 < len(text):
		if text[position+1] == '\n' {
			return nil, position + escapeLength, nil
		}

		return text[position+1 : position+escapeLength], position + escapeLength, nil
	case char == '$':
		expanded, end, err := p.expandAt(text, position)

		return []rune(expanded), end, err
	default:
		return text[position : position+1], position + 1, nil
	}
}

// expandSingleQuoted is what text stands for within single quotes: itself for a shell, but Portage takes every quote
// away before it expands the variables.
func (p *varParser) expandSingleQuoted(text []rune) ([]rune, error) {
	if p.shell {
		return text, nil
	}

	var value []rune

	for position := 0; position < len(text); {
		switch {
		case text[position] == '$':
			expanded, end, err := p.expandAt(text, position)
			if err != nil {
				return nil, err
			}

			value, position = append(value, []rune(expanded)...), end
		case text[position] == '\\' && position+1 < len(text) && strings.ContainsRune("$\\\n", text[position+1]):
			value = append(value, unescape(text[position+1])...)
			position += escapeLength
		default:
			value, position = append(value, text[position]), position+1
		}
	}

	return value, nil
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
			expanded, end, err := p.expandAt(text, position)
			if err != nil {
				return nil, 0, err
			}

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
func (p *varParser) expandAt(text []rune, position int) (string, int, error) {
	if position+1 < len(text) && text[position+1] == '{' {
		start := position + len("${")
		if p.shell {
			return p.expandBraces(text, start)
		}

		end := indexRune(text, start, '}')
		if end < 0 {
			return "$", position + 1, nil
		}

		return p.lookup(string(text[start:end])), end + 1, nil
	}

	name, end := readName(text, position+1)
	if name == "" {
		return "$", position + 1, nil
	}

	return p.lookup(name), end, nil
}

// expandBraces expands what follows "${" at position as a shell would: ${VAR}, or the word after "-", ":-", "+"
// or ":+" when VAR is set, empty or unset as the operator asks.
func (p *varParser) expandBraces(text []rune, position int) (string, int, error) {
	name, end := readName(text, position)
	if name == "" || name == "." || end >= len(text) {
		return "", 0, fmt.Errorf("%w: bad substitution near %q", ErrSyntax, quote(text, position))
	}

	if text[end] == '}' {
		return p.lookup(name), end + 1, nil
	}

	// With a colon, an empty value counts as unset.
	colon := text[end] == ':'
	if colon {
		end++
	}

	if end >= len(text) || (text[end] != '-' && text[end] != '+') {
		return "", 0, fmt.Errorf("%w: unsupported expansion of %s near %q", ErrSyntax, name, quote(text, position))
	}

	word, after, err := p.readWord(text, end+1)
	if err != nil {
		return "", 0, err
	}

	value, set := p.find(name)

	return alternative(text[end], value, set && (!colon || value != ""), word), after, nil
}

// alternative is what ${VAR-word} or ${VAR+word} stands for, as operator says, when VAR has value and counts as set
// or not.
func alternative(operator rune, value string, set bool, word string) string {
	switch {
	case operator == '-' && set:
		return value
	case operator == '-', set:
		return word
	default:
		return ""
	}
}

// readWord reads the word of an expansion, up to the brace that closes it.
func (p *varParser) readWord(text []rune, position int) (string, int, error) {
	var word []rune

	for position < len(text) {
		if text[position] == '}' {
			return string(word), position + 1, nil
		}

		var (
			part []rune
			err  error
		)

		part, position, err = p.readPart(text, position)
		if err != nil {
			return "", 0, err
		}

		word = append(word, part...)
	}

	return "", 0, fmt.Errorf("%w: unterminated ${", ErrSyntax)
}

func quote(text []rune, position int) string {
	return string(text[max(position-len("${"), 0):min(len(text), position+syntaxContext)])
}

func (p *varParser) lookup(name string) string {
	value, _ := p.find(name)

	return value
}

// find is the value of a variable and whether it is set, by the file or before it.
func (p *varParser) find(name string) (string, bool) {
	p.refs = append(p.refs, name)

	if value, found := p.values[name]; found {
		return value, true
	}

	value, found := p.expand[name]

	return value, found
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
