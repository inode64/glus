package config

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

const (
	// lineWidth is the width of the lines that a fix writes, that of the tools that write the package files from a
	// shared configuration: a file that both write stays alike.
	lineWidth = 130
	// atomOperators are the characters at the start of an atom that the order of the rules leaves aside.
	atomOperators = "-<>=~!"
	// resetToken drops the values before it: those of the rule and of the layers below.
	resetToken = "-*"
	// providedFile lists, in the profile of the user, the packages that Portage takes as installed.
	providedFile = "package.provided"
)

// token is a value of a rule: a USE flag, a keyword, a license or a file of package.env, with the NAME of the
// "NAME:" of package.use that it follows, and the number of its line.
type token struct {
	group, value string
	number       int
}

func (t token) String() string {
	if t.group == "" {
		return t.value
	}

	return t.group + ": " + t.value
}

// name is the flag, keyword or license of t without its sign; that of a flag after "NAME:" starts with name_.
func (t token) name() string {
	value := strings.TrimPrefix(t.value, "-")
	if t.group == "" {
		return value
	}

	return strings.ToLower(t.group) + "_" + value
}

// reset tells whether t is the "-*" that drops all before it, which within a "NAME:" drops the flags of NAME alone.
func (t token) reset() bool {
	return t.group == "" && t.value == resetToken
}

// rule is a rule of a package file: an atom with its values, and the comments written above its lines.
type rule struct {
	comments []string
	tokens   []token
	atom     string
	// verbatim is a line that Portage skips, which a fix keeps as written.
	verbatim string
	dep      atom.Dep
	number   int
}

// text is the line of a rule of package.mask, package.unmask or package.provided.
func (r rule) text() string {
	return cmp.Or(r.verbatim, r.atom)
}

// document is a package file as a fix rewrites it: blocks of comments at its top, its rules, and the comments after
// the last rule.
type document struct {
	source   string
	kind     string
	header   [][]string
	rules    []rule
	trailer  []string
	findings []Finding
}

// segment is the values of a rule that follow a "NAME:" of package.use, or none.
type segment struct {
	group  string
	values []string
}

// parseDocument reads content, the file source of the package directory kind of /etc/portage, into rules. Portage
// joins the lines of an atom in order, and so does it: then it drops the values that those after them undo, as
// "-*" does all before it, and in package.env a line that repeats the one before it for its atom.
func parseDocument(source, kind, content string) *document {
	doc := &document{source: source, kind: kind, header: nil, rules: nil, trailer: nil, findings: nil}

	var pending []string

	number := 0

	for text := range strings.Lines(content) {
		number++
		text = strings.TrimSpace(text)

		switch {
		case text == "":
			// A block of comments at the top that a blank line parts from what follows is the file's own.
			if len(doc.rules) == 0 && len(pending) > 0 {
				doc.header = append(doc.header, pending)
				pending = nil
			}
		case strings.HasPrefix(text, "#"):
			pending = append(pending, text)
		default:
			doc.add(text, pending, number)
			pending = nil
		}
	}

	doc.trailer = pending
	doc.join()

	return doc
}

// add reads the line text, with the comments above it.
func (d *document) add(text string, comments []string, number int) {
	words := strings.Fields(text)
	if cut := slices.IndexFunc(words, func(word string) bool { return strings.HasPrefix(word, "#") }); cut >= 0 {
		comments = append(comments, strings.Join(words[cut:], " "))
		words = words[:cut]
	}

	item := rule{comments: comments, tokens: nil, atom: words[0], verbatim: "", dep: atom.Dep{}, number: number}

	dep, err := d.parse(words)
	if err != nil {
		item.verbatim = strings.Join(words, " ")
	} else {
		item.dep = dep
		item.tokens = d.tokens(words[1:], number)
	}

	d.rules = append(d.rules, item)
}

