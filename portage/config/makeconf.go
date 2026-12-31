package config

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

const (
	// continuation ends a line of a list of make.conf that goes on in the next, which starts with listIndent.
	continuation = " \\"
	listIndent   = "    "
	// makeConfKind is the kind of the files of make.conf among those that Fix rewrites.
	makeConfKind = "make.conf"
	// namesShown is how many versions or ebuilds a reason or a note names.
	namesShown = 3
)

// errNoPackages reports repositories whose profiles/categories names no category with packages: as for Portage,
// they hold no ebuild to tell which flags are declared.
var errNoPackages = errors.New("the repositories have no package in the categories that profiles/categories names")

// listWordPattern is a word that a fix may sort in a list of make.conf: a flag or a value, with a sign or a
// wildcard, and nothing that the shell-like syntax of make.conf would expand or quote.
var listWordPattern = regexp.MustCompile(`^[-+]?[A-Za-z0-9_*@.][A-Za-z0-9_*@.+-]*$`)

// flagList is an assignment of make.conf to USE or to a USE_EXPAND variable whose value is a list of words alone:
// what a fix rewrites there.
type flagList struct {
	// prefix is what goes before the name in its line, as written: blanks, or export.
	prefix, name string
	// words are the words of the value but a first ${name}, which self tells of.
	words []token
	// start and end are where the assignment is in the text of its file, from the start of its line.
	start, end int
	self       bool
}

// makeConfFile is a file of make.conf as a fix leaves it.
type makeConfFile struct {
	doc   *document
	text  []rune
	lists []*flagList
	// notes tell what a fix leaves in the file, and why.
	notes []string
	// flags are the USE flags that the lists set, before a fix, and unjudged those that a fix leaves as an ebuild
	// whose metadata it cannot read may declare them.
	flags, unjudged []string
}

// listValue is the value of a list of make.conf: its words, where each starts in the value as written, and whether
// a ${name} before them, which they leave out, adds them to what the variable held.
type listValue struct {
	words  []string
	starts []int
	self   bool
}

// parseMakeConf reads content, file of make.conf, whose assignments, and those of the other files of it, are
// spans: those of the variables names whose value is a list of words alone are the lists that a fix rewrites; of
// the others, it tells why it leaves them.
func parseMakeConf(file, content string, spans []varSpan, names []string) *makeConfFile {
	conf := &makeConfFile{
		doc:  &document{source: file, kind: useFile, header: nil, rules: nil, trailer: nil, findings: nil},
		text: []rune(content), lists: nil, notes: nil, flags: nil, unjudged: nil,
	}

	expanded := expandedNames(spans)
	end := 0

	for _, span := range spans {
		if span.file != file || !slices.Contains(names, span.name) {
			continue
		}

		// Each list of such a file counts at two places: what one of them needs, the other may not.
		if span.start < end {
			conf.lists, conf.flags = nil, nil
			conf.notes = []string{"Portage reads it more than once, as another file sources it: a fix leaves its lists"}

			return conf
		}

		end = span.end

		list, reason := conf.list(span, expanded[span.name])
		if list == nil {
			conf.notes = append(conf.notes, fmt.Sprintf("%s on line %d %s: a fix leaves it", span.name,
				conf.line(span.start), reason))

			continue
		}

		conf.lists = append(conf.lists, list)

		for _, word := range list.words {
			conf.flags = append(conf.flags, listFlag(list.name, word))
		}
	}

	return conf
}

// expandedNames are the variables that an assignment of spans expands, but as a word of its own value: a fix of
// their lists would change what it reads. USE="${USE} x" reads the lists of USE as words, in the order of the
// lists; USE="x${USE}" or OTHER="${USE}" reads their text.
func expandedNames(spans []varSpan) map[string]bool {
	expanded := map[string]bool{}

	for _, span := range spans {
		own := ownWords(span.name, span.raw)

		for _, name := range span.refs {
			if name == span.name && own > 0 {
				own--

				continue
			}

			expanded[name] = true
		}
	}

	return expanded
}

