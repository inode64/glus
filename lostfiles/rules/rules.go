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
//	[os:debian]                              applies on this distribution and those that derive from it
//	[openssh-server]                         applies when this package of dpkg is installed
//	[*]                                      applies on every system again
//	/var/log/messages*
//	/usr/lib*/python3.*/**/__pycache__/
//
//	dir /var/cache                           a directory expected like a recorded one
//	[dev-lang/python]
//	/usr/lib/python${MAJOR}.${MINOR}/foo     once for each installed version of the package
//
// A package is "category/name" on Gentoo and the name alone on Debian and Ubuntu. An os term holds where os-release
// names the distribution by its ID or ID_LIKE, as os:debian on Ubuntu; a tree without os-release is taken for the
// distribution of its package database.
//
// A header applies to the patterns below it until the next header. Each pattern component is matched with
// path.Match, and a "**" component matches any number of components, none included. A pattern that ends in "/"
// matches directories only. A pattern that matches a directory covers everything below it, except a "dir" line:
// it matches directories only, which then count as recorded, so what they hold is still checked.
//
// Below a header with a package, a pattern may use the macros of its version: ${PV}, the version without its
// revision, such as 3.14.10_p1; ${MAJOR} and ${MINOR}, its first two numbers, such as 3 and 14. The pattern then
// stands for one pattern for each installed version of the packages of the header.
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
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

const (
	anyHeader       = "*"
	initPrefix      = "init:"
	osPrefix        = "os:"
	negation        = "!"
	globstar        = "**"
	knownPrefix     = "dir "
	generatedPrefix = "generated "
	maxLineBytes    = 64 << 10
	macroStart      = "${"
	macroVersion    = "${PV}"
	macroMajor      = "${MAJOR}"
	macroMinor      = "${MINOR}"
)

// ErrSyntax reports a rule file that does not follow the format.
var ErrSyntax = errors.New("invalid rule")

var (
	initPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// osPattern is an ID of os-release(5): lower-case letters, digits, ".", "_" and "-".
	osPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	// debianPattern is the name of a package of dpkg, as deb-control(5) allows it.
	debianPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
	macroPattern  = regexp.MustCompile(`\$\{[^}]*\}`)
)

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
	// Generated is set by a "generated" line: it covers what a tool makes from the files around it, which serves
	// nothing once the directory that holds it is lost, so it does not keep such a directory.
	Generated bool
	// Foreign marks the tree of another root, as the initramfs overlay of genkernel, which no line sets: glus
	// expects it from a configuration. Its links point into that root, so a scan does not look for broken ones in it.
	Foreign bool
	// versioned is set by the macros of a version: Compile matches the pattern once for each installed version.
	versioned bool
}

// Condition is a header: it holds when any of its terms does. The zero Condition always holds.
type Condition struct {
	Terms []Term
}