// parse parses the atom of a line, as Portage reads the file. A line of package.provided names a version, which
// is no atom, and a line of package.mask or package.unmask may take back with "-" what a profile says.
func (d *document) parse(words []string) (atom.Dep, error) {
	switch {
	case d.whole() && len(words) > 1:
		return atom.Dep{}, errAtoms
	case d.kind == providedFile:
		return atom.Dep{}, nil
	case d.whole() && words[0] == "-":
		return atom.Dep{}, errNoAtom
	case d.whole():
		words = []string{strings.TrimPrefix(words[0], "-")}
	}

	if d.kind == useFile && !useWords(words[1:]) {
		return atom.Dep{}, errUseWords
	}

	form := syntax{whole: false, noUse: false, build: true}

	for _, file := range userFiles() {
		if file.name == d.kind {
			form = file.form
		}
	}

	dep, _, err := parseLine(strings.Join(words, " "), true, form)
	if errors.Is(err, errBuild) {
		return dep, nil
	}

	return dep, err
}

var (
	errUseWords = errors.New("a word of its flags is a bare sign or colon, or a + before no letter or digit")
	errNoAtom   = errors.New("it names no atom")
)

// useWords tells whether a fix reads the flags of a line of package.use. A line is left as written with a bare
// "-", a bare colon, which Portage reads as the NAME: of an empty name, or a "+" before anything but a letter or a
// digit, which written without its + might start a comment or read otherwise.
func useWords(words []string) bool {
	return !slices.ContainsFunc(words, func(word string) bool {
		rest, plus := strings.CutPrefix(word, "+")

		return word == "-" || word == ":" || word == "-:" || plus && (rest == "" || !isAlnum(rest[0]))
	})
}

func isAlnum(char byte) bool {
	return 'a' <= char && char <= 'z' || 'A' <= char && char <= 'Z' || '0' <= char && char <= '9'
}

// tokens are the values of a line; in package.use, a "NAME:" applies to those after it on its line, and "+flag" is
// "flag", as for Portage.
func (d *document) tokens(words []string, number int) []token {
	tokens := make([]token, 0, len(words))
	group := ""

	for _, word := range words {
		if d.kind == useFile {
			if name, found := strings.CutSuffix(word, ":"); found {
				group = name

				continue
			}

			word = strings.TrimPrefix(word, "+")
		}

		tokens = append(tokens, token{group: group, value: word, number: number})
	}

	return tokens
}

// whole tells whether a line of the file is an atom alone.
func (d *document) whole() bool {
	return d.kind == maskFile || d.kind == unmaskFile || d.kind == providedFile
}

// join joins the lines of each atom, and drops what changes nothing.
func (d *document) join() {
	if d.whole() {
		d.joinWhole()

		return
	}

	joined := make([]rule, 0, len(d.rules))
	positions := map[string]int{}

	for _, item := range d.rules {
		index, seen := positions[item.atom]

		switch {
		case item.verbatim != "":
			joined = append(joined, item)
		case !seen:
			positions[item.atom] = len(joined)
			joined = append(joined, item)
		default:
			joined[index].comments = append(joined[index].comments, item.comments...)
			joined[index].tokens = append(joined[index].tokens, item.tokens...)
		}
	}

	d.rules = joined[:0]

	for _, item := range joined {
		switch {
		case item.verbatim != "":
		case d.kind == envFile:
			item.tokens = d.squash(item)
		default:
			item.tokens = d.resolve(item)
		}

		if item.verbatim == "" && len(item.tokens) == 0 && d.kind != keywordsFile && d.kind != keywordsGroup {
			d.drop(item.atom, item.number, FindingNotNeeded, "it sets nothing")

			continue
		}

		d.rules = append(d.rules, item)
	}
}

// squash drops from the files of a rule of package.env a run that repeats the run just before it: applying the
// same files again changes nothing, as Portage expands each file with the variables of the system, not with those
// that the files before it set.
func (d *document) squash(item rule) []token {
	tokens := item.tokens

	for size := 1; size <= len(tokens)/2; size++ {
		for start := 0; start+2*size <= len(tokens); start++ {
			first, again := tokens[start:start+size], tokens[start+size:start+2*size]
			if !slices.EqualFunc(first, again, sameValue) {
				continue
			}

			d.drop(item.atom+" "+strings.Join(tokenValues(again), " "), again[0].number, FindingDuplicate,
				"repeats line "+strconv.Itoa(first[0].number))

			tokens = slices.Delete(slices.Clone(tokens), start+size, start+2*size)

			// A run of any size may repeat now: look again from the shortest.
			size, start = 0, len(tokens)
		}
	}

	return tokens
}