// ownWords counts the words of raw, the value as written of an assignment to name, that are ${name} or $name alone.
func ownWords(name, raw string) int {
	if len(raw) > 1 && strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) {
		raw = raw[1 : len(raw)-1]
	}

	count := 0

	for word := range strings.FieldsSeq(strings.ReplaceAll(raw, "\\\n", " ")) {
		if word == "${"+name+"}" || word == "$"+name {
			count++
		}
	}

	return count
}

// list reads the assignment of span, or tells why a fix leaves it.
func (m *makeConfFile) list(span varSpan, expanded bool) (*flagList, string) {
	start := span.start
	for start > 0 && m.text[start-1] != '\n' {
		start--
	}

	end := span.end
	for end < len(m.text) && (m.text[end] == ' ' || m.text[end] == '\t') {
		end++
	}

	prefix := string(m.text[start:span.start])
	value, listed := listWords(span.name, m.text[span.value:span.end])

	switch before := strings.TrimSpace(prefix); {
	case before != "" && before != "export" || end < len(m.text) && m.text[end] != '\n':
		return nil, "shares its line"
	case !listed:
		return nil, "holds more than words in double quotes"
	case expanded:
		return nil, "is expanded by another assignment"
	}

	list := &flagList{prefix: prefix, name: span.name, words: nil, start: start, end: end, self: value.self}
	for index, word := range value.words {
		list.words = append(list.words, token{group: "", value: word, number: m.line(span.value + value.starts[index])})
	}

	return list, ""
}

// listWords reads value, that of an assignment to name, as a list: words alone or in double quotes, the first of
// which may be ${name}. It tells whether value is one.
func listWords(name string, value []rune) (listValue, bool) {
	list := listValue{words: nil, starts: nil, self: false}

	words, starts := valueWords(value)
	for index, word := range words {
		switch {
		case len(list.words) == 0 && !list.self && (word == "${"+name+"}" || word == "$"+name):
			list.self = true
		case !listWordPattern.MatchString(word) || name == keyUse && !useListWord(word):
			return list, false
		default:
			list.words, list.starts = append(list.words, word), append(list.starts, starts[index])
		}
	}

	return list, true
}

// valueWords splits value, as written, into its words, and tells where each starts: in double quotes, a backslash
// before the end of a line joins it to the next, as Portage reads it.
func valueWords(value []rune) ([]string, []int) {
	words, starts := []string{}, []int{}

	offset := 0
	if len(value) > 1 && value[0] == '"' && value[len(value)-1] == '"' {
		value, offset = value[1:len(value)-1], 1
	}

	for index := 0; index < len(value); {
		switch {
		case offset > 0 && value[index] == '\\' && index+1 < len(value) && value[index+1] == '\n':
			index += escapeLength
		case unicode.IsSpace(value[index]):
			index++
		default:
			end := index
			for end < len(value) && !unicode.IsSpace(value[end]) {
				end++
			}

			words, starts = append(words, string(value[index:end])), append(starts, offset+index)
			index = end
		}
	}

	return words, starts
}

// useListWord tells whether word may be sorted in USE: "-*", a flag with or without "-", or "NAME_*". Portage
// takes "+flag" as flag, but a fix leaves it, as sorting it apart from a "-flag" would change what wins.
func useListWord(word string) bool {
	name := strings.TrimPrefix(word, "-")
	if prefix, wild := strings.CutSuffix(name, "*"); wild {
		return word == resetToken || strings.HasSuffix(prefix, "_") &&
			useFlagPattern.MatchString(strings.TrimSuffix(prefix, "_"))
	}

	return useFlagPattern.MatchString(name)
}

// line is the number of the line of the character at position.
func (m *makeConfFile) line(position int) int {
	return 1 + strings.Count(string(m.text[:position]), "\n")
}

// resolve takes away the words of each list that a later one of it undoes or repeats: in USE as in package.use; in
// a USE_EXPAND variable, which is not incremental, only those repeated.
func (m *makeConfFile) resolve() {
	for _, list := range m.lists {
		if list.name == keyUse {
			list.words = m.doc.resolve(rule{
				comments: nil, tokens: list.words, atom: list.name, verbatim: "", dep: atom.Dep{}, number: 0,
			})

			continue
		}

		kept := make([]token, 0, len(list.words))

		for _, word := range list.words {
			index := slices.IndexFunc(kept, func(earlier token) bool { return earlier.value == word.value })
			if index >= 0 {
				m.doc.drop(list.name+" "+word.value, kept[index].number, FindingDuplicate,
					"repeated on line "+strconv.Itoa(word.number))
				kept = slices.Delete(kept, index, index+1)
			}

			kept = append(kept, word)
		}

		list.words = kept
	}
}