// Term is one alternative of a header.
type Term struct {
	// Package is "category/name", or the name of a package of dpkg, for a package term.
	Package string
	// Init is the init system of an init term.
	Init string
	// OS is the distribution of an os term.
	OS      string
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
	// Versions are the installed versions of the package "category/name", without their revisions, for the patterns
	// that use version macros. It may be nil, and then those patterns apply nowhere.
	Versions func(cp string) []string
	// OS tells whether the system is the distribution of an ID of os-release, or derives from it, as
	// distro.Release.Matches does. It may be nil, and then no os term holds.
	OS func(id string) bool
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
			last := &file.Sections[len(file.Sections)-1]

			pattern, err := parseLine(line, last.Condition.namesPackages())
			if err != nil {
				problems = append(problems, fmt.Errorf("%s:%d: %w", name, number, err))

				continue
			}

			pattern.Line = number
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

// parseLine parses a pattern line, plain, "dir" or "generated"; macros allows the macros of a version.
func parseLine(line string, macros bool) (Pattern, error) {
	if known, isKnown := strings.CutPrefix(line, knownPrefix); isKnown {
		pattern, err := parsePattern(strings.TrimSpace(known), macros)
		pattern.Known, pattern.DirOnly = true, true

		return pattern, err
	}

	if generated, isGenerated := strings.CutPrefix(line, generatedPrefix); isGenerated {
		pattern, err := parsePattern(strings.TrimSpace(generated), macros)
		pattern.Generated = true

		return pattern, err
	}

	return parsePattern(line, macros)
}

// ParsePattern parses one pattern, as a plain line holds it. It takes no macros, which need the package of a header.
func ParsePattern(text string) (Pattern, error) {
	return parsePattern(text, false)
}

// parsePattern parses a pattern, with the macros of a version when macros allows them. A macro is plain text to
// path.Match, so the pattern is checked with them in it.
func parsePattern(text string, macros bool) (Pattern, error) {
	pattern, err := parsePlain(text)
	if err != nil || !strings.Contains(text, macroStart) {
		return pattern, err
	}

	if !macros {
		return Pattern{}, fmt.Errorf(
			"%w: %q uses a version macro, which needs a package in the header",
			ErrSyntax,
			text,
		)
	}

	found := macroPattern.FindAllString(text, -1)
	if len(found) != strings.Count(text, macroStart) ||
		slices.ContainsFunc(found, func(macro string) bool { return !isMacro(macro) }) {
		return Pattern{}, fmt.Errorf("%w: %q uses a macro other than %s, %s and %s", ErrSyntax, text, macroVersion,
			macroMajor, macroMinor)
	}

	pattern.versioned = true

	return pattern, nil
}

func isMacro(text string) bool {
	return text == macroVersion || text == macroMajor || text == macroMinor
}

func parsePlain(text string) (Pattern, error) {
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

	return Pattern{
		Text: text, parts: parts, Line: 0, DirOnly: strings.HasSuffix(text, "/"), Known: false, Generated: false,
		Foreign:   false,
		versioned: false,
	}, nil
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
	term := Term{Package: "", Init: "", OS: "", Negated: negated}

	if name, isInit := strings.CutPrefix(body, initPrefix); isInit {
		if !initPattern.MatchString(name) {
			return Term{}, fmt.Errorf("%w: init system %q", ErrSyntax, name)
		}

		term.Init = name

		return term, nil
	}

	if id, isOS := strings.CutPrefix(body, osPrefix); isOS {
		if !osPattern.MatchString(id) {
			return Term{}, fmt.Errorf("%w: distribution %q", ErrSyntax, id)
		}

		term.OS = id

		return term, nil
	}

	if !strings.Contains(body, "/") && debianPattern.MatchString(body) {
		term.Package = body

		return term, nil
	}

	_, _, err := atom.ParseCP(body)
	if err != nil {
		return Term{}, fmt.Errorf("%w: %w", ErrSyntax, err)
	}

	term.Package = body

	return term, nil
}

// Holds reports whether the condition holds on env.
func (c Condition) Holds(env Env) bool {
	return len(c.Terms) == 0 || slices.ContainsFunc(c.Terms, func(term Term) bool { return term.holds(env) })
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

// namesPackages reports whether a term of the condition is an installed package, whose versions macros can use.
func (c Condition) namesPackages() bool {
	return slices.ContainsFunc(c.Terms, func(term Term) bool { return term.Package != "" && !term.Negated })
}

// String is the term as written in a header.
func (t Term) String() string {
	prefix := ""
	if t.Negated {
		prefix = negation
	}

	switch {
	case t.Init != "":
		return prefix + initPrefix + t.Init
	case t.OS != "":
		return prefix + osPrefix + t.OS
	default:
		return prefix + t.Package
	}
}

func (t Term) holds(env Env) bool {
	switch {
	case t.Init != "":
		return (env.Init == t.Init) != t.Negated
	case t.OS != "":
		return (env.OS != nil && env.OS(t.OS)) != t.Negated
	}

	installed := env.Installed != nil && env.Installed(t.Package)

	return installed != t.Negated
}

// expand returns the pattern once for each version of the installed packages of condition, with its macros
// replaced. A version without a value for one of them, such as 18 for ${MINOR}, gives none.
func (p Pattern) expand(condition Condition, env Env) []Pattern {
	if env.Versions == nil {
		return nil
	}

	var texts []string

	for _, term := range condition.Terms {
		if term.Package == "" || term.Negated || !term.holds(env) {
			continue
		}

		for _, version := range env.Versions(term.Package) {
			text, complete := expandMacros(p.Text, version)
			if complete && !slices.Contains(texts, text) {
				texts = append(texts, text)
			}
		}
	}

	patterns := make([]Pattern, 0, len(texts))

	for _, text := range texts {
		// A version holds no character that path.Match treats apart, so the expanded pattern parses as the
		// original did.
		expanded, err := parsePlain(text)
		if err == nil {
			expanded.Line, expanded.Known, expanded.Generated, expanded.DirOnly = p.Line, p.Known, p.Generated,
				p.DirOnly
			expanded.Foreign = p.Foreign
			patterns = append(patterns, expanded)
		}
	}

	return patterns
}

// expandMacros replaces the macros of text with the values that version gives them, and reports whether each one
// had a value.
func expandMacros(text, version string) (string, bool) {
	numbers := strings.Split(version[:len(version)-len(strings.TrimLeft(version, "0123456789."))], ".")
	values := map[string]string{macroVersion: version, macroMajor: numbers[0], macroMinor: ""}

	if len(numbers) > 1 {
		values[macroMinor] = numbers[1]
	}

	complete := true
	expanded := macroPattern.ReplaceAllStringFunc(text, func(macro string) string {
		complete = complete && values[macro] != ""

		return values[macro]
	})

	return expanded, complete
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