// joinWhole drops a line of package.mask, package.unmask or package.provided that changes nothing, as Portage
// stacks them: an atom that the lines before it already add, or a "-atom" that one before it already took back,
// with nothing that it takes back added since.
func (d *document) joinWhole() {
	kept := make([]rule, 0, len(d.rules))
	states := map[string]*stackState{}

	// Portage stacks package.provided as written, where "-*" drops all before it, and the atoms of package.mask and
	// package.unmask, which it reads first: "-*" is none, and "-atom" takes back atom::repo too.
	provided := d.kind == providedFile

	for _, item := range d.rules {
		text := item.text()
		if provided && text == resetToken {
			for _, earlier := range kept {
				d.drop(earlier.text(), earlier.number, FindingDuplicate,
					resetToken+" on line "+strconv.Itoa(item.number)+" drops it")
			}

			kept, states = append(kept[:0], item), map[string]*stackState{}

			continue
		}

		// Portage skips a line of package.mask or package.unmask that is no atom: it stacks with nothing.
		key := "\x00" + text
		if provided {
			key = strings.TrimPrefix(text, "-")
		} else if item.verbatim == "" {
			key = withoutRepo(strings.TrimPrefix(text, "-"))
		}

		state := states[key]
		if state == nil {
			state = &stackState{added: map[string]int{}, taken: map[string]int{}, ignoreRepo: !provided}
			states[key] = state
		}

		if first := state.apply(text, item.number); first != 0 {
			d.drop(text, item.number, FindingDuplicate, "repeats line "+strconv.Itoa(first))

			index := slices.IndexFunc(kept, func(earlier rule) bool { return earlier.number == first })
			kept[index].comments = append(kept[index].comments, item.comments...)

			continue
		}

		kept = append(kept, item)
	}

	d.rules = kept
}

// stackState follows the lines of a package as Portage's stack_lists stacks them, by the number of their lines:
// the atoms added and not taken back, and the "-atom" lines with nothing they take back added since. Portage stacks
// a file on what the profile says, which it does not hold: a "-atom" may take back an atom of the profile.
type stackState struct {
	added, taken map[string]int
	// ignoreRepo tells that "-atom" takes back atom::repo too.
	ignoreRepo bool
}

// apply applies the line text, and returns the number of the line that it repeats, or 0 when it changes what the
// lines before it leave.
func (s *stackState) apply(text string, number int) int {
	if removed, found := strings.CutPrefix(text, "-"); found {
		if first := s.taken[removed]; first != 0 {
			return first
		}

		s.taken[removed] = number
		maps.DeleteFunc(s.added, func(added string, _ int) bool { return s.takesBack(removed, added) })

		return 0
	}

	if first := s.added[text]; first != 0 {
		return first
	}

	s.added[text] = number
	maps.DeleteFunc(s.taken, func(removed string, _ int) bool { return s.takesBack(removed, text) })

	return 0
}

// takesBack tells whether "-removed" takes back the atom text: that atom, or with ignoreRepo with its repository too
// when removed names none, as Portage's stack_lists does.
func (s *stackState) takesBack(removed, text string) bool {
	return text == removed || s.ignoreRepo && !strings.Contains(removed, "::") && withoutRepo(text) == removed
}

