// Package rules reads the rules that tell which paths without an owning package are expected on a system: the
// files a program creates at run time, caches, logs and local configuration.
//
// A rule file holds one absolute path pattern per line, under optional condition headers:
//
//	# A comment takes a whole line.
//	/etc/ld.so.cache                         applies on every system
//	[sys-process/cronie | sys-process/fcron] applies when one of these packages is installed
//	/var/spool/cron/
//	[!sys-apps/systemd]                      applies when the package is not installed
//	[init:openrc]                            applies under this init system
//	[*]                                      applies on every system again
//	/var/log/messages*
//	/usr/lib*/python3.*/**/__pycache__/
//
//	dir /var/cache                           a directory expected like a recorded one
//
// A header applies to the patterns below it until the next header. Each pattern component is matched with
// path.Match, and a "**" component matches any number of components, none included. A pattern that ends in "/"
// matches directories only. A pattern that matches a directory covers everything below it, except a "dir" line:
// it matches directories only, which then count as recorded, so what they hold is still checked.
//
// Rules only ever accept paths, so their order changes nothing but which rule an explanation names first.
package rules

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

const (
	anyHeader    = "*"
	initPrefix   = "init:"
	negation     = "!"
	globstar     = "**"
	knownPrefix  = "dir "
	maxLineBytes = 64 << 10
)

// ErrSyntax reports a rule file that does not follow the format.
var ErrSyntax = errors.New("invalid rule")

var initPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// File is a parsed rule file.
type File struct {
	// Name identifies the file in messages: its path below its directory for shipped files, such as
	// "net-print/cups.conf", and its path otherwise, within the tree for drop-ins.
	Name     string
	Sections []Section
}

// Section is a condition header and the patterns below it.
type Section struct {
	Condition Condition
	Patterns  []Pattern
}

// Pattern is one rule line.
type Pattern struct {
	// Text is the pattern as written, a trailing "/" included.
	Text  string
	parts []component
	Line  int
	// DirOnly is set by a trailing "/" and by Known.
	DirOnly bool
	// Known is set by a "dir" line: the directories it matches count as recorded instead of being covered.
	Known bool
}

// Condition is a header: it holds when any of its terms does. The zero Condition always holds.
type Condition struct {
	Terms []Term
}

// Term is one alternative of a header.
type Term struct {
	// Package is "category/name" for a package term.
	Package string
	// Init is the init system of an init term.
	Init    string
	Negated bool
}

// Env is the system that rules are compiled for.
type Env struct {
	// Installed reports whether a version of the package "category/name" is installed.
	Installed func(cp string) bool
	// RealDir resolves the symbolic links of a directory within the system, or is nil. Compile resolves the
	// literal directories at the start of each pattern with it, so "/lib/modules" also matches on a system where
	// /lib links to /usr/lib: scans match patterns against paths with every directory resolved.
	RealDir func(dir string) string
	// Init is the init system, such as "openrc" or "systemd", or empty when it is unknown.
	Init string
}

type component struct {
	text    string
	literal bool
	double  bool
}

// Parse reads a rule file. It reports every malformed line, each as "name:line: …", and then returns no file.
func Parse(name string, r io.Reader) (*File, error) {
	file := &File{Name: name, Sections: []Section{{Condition: Condition{Terms: nil}, Patterns: nil}}}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineBytes)

	var problems []error

	for number := 1; scanner.Scan(); number++ {
		line := strings.TrimSpace(scanner.Text())

		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			condition, err := parseHeader(line)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s:%d: %w", name, number, err))

				continue
			}

			file.Sections = append(file.Sections, Section{Condition: condition, Patterns: nil})
		default:
			pattern, err := parseLine(line)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s:%d: %w", name, number, err))

				continue
			}

			pattern.Line = number
			last := &file.Sections[len(file.Sections)-1]
			last.Patterns = append(last.Patterns, pattern)
		}
	}

	err := scanner.Err()
	if err != nil {
		problems = append(problems, fmt.Errorf("read %s: %w", name, err))
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	return file, nil
}

// parseLine parses a pattern line, plain or "dir".
func parseLine(line string) (Pattern, error) {
	known, isKnown := strings.CutPrefix(line, knownPrefix)
	if !isKnown {
		return ParsePattern(line)
	}

	pattern, err := ParsePattern(strings.TrimSpace(known))
	pattern.Known, pattern.DirOnly = true, true

	return pattern, err
}