// render is the file with its lists rewritten.
func (m *makeConfFile) render() string {
	text := make([]rune, 0, len(m.text))
	last := 0

	for _, list := range m.lists {
		text = append(append(text, m.text[last:list.start]...), []rune(list.render())...)
		last = list.end
	}

	return string(append(text, m.text[last:]...))
}

// render is the assignment of the list: ${name} first, then the words sorted without their sign, in lines no
// longer than 130 columns.
func (l *flagList) render() string {
	values := tokenValues(l.words)
	sortValues(values)

	if l.self {
		values = append([]string{"${" + l.name + "}"}, values...)
	}

	current := l.prefix + l.name + `="`

	var lines []string

	empty := true

	for _, value := range values {
		if !empty && len(current)+1+len(value)+len(continuation) > lineWidth {
			lines = append(lines, current+continuation)
			current, empty = listIndent, true
		}

		if !empty {
			current += " "
		}

		current, empty = current+value, false
	}

	return strings.Join(append(lines, current+`"`), "\n")
}

// listFlag is the USE flag of word, a word of the list of the variable name.
func listFlag(name string, word token) string {
	if name == keyUse {
		return word.name()
	}

	return strings.ToLower(name) + "_" + strings.TrimLeft(word.value, "+-")
}

// makeConf fixes file, a file of make.conf: it sorts its lists of flags, and takes away what a later word of a list
// undoes or repeats, the flags that no ebuild declares, and those whose USE the rest of the configuration gives.
func (f *fixer) makeConf(ctx context.Context, file string) FileFix {
	fix, read := f.read(file)
	if !read {
		return fix
	}

	_, spans, err := f.cfg.makeConf()
	if err != nil {
		fix.Kept = err.Error()

		return fix
	}

	conf := parseMakeConf(file, fix.Before, spans, append([]string{keyUse}, f.cfg.use.expand...))
	conf.resolve()

	f.baseline = map[int]string{}
	fix.Notes = conf.notes

	if note, unread := f.judgeMakeConf(ctx, conf); note != "" {
		fix.Notes = append(fix.Notes, note)
		fix.Unread = append(fix.Unread, unread...)
	}

	after := conf.render()
	if after == fix.Before {
		f.confs[file] = &fixedConf{conf: conf, judged: f.changes}

		return fix
	}

	fixed, err := f.cfg.withMakeConf(file, after)
	if err != nil {
		fix.Kept = err.Error()

		return fix
	}

	if change := f.useChange(ctx, fixed, conf.flags); change != "" {
		fix.Kept = "a fix would change " + change

		return fix
	}

	fix.After, fix.Findings = after, conf.doc.findings

	f.apply(fixed)
	f.confs[file] = &fixedConf{conf: conf, judged: f.changes}

	return fix
}

// makeConfAgain judges once more the flags of a file of make.conf that a fix changed, and tells whether one went.
func (f *fixer) makeConfAgain(ctx context.Context, fix *FileFix, fixedConf *fixedConf) bool {
	conf := fixedConf.conf
	found := len(conf.doc.findings)
	f.baseline = map[int]string{}

	fixedConf.judged = f.changes

	// What it leaves unjudged, the first fix told.
	_, _ = f.judgeMakeConf(ctx, conf)
	if len(conf.doc.findings) == found {
		return false
	}

	after := conf.render()

	fixed, err := f.cfg.withMakeConf(fix.File, after)
	if err != nil || f.useChange(ctx, fixed, conf.flags) != "" {
		// What the first fix wrote stays, and no other round judges the file.
		delete(f.confs, fix.File)

		return false
	}

	fix.After, fix.Findings = after, conf.doc.findings

	f.apply(fixed)
	fixedConf.judged = f.changes

	return true
}