// resolve drops the values of a rule that a later one undoes: "-*" all before it, a value the same or the opposite
// value, and in package.use "name_*" or "-name_*" every flag that starts with name_. What is left takes any order.
func (d *document) resolve(item rule) []token {
	var kept []token

	for _, tok := range item.tokens {
		if tok.reset() {
			for _, earlier := range kept {
				d.drop(item.atom+" "+earlier.String(), earlier.number, FindingDuplicate,
					resetToken+" on line "+strconv.Itoa(tok.number)+" drops it")
			}

			kept = append(kept[:0], tok)

			continue
		}

		kept = slices.DeleteFunc(kept, func(earlier token) bool {
			if !d.overrides(tok, earlier) {
				return false
			}

			reason := tok.String() + " on line " + strconv.Itoa(tok.number) + " undoes it"
			if earlier.value == tok.value {
				reason = "repeated on line " + strconv.Itoa(tok.number)
			}

			d.drop(item.atom+" "+earlier.String(), earlier.number, FindingDuplicate, reason)

			return true
		})
		kept = append(kept, tok)
	}

	return kept
}

// overrides tells whether tok, a later value than earlier, leaves earlier without effect: it names the same, or in
// package.use it is a "name_*" or "-name_*" and earlier a flag that starts with name_. The "-*" that drops all before
// it is no flag named "*".
func (d *document) overrides(tok, earlier token) bool {
	if earlier.reset() {
		return false
	}

	name, other := tok.name(), earlier.name()
	if prefix, wild := strings.CutSuffix(name, "*"); wild && d.kind == useFile && strings.HasSuffix(prefix, "_") {
		return strings.HasPrefix(other, prefix)
	}

	return other == name
}

func (d *document) drop(entry string, number int, kind, reason string) {
	d.findings = append(d.findings, Finding{File: d.source, Kind: kind, Entry: entry, Reason: reason, Line: number})
}

// render writes the document: the blocks at its top, the rules ordered by atom with their comments, then the
// comments after the last rule. With keepOrder, the rules of a package keep their order, and those with wildcards
// theirs before the others: Portage leaves to the order written which of two atoms as specific wins.
func (d *document) render(keepOrder bool) string {
	var out []string

	for _, block := range d.header {
		if len(out) > 0 {
			out = append(out, "")
		}

		out = append(out, wrapComments(block)...)
	}

	rules := slices.Clone(d.rules)
	slices.SortStableFunc(rules, func(first, second rule) int {
		return strings.Compare(orderKey(first, keepOrder), orderKey(second, keepOrder))
	})

	if len(out) > 0 && len(rules) > 0 {
		out = append(out, "")
	}

	for _, item := range rules {
		out = append(out, wrapComments(item.comments)...)
		out = append(out, d.lines(item)...)
	}

	// The comments after the last rule follow it, as those tools write them; a blank line parts them from a header
	// alone.
	if len(d.trailer) > 0 {
		if len(out) > 0 && len(rules) == 0 {
			out = append(out, "")
		}

		out = append(out, wrapComments(d.trailer)...)
	}

	if len(out) == 0 {
		return ""
	}

	return strings.Join(out, "\n") + "\n"
}

// wildOrderMatters tells whether ordering the rules by atom swaps two rules with wildcards that may say different
// things of a package that both match: of two atoms as specific, Portage applies the first written last. The
// packages they match may not be installed, nor named in the file, so the values tell.
func (d *document) wildOrderMatters() bool {
	var wild []rule

	for _, item := range d.rules {
		if item.verbatim == "" && item.dep.Wildcard {
			wild = append(wild, item)
		}
	}

	sorted := slices.Clone(wild)
	slices.SortStableFunc(sorted, func(first, second rule) int {
		return strings.Compare(orderKey(first, false), orderKey(second, false))
	})

	position := map[int]int{}
	for index, item := range sorted {
		position[item.number] = index
	}

	for index, first := range wild {
		for _, second := range wild[index+1:] {
			if position[first.number] > position[second.number] && d.mayConflict(first, second) {
				return true
			}
		}
	}

	return false
}

