package rules

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"
)

// pendingPrefix and pendingDigits describe "._cfg0000_name", the name Portage gives a protected update.
const (
	pendingPrefix = "._cfg"
	pendingDigits = 4
)

// Rule is a pattern with its origin, as listed by Set.Rules.
type Rule struct {
	Pattern   string
	File      string
	Condition string
	// Line is the line of the pattern in File, or 0 for a rule that comes from no line, such as one that a Portage
	// variable gives.
	Line int
	// Active tells whether the condition of the rule holds on the system the set was compiled for.
	Active bool
	// Known marks a "dir" rule: the directories it matches count as recorded instead of being covered.
	Known bool
	// Generated marks a "generated" rule: it covers what it matches, but does not keep a lost directory that holds
	// it from deletion.
	Generated bool
	// Foreign marks the tree of another root, whose links a scan does not check.
	Foreign bool
}

// Set is a group of rule files compiled for one system. It is safe for concurrent use.
type Set struct {
	rules    []Rule
	patterns []Pattern
	start    []state
}

// Cursor is the position of a walk in a Set: the rules that can still match below a directory.
type Cursor struct {
	set    *Set
	states []state
}

// state is a pattern of the set and the number of its components already matched.
type state struct {
	rule int32
	part int32
}

// Compile evaluates the conditions of files on env and resolves their leading directories with env.RealDir.
// Rules keep the order of files, and of lines within a file.
func Compile(files []*File, env Env) *Set {
	set := &Set{rules: nil, patterns: nil, start: nil}

	for _, file := range files {
		for _, section := range file.Sections {
			active := section.Condition.Holds(env)

			for _, pattern := range section.Patterns {
				set.addPattern(file.Name, section.Condition, pattern, active, env)
			}
		}
	}

	return set
}

// Digest identifies the content of files, so two scans can tell whether they used the same rules.
func Digest(files []*File) string {
	var text []byte

	for _, file := range files {
		text = append(text, "file "+file.Name+"\n"...)

		for _, section := range file.Sections {
			text = append(text, "["+section.Condition.String()+"]\n"...)

			for _, pattern := range section.Patterns {
				text = append(text, digestPrefix(pattern)+pattern.Text+"\n"...)
			}
		}
	}

	sum := sha256.Sum256(text)

	return hex.EncodeToString(sum[:])
}

// digestPrefix is what Digest writes before the text of pattern: its "dir" and "generated" words, and for the tree
// of another root, which no line sets, a word that no line can start with.
func digestPrefix(pattern Pattern) string {
	prefix := ""

	if pattern.Known {
		prefix += knownPrefix
	}

	if pattern.Generated {
		prefix += generatedPrefix
	}

	if pattern.Foreign {
		prefix += "foreign "
	}

	return prefix
}

// Rules lists every rule, active or not, in order.
func (s *Set) Rules() []Rule {
	return s.rules
}

// Root is the cursor at "/".
func (s *Set) Root() Cursor {
	return Cursor{set: s, states: s.start}
}

// Explain tells which active rule covers the absolute path name, and the path it matches: name itself or a
// directory above it. Failing that, it tells the "dir" rule that makes name a known directory. isDir tells
// whether name is a directory; the directories above it are.
func (s *Set) Explain(name string, isDir bool) (Rule, string, bool) {
	cursor := s.Root()
	current := "/"
	names := strings.Split(strings.Trim(path.Clean("/"+name), "/"), "/")

	for position, child := range names {
		if child == "" {
			break
		}

		current = path.Join(current, child)
		last := position == len(names)-1

		var (
			rule    Rule
			matched bool
		)

		cursor, rule, matched = cursor.Child(child, isDir || !last)
		if matched && (!rule.Known || last) {
			return rule, current, true
		}
	}

	return Rule{}, "", false
}

// Foreign reports whether an active rule marks the directory name as the tree of another root, even below a
// directory that another rule covers.
func (s *Set) Foreign(name string) bool {
	cursor := s.Root()
	names := strings.Split(strings.Trim(path.Clean("/"+name), "/"), "/")

	for position, child := range names {
		if child == "" {
			return false
		}

		var (
			rule    Rule
			matched bool
		)

		cursor, rule, matched = cursor.Child(child, true)
		if position == len(names)-1 {
			return matched && rule.Foreign
		}
	}

	return false
}

// addPattern adds the rules of a pattern. A pattern with macros becomes one rule for each version that its
// condition gives; without one, it is listed as written, inactive.
func (s *Set) addPattern(file string, condition Condition, pattern Pattern, active bool, env Env) {
	if !pattern.versioned {
		s.add(file, condition, pattern, active, env.RealDir)

		return
	}

	var variants []Pattern
	if active {
		variants = pattern.expand(condition, env)
	}

	if len(variants) == 0 {
		s.add(file, condition, pattern, false, env.RealDir)
	}

	for _, variant := range variants {
		s.add(file, condition, variant, true, env.RealDir)
	}
}