// judgeMakeConf takes away from the lists of conf the flags that no ebuild declares, and those that leave the USE
// of every version that declares them as it is: one at a time, as in package.use. It leaves the flags that an
// ebuild without metadata may declare, those that its code or that of its eclasses names, and all of them when it
// cannot read that code; it tells which, and why.
func (f *fixer) judgeMakeConf(ctx context.Context, conf *makeConfFile) (string, []string) {
	if len(conf.lists) == 0 {
		return "", nil
	}

	unread, err := f.universe(ctx)

	switch {
	case err != nil:
		return "its flags are not judged: " + err.Error(), []string{err.Error()}
	case f.ebuilds.opaque:
		return "its flags are not judged, as glus cannot read the USE flags of every ebuild: " +
			shortList(unread, "; "), unread
	}

	conf.unjudged = nil

	for _, list := range conf.lists {
		for position := 0; position < len(list.words); {
			if !f.dropFlag(ctx, conf, list, position) {
				position++
			}
		}
	}

	if len(conf.unjudged) == 0 {
		return "", nil
	}

	return fmt.Sprintf("the flags %s are not judged, as the code of %d ebuilds whose USE flags glus cannot read "+
		"names them: %s", shortList(conf.unjudged, ", "), len(unread), shortList(unread, "; ")), nil
}

// dropFlag takes away the word at position of list if no ebuild declares its flag, or it changes no USE.
func (f *fixer) dropFlag(ctx context.Context, conf *makeConfFile, list *flagList, position int) bool {
	word := list.words[position]

	flag := listFlag(list.name, word)
	if !judged(token{group: "", value: flag, number: 0}) || keptGroup(strings.ToLower(list.name)) ||
		f.cfg.implicitFlag(flag) {
		return false
	}

	if f.ebuilds.mayDeclare(flag, expandOf(flag, f.cfg.use.expand)) {
		if !slices.Contains(conf.unjudged, flag) {
			conf.unjudged = append(conf.unjudged, flag)
		}

		return false
	}

	words := list.words
	list.words = slices.Delete(slices.Clone(words), position, position+1)
	entry := list.name + " " + word.value

	if len(f.declaring[flag]) == 0 {
		conf.doc.drop(entry, word.number, FindingUnused, "no ebuild of the repositories has the USE flag "+flag)

		return true
	}

	if f.opts.KeepRedundant {
		list.words = words

		return false
	}

	fixed, err := f.cfg.withMakeConf(conf.doc.source, conf.render())
	if err != nil || f.useChange(ctx, fixed, []string{flag}) != "" {
		list.words = words

		return false
	}

	conf.doc.drop(entry, word.number, FindingRedundant,
		"the rest of the configuration already gives the USE of every version that has the flag "+flag)

	return true
}

// useChange tells what fixed changes of the USE of a version that declares one of flags, against the
// configuration, or nothing.
func (f *fixer) useChange(ctx context.Context, fixed *Config, flags []string) string {
	var indexes []int

	seen := map[int]bool{}

	for _, flag := range flags {
		for _, index := range f.declaring[flag] {
			if !seen[index] {
				seen[index] = true
				indexes = append(indexes, index)
			}
		}
	}

	before, now := make([]string, len(indexes)), make([]string, len(indexes))
	known := make([]bool, len(indexes))

	// Thousands of versions may declare a flag; each USE is computed on its own.
	parallel.Each(ctx, runtime.GOMAXPROCS(0), len(indexes), func(position int) {
		version := f.all[indexes[position]]

		base, cached := f.baseline[indexes[position]]
		if !cached {
			use, computed := f.cfg.Use(version)
			base, cached = strings.Join(use, " "), computed
		}

		use, computed := fixed.Use(version)
		before[position], now[position], known[position] = base, strings.Join(use, " "), cached && computed
	})

	for position, index := range indexes {
		version := f.all[index]

		switch {
		case !known[position]:
			return "the USE of " + version.Match.CPV.String() + ", which glus cannot compute"
		case now[position] != before[position]:
			return fmt.Sprintf("the USE of %s from %q to %q", version.Match.CPV, before[position], now[position])
		}

		f.baseline[index] = before[position]
	}

	return ""
}