// mayConflict tells whether two rules may say different things of a package: the files of package.env always do,
// as they apply in order, and else rules that name the same value, or one that stands for others.
func (d *document) mayConflict(first, second rule) bool {
	switch d.kind {
	case envFile:
		return true
	case maskFile, unmaskFile, providedFile:
		return false
	}

	names := map[string]bool{}

	for _, tok := range slices.Concat(first.tokens, second.tokens) {
		name := tok.name()
		if tok.reset() || strings.HasSuffix(name, "*") || strings.HasPrefix(name, "@") {
			return true
		}
	}

	for _, tok := range first.tokens {
		names[tok.name()] = true
	}

	for _, tok := range second.tokens {
		if names[tok.name()] {
			return true
		}
	}

	return false
}

func orderKey(item rule, keepOrder bool) string {
	// Only package.provided keeps a "-*" atom, which drops those before it.
	if item.atom == resetToken {
		return ""
	}

	if keepOrder && item.verbatim == "" && item.dep.Name != "" {
		if item.dep.Wildcard {
			return ""
		}

		return item.dep.CP()
	}

	return strings.TrimLeft(item.atom, atomOperators)
}

// lines are the lines of a rule, as long as lineWidth allows.
func (d *document) lines(item rule) []string {
	if item.verbatim != "" {
		return []string{item.verbatim}
	}

	switch d.kind {
	case useFile:
		return wrap(item.atom, useSegments(item.tokens))
	case envFile:
		return wrap(item.atom, []segment{{group: "", values: tokenValues(item.tokens)}})
	case licenseFile:
		if mixesGroups(item.tokens) {
			return wrap(item.atom, []segment{{group: "", values: tokenValues(item.tokens)}})
		}
	}

	values := tokenValues(item.tokens)
	sortValues(values)

	return wrap(item.atom, []segment{{group: "", values: values}})
}

// mixesGroups tells whether a rule of package.license takes away a license or a group and adds another: as a group
// stands for its licenses, which comes first matters.
func mixesGroups(tokens []token) bool {
	group := slices.ContainsFunc(tokens, func(tok token) bool { return strings.HasPrefix(tok.name(), "@") })
	away := slices.ContainsFunc(tokens, func(tok token) bool {
		return tok.value != resetToken && strings.HasPrefix(tok.value, "-")
	})

	return group && away
}

// useSegments orders the flags of a rule of package.use: those without "NAME:" first, then each NAME by name. A flag
// written whole, as l10n_es, joins its NAME if the rule has one, so that a flag and a "name_*" of NAME stay in order.
func useSegments(tokens []token) []segment {
	names := map[string]string{}

	for _, tok := range tokens {
		if lower := strings.ToLower(tok.group); lower != "" && names[lower] == "" {
			names[lower] = tok.group
		}
	}

	var plain []string

	groups := map[string][]string{}

	for _, tok := range tokens {
		lower, value := intoGroup(tok, names)
		if lower == "" && !tok.reset() && inSomeGroup(tok.name(), names) {
			return writtenSegments(tokens)
		}

		if lower == "" {
			plain = append(plain, value)
		} else {
			groups[lower] = append(groups[lower], value)
		}
	}

	sortValues(plain)

	segments := []segment{{group: "", values: plain}}

	for _, lower := range slices.Sorted(maps.Keys(groups)) {
		values := groups[lower]
		if !keptGroup(lower) {
			sortValues(values)
		}

		segments = append(segments, segment{group: names[lower], values: values})
	}

	return segments
}

// keptGroup tells whether a rule of package.use keeps the values of the USE_EXPAND variable lower in the order
// written and whole: a tool such as cpuid2cpuflags writes them for the host, or a package needs them all.
func keptGroup(lower string) bool {
	switch lower {
	case "cpu_flags_x86", "qemu_softmmu_targets", "ruby_targets":
		return true
	default:
		return false
	}
}

// inSomeGroup tells whether the flag name starts with the name_ of a NAME: of the rule.
func inSomeGroup(name string, names map[string]string) bool {
	for lower := range names {
		if strings.HasPrefix(name, lower+"_") {
			return true
		}
	}

	return false
}