// ParsePattern parses one pattern, as a plain line holds it.
func ParsePattern(text string) (Pattern, error) {
	trimmed := strings.TrimSuffix(text, "/")

	switch {
	case !strings.HasPrefix(text, "/"):
		return Pattern{}, fmt.Errorf("%w: %q is not absolute", ErrSyntax, text)
	case trimmed == "" || path.Clean(trimmed) != trimmed:
		return Pattern{}, fmt.Errorf("%w: %q is not a clean path below /", ErrSyntax, text)
	}

	names := strings.Split(trimmed[1:], "/")
	parts := make([]component, 0, len(names))
	concrete := false

	for _, name := range names {
		switch {
		case name == globstar:
			parts = append(parts, component{text: name, literal: false, double: true})

			continue
		case strings.Contains(name, globstar):
			return Pattern{}, fmt.Errorf("%w: %q uses ** inside a name", ErrSyntax, text)
		}

		_, err := path.Match(name, "")
		if err != nil {
			return Pattern{}, fmt.Errorf("%w: %q: %w", ErrSyntax, text, err)
		}

		concrete = true

		parts = append(parts, component{text: name, literal: !strings.ContainsAny(name, `*?[\`), double: false})
	}

	if !concrete {
		return Pattern{}, fmt.Errorf("%w: %q matches every path", ErrSyntax, text)
	}

	return Pattern{Text: text, parts: parts, Line: 0, DirOnly: strings.HasSuffix(text, "/"), Known: false}, nil
}

func parseHeader(line string) (Condition, error) {
	inner, closed := strings.CutSuffix(line[1:], "]")
	if !closed || strings.TrimSpace(inner) == "" {
		return Condition{}, fmt.Errorf("%w: header %q", ErrSyntax, line)
	}

	if strings.TrimSpace(inner) == anyHeader {
		return Condition{Terms: nil}, nil
	}

	alternatives := strings.Split(inner, "|")
	terms := make([]Term, 0, len(alternatives))

	for _, alternative := range alternatives {
		term, err := parseTerm(strings.TrimSpace(alternative))
		if err != nil {
			return Condition{}, fmt.Errorf("%w in header %q", err, line)
		}

		terms = append(terms, term)
	}

	return Condition{Terms: terms}, nil
}

func parseTerm(text string) (Term, error) {
	body, negated := strings.CutPrefix(text, negation)

	if name, isInit := strings.CutPrefix(body, initPrefix); isInit {
		if !initPattern.MatchString(name) {
			return Term{}, fmt.Errorf("%w: init system %q", ErrSyntax, name)
		}

		return Term{Package: "", Init: name, Negated: negated}, nil
	}

	_, _, err := atom.ParseCP(body)
	if err != nil {
		return Term{}, fmt.Errorf("%w: %w", ErrSyntax, err)
	}

	return Term{Package: body, Init: "", Negated: negated}, nil
}

// Holds reports whether the condition holds on env.
func (c Condition) Holds(env Env) bool {
	if len(c.Terms) == 0 {
		return true
	}

	for _, term := range c.Terms {
		if term.holds(env) {
			return true
		}
	}

	return false
}

// String is the condition as a header body: "*" for the zero Condition.
func (c Condition) String() string {
	if len(c.Terms) == 0 {
		return anyHeader
	}

	texts := make([]string, 0, len(c.Terms))
	for _, term := range c.Terms {
		texts = append(texts, term.String())
	}

	return strings.Join(texts, " | ")
}

// String is the term as written in a header.
func (t Term) String() string {
	prefix := ""
	if t.Negated {
		prefix = negation
	}

	if t.Init != "" {
		return prefix + initPrefix + t.Init
	}

	return prefix + t.Package
}

func (t Term) holds(env Env) bool {
	if t.Init != "" {
		return (env.Init == t.Init) != t.Negated
	}

	installed := env.Installed != nil && env.Installed(t.Package)

	return installed != t.Negated
}

// resolved is the pattern with its leading literal directories resolved by realDir.
func (p Pattern) resolved(realDir func(string) string) Pattern {
	literal := 0
	for literal < len(p.parts)-1 && p.parts[literal].literal {
		literal++
	}

	if realDir == nil || literal == 0 {
		return p
	}

	names := make([]string, 0, literal)
	for _, part := range p.parts[:literal] {
		names = append(names, part.text)
	}

	prefix := "/" + strings.Join(names, "/")

	dir := realDir(prefix)
	if dir == prefix || dir == "/" {
		return p
	}

	parts := make([]component, 0, len(p.parts))
	for name := range strings.SplitSeq(strings.TrimPrefix(dir, "/"), "/") {
		parts = append(parts, component{text: name, literal: true, double: false})
	}

	parts = append(parts, p.parts[literal:]...)
	resolved := p
	resolved.parts = parts

	return resolved
}

// matches reports whether name matches the single-name component c.
func (c component) matches(name string) bool {
	if c.literal {
		return c.text == name
	}

	matched, err := path.Match(c.text, name)

	return err == nil && matched
}
