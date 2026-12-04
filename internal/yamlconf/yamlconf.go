// Package yamlconf reads the subset of YAML that the settings files of glus use. A document maps keys to a scalar,
// to a list of scalars, one item per line, or to a section, which maps keys to scalars. Anything else is an error
// rather than a guess, so that a value that another YAML reader would read differently is never applied.
package yamlconf

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalid reports a line that the subset does not read.
var ErrInvalid = errors.New("invalid settings")

// Kind is what a key holds.
type Kind int

const (
	// Scalar is one value: empty for a key without one, or with a null.
	Scalar Kind = iota
	// List is a list of scalars.
	List
	// Section maps keys to scalars.
	Section
)

// Entry is a key with what it holds.
type Entry struct {
	Key string
	// Value is the value of a Scalar.
	Value string
	// Items are the values of a List.
	Items []Item
	// Fields are the keys of a Section, in the order of the document.
	Fields []Entry
	Line   int
	Kind   Kind
}

// Item is a value of a list, with its line.
type Item struct {
	Value string
	Line  int
}

// Parse reads text, which errors name as name, into its keys in the order of the document. It reports every
// malformed line.
func Parse(name, text string) ([]Entry, error) {
	parsing := parser{entries: nil, block: -1, indent: -1, started: false}

	var problems []error

	for index, line := range strings.Split(text, "\n") {
		err := parsing.line(strings.TrimRight(strings.TrimSuffix(line, "\r"), " "), index+1)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s:%d: %w", name, index+1, err))
		}
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	return parsing.entries, nil
}

type parser struct {
	entries []Entry
	// block is the index of the key whose list or section the next lines may hold, or -1, and indent the
	// indentation of its first line, or -1 before it.
	block, indent int
	started       bool
}

func (p *parser) line(line string, number int) error {
	content := strings.TrimLeft(line, " ")
	indent := len(line) - len(content)

	switch {
	// YAML readers disagree on tabs between tokens; spaces read the same in all of them.
	case strings.Contains(line, "\t"):
		return fmt.Errorf("%w: a tab; use spaces", ErrInvalid)
	case content == "" || content[0] == '#':
		return nil
	case content == "---" && !p.started && indent == 0:
		p.started = true

		return nil
	}

	p.started = true

	switch {
	case content == "-" || strings.HasPrefix(content, "- "):
		return p.item(number, indent, content[1:])
	case indent > 0:
		return p.field(number, indent, content)
	default:
		return p.key(number, content)
	}
}

func (p *parser) key(number int, content string) error {
	p.block, p.indent = -1, -1

	key, rest, err := splitKey(content)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(p.entries, func(entry Entry) bool { return entry.Key == key }) {
		return fmt.Errorf("%w: %s is set twice", ErrInvalid, key)
	}

	entry := Entry{Key: key, Value: "", Items: nil, Fields: nil, Line: number, Kind: Scalar}

	// Only an empty value opens a list or a section: after "~" or "null", YAML reads indented lines as more text.
	switch value := strings.TrimSpace(CutComment(rest)); value {
	case "":
		p.block = len(p.entries)
	case "[]":
		entry.Kind = List
	case "{}":
		entry.Kind = Section
	default:
		if strings.ContainsRune("[{", rune(value[0])) {
			return fmt.Errorf("%w: write what %s holds below it, one per line: an item after \"- \" or a key",
				ErrInvalid, key)
		}

		entry.Value, err = scalar(rest)
		if err != nil {
			return err
		}
	}

	p.entries = append(p.entries, entry)

	return nil
}

// open is the key whose list or section the next lines may hold, or nil.
func (p *parser) open() *Entry {
	if p.block < 0 {
		return nil
	}

	return &p.entries[p.block]
}

func (p *parser) item(number, indent int, rest string) error {
	block := p.open()

	switch {
	case block == nil || (p.indent >= 0 && block.Kind != List):
		return fmt.Errorf("%w: a list item outside a list", ErrInvalid)
	case p.indent >= 0 && indent != p.indent:
		// YAML would read a more indented item as more text of the one above.
		return fmt.Errorf("%w: the items of %s do not line up", ErrInvalid, block.Key)
	}

	value, err := scalar(rest)
	if err != nil {
		return err
	}

	p.indent, block.Kind = indent, List
	block.Items = append(block.Items, Item{Value: value, Line: number})

	return nil
}

