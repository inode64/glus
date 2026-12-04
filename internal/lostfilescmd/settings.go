package lostfilescmd

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/lostfiles/rules"
)

// settingsFile holds the defaults of a system for "glus lostfiles", within its tree.
const settingsFile = "/etc/portage/lostfiles.yml"

const (
	initKey    = "init"
	excludeKey = "exclude"
)

var errSettings = errors.New("invalid settings")

// settings are what settingsFile gives: the command line overrides init and adds to the exclusions.
type settings struct {
	// init is auto, openrc, systemd, or empty when the file does not say.
	init string
	// excludes are the patterns that the file's exclude list holds, each with its line.
	excludes []rules.Pattern
}

// rules are the exclusions as a rule file, or nil when there are none.
func (s settings) rules() *rules.File {
	if len(s.excludes) == 0 {
		return nil
	}

	section := rules.Section{Condition: rules.Condition{Terms: nil}, Patterns: s.excludes}

	return &rules.File{Name: settingsFile, Sections: []rules.Section{section}}
}

// readSettings reads settingsFile within the tree; a missing file gives no settings.
func readSettings(root *fsroot.Root) (settings, error) {
	content, err := root.ReadFile(settingsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return settings{init: "", excludes: nil}, nil
	}

	if err != nil {
		return settings{}, fmt.Errorf("settings: %w", err)
	}

	return parseSettings(string(content))
}

// parseSettings reads the YAML subset that settingsFile needs: a mapping of init to a scalar and of exclude to a
// list of scalars, one item per line. Anything else is an error rather than a guess, so that a value YAML would
// read differently is never applied. It reports every malformed line.
func parseSettings(text string) (settings, error) {
	var (
		parser   settingsParser
		problems []error
	)

	for index, line := range strings.Split(text, "\n") {
		err := parser.line(index+1, strings.TrimRight(strings.TrimSuffix(line, "\r"), " "))
		if err != nil {
			problems = append(problems, fmt.Errorf("%s:%d: %w", settingsFile, index+1, err))
		}
	}

	if len(problems) > 0 {
		return settings{}, errors.Join(problems...)
	}

	return parser.result, nil
}

type settingsParser struct {
	result settings
	// list is the key whose items the next lines may hold, and indent the indentation of its first item.
	list    string
	seen    []string
	indent  int
	started bool
}

func (p *settingsParser) line(number int, line string) error {
	content := strings.TrimLeft(line, " ")
	indented := len(content) < len(line)

	switch {
	// YAML readers disagree on tabs between tokens; spaces read the same in all of them.
	case strings.Contains(line, "\t"):
		return fmt.Errorf("%w: a tab; use spaces", errSettings)
	case content == "" || content[0] == '#':
		return nil
	case content == "---" && !p.started && !indented:
		p.started = true

		return nil
	}

	p.started = true

	if content == "-" || strings.HasPrefix(content, "- ") {
		return p.item(number, len(line)-len(content), content[1:])
	}

	if indented {
		return fmt.Errorf("%w: only list items may be indented", errSettings)
	}

	return p.key(content)
}

func (p *settingsParser) key(content string) error {
	key, rest, found := strings.Cut(content, ":")
	if !found || (rest != "" && rest[0] != ' ') {
		return fmt.Errorf("%w: %q is not a \"key: value\" line", errSettings, content)
	}

	if slices.Contains(p.seen, key) {
		return fmt.Errorf("%w: %s is set twice", errSettings, key)
	}

	p.seen = append(p.seen, key)
	p.list, p.indent = "", -1

	switch key {
	case initKey:
		value, err := scalar(rest)
		if err != nil {
			return err
		}

		if value != "" && !isInitSystem(value) {
			return fmt.Errorf("%w: init takes %s, %s or %s, not %q", errSettings, autoInit, openrcInit, systemdInit,
				value)
		}

		p.result.init = value
	case excludeKey:
		// Only an empty value opens the list: after "~" or "null", YAML reads indented lines as more text.
		switch value := strings.TrimSpace(withoutComment(rest)); {
		case value == "":
			p.list = excludeKey
		case value != "[]" && !isNull(value):
			return fmt.Errorf("%w: list the exclude patterns below it, one per line after \"- \"", errSettings)
		}
	default:
		return fmt.Errorf("%w: unknown key %q; the keys are %s and %s", errSettings, key, initKey, excludeKey)
	}

	return nil
}

func (p *settingsParser) item(number, indent int, rest string) error {
	switch {
	case p.list != excludeKey:
		return fmt.Errorf("%w: a list item outside the exclude list", errSettings)
	case p.indent >= 0 && indent != p.indent:
		// YAML would read a more indented item as more text of the one above.
		return fmt.Errorf("%w: the items of the exclude list do not line up", errSettings)
	}

	p.indent = indent

	value, err := scalar(rest)
	if err != nil {
		return err
	}

	pattern, err := rules.ParsePattern(value)
	if err != nil {
		return fmt.Errorf("%w: %w", errSettings, err)
	}

	pattern.Line = number
	p.result.excludes = append(p.result.excludes, pattern)

	return nil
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

	value := strings.TrimRight(withoutComment(text), " ")

	switch {
	case value == "" || isNull(value):
		return "", nil
	case strings.ContainsRune("[]{}&*!|>%@`,?:-", rune(value[0])) ||
		strings.Contains(value, ": ") || strings.HasSuffix(value, ":"):
		return "", fmt.Errorf("%w: quote %q, which YAML reads as more than text", errSettings, value)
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
					errSettings, text)
			}

			value = append(value, text[position+1])
			position++
		default:
			value = append(value, char)
		}
	}

	return "", fmt.Errorf("%w: %s lacks its closing quote", errSettings, text)
}