// writtenSegments are the flags of a rule in the order kept, for a flag that starts with the name_ of a NAME: but
// cannot follow it, such as l10n_ alone: put before the NAME:, a "name_*" there would no longer undo it.
func writtenSegments(tokens []token) []segment {
	segments := make([]segment, 0, len(tokens))

	for index, tok := range tokens {
		if index == 0 || tok.group != tokens[index-1].group {
			segments = append(segments, segment{group: tok.group, values: nil})
		}

		last := &segments[len(segments)-1]
		last.values = append(last.values, tok.value)
	}

	return segments
}

// intoGroup is the NAME, in lower case, that a flag follows, and the flag as written after it.
func intoGroup(tok token, names map[string]string) (string, string) {
	if tok.group != "" {
		return strings.ToLower(tok.group), tok.value
	}

	if tok.reset() {
		return "", tok.value
	}

	name, best := tok.name(), ""

	for lower := range names {
		if strings.HasPrefix(name, lower+"_") && len(name) > len(lower)+1 && len(lower) > len(best) {
			best = lower
		}
	}

	// After NAME:, the rest of the flag must read as a flag: one that started with # would start a comment.
	if rest := name[len(best)+1:]; best == "" || rest != "*" && !isAlnum(rest[0]) {
		return "", tok.value
	}

	return best, strings.TrimSuffix(tok.value, name) + name[len(best)+1:]
}

// wrap writes the values of a rule after its atom, on as many lines as lineWidth needs, each with the atom and the
// "NAME:" of the values it holds. A line holds a value at least: a bare atom says something else in some files.
func wrap(atomText string, segments []segment) []string {
	out := wrapper{atom: atomText, current: atomText, lines: nil, count: 0, grouped: false}

	for _, part := range segments {
		if len(part.values) == 0 {
			continue
		}

		// A NAME: lasts to the end of its line: the flags without one go on a line of their own.
		if part.group == "" && out.grouped {
			out.next()
		}

		for index, value := range part.values {
			out.add(part.group, value, index == 0)
		}
	}

	return append(out.lines, out.current)
}

// wrapper writes the lines of a rule.
type wrapper struct {
	atom, current string
	lines         []string
	count         int
	// grouped tells that a NAME: holds on the current line.
	grouped bool
}

// add writes value, which follows the NAME: group; first tells that it is the first value of group.
func (w *wrapper) add(group, value string, first bool) {
	word := value
	if group != "" && first {
		word = group + ": " + value
	}

	if w.count > 0 && len(w.current)+1+len(word) > lineWidth {
		w.next()

		if group != "" {
			word = group + ": " + value
		}
	}

	w.current += " " + word
	w.count++
	w.grouped = w.grouped || group != ""
}

// next starts a line.
func (w *wrapper) next() {
	w.lines = append(w.lines, w.current)
	w.current, w.count, w.grouped = w.atom, 0, false
}

// wrapComments splits the comments longer than lineWidth at their words, each piece with the marks of its line.
func wrapComments(comments []string) []string {
	out := make([]string, 0, len(comments))

	for _, comment := range comments {
		body := strings.TrimLeft(comment, "#")
		if len(comment) <= lineWidth || strings.TrimSpace(body) == "" {
			out = append(out, comment)

			continue
		}

		marks := comment[:len(comment)-len(body)] + " "
		current := ""

		for word := range strings.FieldsSeq(body) {
			if current != "" && len(current)+1+len(word) > lineWidth {
				out = append(out, current)
				current = ""
			}

			if current == "" {
				current = marks + word
			} else {
				current += " " + word
			}
		}

		out = append(out, current)
	}

	return out
}

func sameValue(first, second token) bool {
	return first.value == second.value
}

func tokenValues(tokens []token) []string {
	values := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		values = append(values, tok.value)
	}

	return values
}

// sortValues orders values by name, the sign aside. A "*" at the end is left aside too, so
// that "-*" and "name_*" come before the values they stand for, whatever their characters.
func sortValues(values []string) {
	slices.SortStableFunc(values, func(first, second string) int {
		return strings.Compare(sortKey(first), sortKey(second))
	})
}

func sortKey(value string) string {
	return strings.TrimSuffix(strings.TrimLeft(value, "-"), "*")
}