func (s *Set) add(file string, condition Condition, pattern Pattern, active bool, realDir func(string) string) {
	s.rules = append(s.rules, Rule{
		Pattern:   pattern.Text,
		File:      file,
		Condition: condition.String(),
		Line:      pattern.Line,
		Active:    active,
		Known:     pattern.Known,
		Generated: pattern.Generated,
		Foreign:   pattern.Foreign,
	})
	s.patterns = append(s.patterns, pattern.resolved(realDir))

	if active {
		number := int32(len(s.rules) - 1) //nolint:gosec // Rule counts are far below 2^31.
		s.start, _ = s.advance(s.start, state{rule: number, part: 0}, true)
	}
}

// dpkgPending are the suffixes of the configuration updates that dpkg and ucf set aside, beside the files that the
// administrator changed.
func dpkgPending() []string {
	return []string{".dpkg-dist", ".dpkg-new", ".ucf-dist", ".ucf-new"}
}

// PendingDpkgUpdate reports whether name is that of a configuration update that dpkg or ucf set aside beside the
// file that the administrator changed, on Debian and Ubuntu: "NAME.dpkg-dist", "NAME.dpkg-new", "NAME.ucf-dist" or
// "NAME.ucf-new".
func PendingDpkgUpdate(name string) bool {
	return slices.ContainsFunc(dpkgPending(), func(suffix string) bool {
		return len(name) > len(suffix) && strings.HasSuffix(name, suffix)
	})
}

// PendingUpdate reports whether name is that of a protected configuration update that Portage has not merged:
// "._cfg0000_NAME".
func PendingUpdate(name string) bool {
	digits, found := strings.CutPrefix(name, pendingPrefix)
	if !found || len(digits) <= pendingDigits || digits[pendingDigits] != '_' {
		return false
	}

	_, err := strconv.ParseUint(digits[:pendingDigits], 10, 16)

	return err == nil
}

// Empty reports whether no rule can match below the cursor.
func (c Cursor) Empty() bool {
	return len(c.states) == 0
}

// Child moves the cursor to the entry name of its directory. When an active rule matches the entry, it returns
// the first such rule, preferring one that marks the tree of another root, then one that covers the entry and
// everything below it, then a "generated" one, which covers them too, to a "dir" rule.
func (c Cursor) Child(name string, isDir bool) (Cursor, Rule, bool) {
	// etc-update or dispatch-conf has to merge a pending update, so no rule hides one.
	if !isDir && (PendingUpdate(name) || PendingDpkgUpdate(name)) {
		return Cursor{set: c.set, states: nil}, Rule{}, false
	}

	var (
		next []state
		// The first rule of each kind that matches the entry.
		first = [kindCount]int{-1, -1, -1, -1}
	)

	for _, current := range c.states {
		part := c.set.patterns[current.rule].parts[current.part]

		var accepted bool

		switch {
		case part.double:
			// "**" consumes the name and stays, so it can consume the next one too.
			next, accepted = c.set.advance(next, current, isDir)
		case part.matches(name):
			next, accepted = c.set.advance(next, state{rule: current.rule, part: current.part + 1}, isDir)
		}

		if !accepted {
			continue
		}

		if kind := c.set.patterns[current.rule].kind(); first[kind] < 0 || int(current.rule) < first[kind] {
			first[kind] = int(current.rule)
		}
	}

	if len(next) > 1 {
		slices.SortFunc(next, func(a, b state) int {
			return cmp.Or(cmp.Compare(a.rule, b.rule), cmp.Compare(a.part, b.part))
		})
		next = slices.Compact(next)
	}

	child := Cursor{set: c.set, states: next}

	chosen := slices.IndexFunc(first[:], func(rule int) bool { return rule >= 0 })
	if chosen < 0 {
		return child, Rule{}, false
	}

	return child, c.set.rules[first[chosen]], true
}

// The kinds of rule that can match an entry, in the order Child prefers them.
const (
	kindForeign = iota
	kindCovers
	kindGenerated
	kindKnown
	kindCount
)

// kind is the kind of rule of the pattern.
func (p Pattern) kind() int {
	switch {
	case p.Foreign:
		return kindForeign
	case p.Known:
		return kindKnown
	case p.Generated:
		return kindGenerated
	default:
		return kindCovers
	}
}

// advance adds from to states with the states that "**" components reach without consuming a name, and reports
// whether one of them has matched the whole pattern.
func (s *Set) advance(states []state, from state, isDir bool) ([]state, bool) {
	pattern := &s.patterns[from.rule]

	for int(from.part) < len(pattern.parts) {
		states = append(states, from)

		if !pattern.parts[from.part].double {
			return states, false
		}

		from.part++
	}

	return states, isDir || !pattern.DirOnly
}

// String is the rule as "file:line: pattern", or "file: pattern" for a rule without a line, with "dir " before
// the pattern of a "dir" rule.
func (r Rule) String() string {
	prefix := ""

	switch {
	case r.Known:
		prefix = knownPrefix
	case r.Generated:
		prefix = generatedPrefix
	}

	origin := r.File
	if r.Line > 0 {
		origin += ":" + strconv.Itoa(r.Line)
	}

	return origin + ": " + prefix + r.Pattern
}