// afterQuote checks what follows a closing quote: nothing, or a comment after a space.
func afterQuote(rest string) error {
	comment := strings.TrimLeft(rest, " ")
	if comment == "" || (comment[0] == '#' && len(comment) < len(rest)) {
		return nil
	}

	return fmt.Errorf("%w: %q follows a quoted value", errSettings, rest)
}

// withoutComment cuts a comment off a plain value: in YAML a "#" starts one only after a space.
func withoutComment(text string) string {
	value, _, _ := strings.Cut(text, " #")

	return value
}

// isNull reports whether a plain value is one that YAML reads as no value.
func isNull(value string) bool {
	return value == "~" || value == "null" || value == "Null" || value == "NULL"
}

// addExclusion adds pattern to the exclude list of settingsFile within the tree, and creates the file when it is
// missing. The rest of the file stays as it is, comments included. It reports false when the list already holds
// pattern.
func addExclusion(root *fsroot.Root, pattern string) (bool, error) {
	item, err := yamlItem(pattern)
	if err != nil {
		return false, err
	}

	// The file may be a link, such as one into a configuration repository: write where it points.
	name, err := root.Realpath(settingsFile)
	if errors.Is(err, fs.ErrNotExist) {
		name, err = settingsFile, nil
	}

	if err != nil {
		return false, fmt.Errorf("settings: %w", err)
	}

	content, err := root.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("settings: %w", err)
	}

	current, err := parseSettings(string(content))
	if err != nil {
		return false, err
	}

	for _, existing := range current.excludes {
		if existing.Text == pattern {
			return false, nil
		}
	}

	text := withExclusion(string(content), item)

	// Written only when it reads back as the same settings with one more exclusion.
	updated, err := parseSettings(text)
	if err != nil || updated.init != current.init || len(updated.excludes) != len(current.excludes)+1 ||
		!slices.ContainsFunc(updated.excludes, func(p rules.Pattern) bool { return p.Text == pattern }) {
		return false, fmt.Errorf("%w: cannot add %q to %s", errSettings, pattern, settingsFile)
	}

	return true, atomicfile.Replace(root.Host(name), []byte(text))
}

// yamlItem writes pattern as a list item of settingsFile: plain when it reads back unchanged, else quoted.
func yamlItem(pattern string) (string, error) {
	// YAML holds UTF-8 text only, without control characters but in escapes that the parser does not take.
	if !utf8.ValidString(pattern) || strings.ContainsFunc(pattern, unicode.IsControl) {
		return "", fmt.Errorf("%w: %q holds bytes that YAML cannot hold; use a rule file of %s", errSettings,
			pattern, rules.DefaultConfigDir)
	}

	quotedItem := "'" + strings.ReplaceAll(pattern, "'", "''") + "'"

	for _, item := range []string{pattern, quotedItem} {
		parsed, err := parseSettings("exclude:\n  - " + item + "\n")
		if err == nil && len(parsed.excludes) == 1 && parsed.excludes[0].Text == pattern {
			return item, nil
		}
	}

	return "", fmt.Errorf("%w: %q cannot be written in %s", errSettings, pattern, settingsFile)
}

// withExclusion adds item to the exclude list of text, after its last item.
func withExclusion(text, item string) string {
	lines := strings.SplitAfter(text, "\n")
	key := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, excludeKey+":") })

	if key < 0 {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}

		return text + excludeKey + ":\n  - " + item + "\n"
	}

	newline := "\n"
	if strings.HasSuffix(lines[key], "\r\n") {
		newline = "\r\n"
	}

	// "exclude: []" or a null value becomes the head of a list.
	value := strings.TrimSpace(withoutComment(strings.TrimRight(lines[key][len(excludeKey)+1:], "\r\n")))
	if value != "" {
		lines[key] = excludeKey + ":" + newline
	}

	after, indent := key, "  "
	if value == "" {
		after, indent = lastItem(lines, key, after, indent)
	}

	if !strings.HasSuffix(lines[after], "\n") {
		lines[after] += newline
	}

	return strings.Join(slices.Insert(lines, after+1, indent+"- "+item+newline), "")
}

// lastItem finds the last item of the list whose key is at line key, and its indentation; without items it
// returns after and indent.
func lastItem(lines []string, key, after int, indent string) (int, string) {
	for index := key + 1; index < len(lines); index++ {
		line := strings.TrimRight(lines[index], "\r\n")
		content := strings.TrimLeft(line, " ")

		switch {
		case content == "-" || strings.HasPrefix(content, "- "):
			after, indent = index, line[:len(line)-len(content)]
		case content != "" && content[0] != '#':
			return after, indent
		}
	}

	return after, indent
}