// field reads a key of a section. Its value is a scalar: sections hold nothing deeper.
func (p *parser) field(number, indent int, content string) error {
	block := p.open()

	switch {
	case block == nil || (p.indent >= 0 && block.Kind != Section):
		return fmt.Errorf("%w: only list items and the keys of a section may be indented", ErrInvalid)
	case p.indent >= 0 && indent != p.indent:
		return fmt.Errorf("%w: the keys of %s do not line up", ErrInvalid, block.Key)
	}

	key, rest, err := splitKey(content)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(block.Fields, func(field Entry) bool { return field.Key == key }) {
		return fmt.Errorf("%w: %s of %s is set twice", ErrInvalid, key, block.Key)
	}

	value, err := scalar(rest)
	if err != nil {
		return err
	}

	p.indent, block.Kind = indent, Section
	block.Fields = append(block.Fields, Entry{
		Key: key, Value: value, Items: nil, Fields: nil, Line: number,
		Kind: Scalar,
	})

	return nil
}

// splitKey splits a "key: value" line. A key is a plain name, so that a quoted or complex key never reads as one.
func splitKey(content string) (string, string, error) {
	key, rest, found := strings.Cut(content, ":")
	if !found || (rest != "" && rest[0] != ' ') || !plainName(key) {
		return "", "", fmt.Errorf("%w: %q is not a \"key: value\" line", ErrInvalid, content)
	}

	return key, rest, nil
}

func plainName(key string) bool {
	if key == "" || strings.ContainsRune(".-", rune(key[0])) {
		return false
	}

	return !strings.ContainsFunc(key, func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') &&
			!strings.ContainsRune("_.-", char)
	})
}

// scalar reads a scalar that ends its line, plain or quoted, with an optional comment after it. A plain value
// that YAML would read as something else, such as a mapping, an alias or a flow collection, is an error.
func scalar(text string) (string, error) {
	text = strings.TrimLeft(text, " ")

	switch {
	case text == "" || text[0] == '#':
		return "", nil
	case text[0] == '\'' || text[0] == '"':
		return quoted(text)
	}

	value := strings.TrimRight(CutComment(text), " ")

	switch {
	case value == "" || isNull(value):
		return "", nil
	case strings.ContainsRune("[]{}&*!|>%@`,?:-", rune(value[0])) ||
		strings.Contains(value, ": ") || strings.HasSuffix(value, ":"):
		return "", fmt.Errorf("%w: quote %q, which YAML reads as more than text", ErrInvalid, value)
	}

	return value, nil
}

// quoted reads a 'single' or "double" quoted scalar on one line. Double quotes take only the escapes \\, \" and
// \/, the ones a path needs.
func quoted(text string) (string, error) {
	quote := text[0]

	var value []byte

	for position := 1; position < len(text); position++ {
		char := text[position]

		switch {
		case char == quote && quote == '\'' && position+1 < len(text) && text[position+1] == '\'':
			value = append(value, '\'')
			position++
		case char == quote:
			return string(value), afterQuote(text[position+1:])
		case char == '\\' && quote == '"':
			if position+1 == len(text) || !strings.ContainsRune(`\"/`, rune(text[position+1])) {
				return "", fmt.Errorf("%w: %s holds an escape other than \\\\, \\\" and \\/; use single quotes",
					ErrInvalid, text)
			}

			value = append(value, text[position+1])
			position++
		default:
			value = append(value, char)
		}
	}

	return "", fmt.Errorf("%w: %s lacks its closing quote", ErrInvalid, text)
}

// afterQuote checks what follows a closing quote: nothing, or a comment after a space.
func afterQuote(rest string) error {
	comment := strings.TrimLeft(rest, " ")
	if comment == "" || (comment[0] == '#' && len(comment) < len(rest)) {
		return nil
	}

	return fmt.Errorf("%w: %q follows a quoted value", ErrInvalid, rest)
}

// CutComment cuts a comment off a plain value: in YAML a "#" starts one only after a space.
func CutComment(text string) string {
	value, _, _ := strings.Cut(text, " #")

	return value
}

// isNull reports whether a plain value is one that YAML reads as no value.
func isNull(value string) bool {
	return value == "~" || value == "null" || value == "Null" || value == "NULL"
}