// universe reads once the versions of every package of the repositories, with the installed ones, and by USE flag
// those that declare it. It returns the ebuilds whose metadata it could not read.
func (f *fixer) universe(ctx context.Context) ([]string, error) {
	if f.declaring != nil {
		return f.ebuilds.errs, nil
	}

	err := f.ebuilds.read(ctx, f.cfg.repos)
	if err != nil {
		return nil, err
	}

	f.all, f.declaring = slices.Concat(f.ebuilds.every, f.opts.Installed), map[string][]int{}

	for index, version := range f.all {
		for _, flag := range version.IUSE {
			f.declaring[flag] = append(f.declaring[flag], index)
		}
	}

	return f.ebuilds.errs, nil
}

// read reads every ebuild of repos, unless it did already.
func (e *Ebuilds) read(ctx context.Context, repos *repo.Set) error {
	if e.whole {
		return nil
	}

	packages, err := repos.Packages()
	if err != nil {
		return fmt.Errorf("list the packages: %w", err)
	}

	if len(packages) == 0 {
		return errNoPackages
	}

	found := make([][]Version, len(packages))
	errs := make([][]error, len(packages))

	parallel.Each(ctx, parallel.Readers, len(packages), func(index int) {
		ebuilds, unread := readEbuilds(repos, packages[index])
		for _, ebuild := range ebuilds {
			found[index] = append(found[index], EbuildVersion(ebuild))
		}

		errs[index] = unread
	})

	err = ctx.Err()
	if err != nil {
		return fmt.Errorf("read the ebuilds: %w", err)
	}

	e.every, e.whole = slices.Concat(found...), true

	var ebuilds []*repo.EbuildError

	for index, name := range packages {
		e.versions[name], e.unread[name] = found[index], errorTexts(errs[index])
		e.errs = appendUnique(e.errs, e.unread[name])
		ebuilds = e.classifyUnread(ebuilds, errs[index])
	}

	// An absent repository is an error of every package.
	slices.Sort(e.errs)
	e.errs = slices.Compact(e.errs)

	code, whole := repos.Code(ebuilds)
	e.code, e.opaque = code, e.opaque || !whole

	for _, text := range code {
		e.lower = append(e.lower, strings.ToLower(text))
	}

	return nil
}

// mayDeclare tells whether an ebuild that could not be read may declare flag, of the USE_EXPAND variable, if any:
// its code or that of its eclasses names the flag, or the variable in any case, as they name it to make the flags
// of its values.
func (e *Ebuilds) mayDeclare(flag, variable string) bool {
	prefix := strings.ToLower(variable)

	for index, text := range e.code {
		if namesFlag(text, flag) || prefix != "" && strings.Contains(e.lower[index], prefix) {
			return true
		}
	}

	return false
}

// namesFlag tells whether code names flag as a word of its own, as IUSE holds it: after no character of a flag but
// the sign of a default, and before none.
func namesFlag(code, flag string) bool {
	for start := 0; start < len(code); {
		found := strings.Index(code[start:], flag)
		if found < 0 {
			return false
		}

		found += start
		end := found + len(flag)

		if (found == 0 || !flagChar(code[found-1], false)) && (end == len(code) || !flagChar(code[end], true)) {
			return true
		}

		start = found + 1
	}

	return false
}

// flagChar tells whether char may be part of the name of a USE flag; the signs "+" and "-" only inside one.
func flagChar(char byte, signs bool) bool {
	return isAlnum(char) || char == '_' || char == '@' || signs && (char == '+' || char == '-')
}

func appendUnique(dst, src []string) []string {
	for _, text := range src {
		if !slices.Contains(dst, text) {
			dst = append(dst, text)
		}
	}

	return dst
}

func (e *Ebuilds) classifyUnread(ebuilds []*repo.EbuildError, errs []error) []*repo.EbuildError {
	for _, unread := range errs {
		// Of what is not an ebuild without metadata, there is no code to read.
		if ebuild, is := errors.AsType[*repo.EbuildError](unread); is {
			ebuilds = append(ebuilds, ebuild)
		} else {
			e.opaque = true
		}
	}

	return ebuilds
}
