package config

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
)

const formatSource = "/etc/portage/package.use/99_local.conf"

// TestFormatPackageUse holds the format of package.use: the lines of an atom joined, the flags that a later one
// undoes dropped, those without NAME: first and each NAME after them, by name, and the comments with their rule.
func TestFormatPackageUse(t *testing.T) {
	t.Parallel()

	content := `# Local flags.

# Not needed on servers.
app-misc/foo zlib L10N: es -fr  # Translations.
app-misc/foo -doc zlib
dev-lang/bar ssl -ssl
dev-lang/bar -* python
app-misc/foo l10n_de -l10n_es CPU_FLAGS_X86: sse2 avx
app-misc/foo[ssl] doc
x11-libs/baz l10n_en L10N: -*
app-misc/foo ruby_targets_ruby33 RUBY_TARGETS: ruby32 -ruby31
media-libs/qux
# Trailing note.
`
	want := `# Local flags.

# Not needed on servers.
# Translations.
app-misc/foo -doc zlib CPU_FLAGS_X86: sse2 avx L10N: de -es -fr RUBY_TARGETS: ruby33 ruby32 -ruby31
app-misc/foo[ssl] doc
dev-lang/bar -* python
x11-libs/baz L10N: -*
# Trailing note.
`
	assertFormat(t, useFile, content, want, []string{
		"4 app-misc/foo zlib: repeated on line 5",
		"4 app-misc/foo L10N: es: -l10n_es on line 8 undoes it",
		"6 dev-lang/bar ssl: -ssl on line 6 undoes it",
		"6 dev-lang/bar -ssl: -* on line 7 drops it",
		"10 x11-libs/baz l10n_en: L10N: -* on line 10 undoes it",
		"12 media-libs/qux: it sets nothing",
	})
}

// TestFormatWrap holds the lines to lineWidth: a longer rule goes on as many lines as needed, each with its atom and
// the NAME: of its flags.
func TestFormatWrap(t *testing.T) {
	t.Parallel()

	flags, targets := make([]string, 0, 30), make([]string, 0, 30)

	for index := range 30 {
		flags = append(flags, "flag"+string(rune('a'+index%26))+strings.Repeat("x", index/26))
		targets = append(targets, "target"+string(rune('a'+index%26))+strings.Repeat("x", index/26))
	}

	doc := parseDocument(formatSource, useFile,
		"app-misc/foo "+strings.Join(flags, " ")+" VIDEO_CARDS: "+strings.Join(targets, " ")+"\n")
	rendered := doc.render(false)

	for line := range strings.Lines(rendered) {
		line = strings.TrimSuffix(line, "\n")
		if len(line) > lineWidth || !strings.HasPrefix(line, "app-misc/foo ") {
			t.Errorf("line %q: longer than %d or without its atom", line, lineWidth)
		}

		if strings.Contains(line, "target") && !strings.HasPrefix(line, "app-misc/foo VIDEO_CARDS: ") &&
			!strings.Contains(line, "flag") {
			t.Errorf("line %q: a flag of VIDEO_CARDS without its NAME:", line)
		}
	}

	if again := parseDocument(formatSource, useFile, rendered).render(false); again != rendered {
		t.Errorf("formatted again:\n%s\nfirst:\n%s", again, rendered)
	}
}

// TestFormatOtherFiles holds the format of the other package files: keywords and licenses ordered, but those of a
// rule that takes away from a group and adds; files of package.env in order; repeated masks dropped unless a "-"
// line of their atom stands between them.
func TestFormatOtherFiles(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		kind, content, want string
		findings            []string
	}{
		{
			kind:    keywordsGroup,
			content: "dev-lang/go ~amd64\napp-misc/foo\ndev-lang/go -~amd64 **\n=app-misc/bar-1 ~amd64 ~amd64\n",
			want:    "=app-misc/bar-1 ~amd64\napp-misc/foo\ndev-lang/go ** -~amd64\n",
			findings: []string{
				"1 dev-lang/go ~amd64: -~amd64 on line 3 undoes it", "4 =app-misc/bar-1 ~amd64: repeated on line 4",
			},
		},
		{
			kind:     licenseFile,
			content:  "app-misc/foo -GPL-2 @FREE\napp-misc/bar MIT BSD\n",
			want:     "app-misc/bar BSD MIT\napp-misc/foo -GPL-2 @FREE\n",
			findings: nil,
		},
		{
			kind:     envFile,
			content:  "app-misc/foo b.conf a.conf\napp-misc/foo b.conf a.conf\napp-misc/foo c.conf\napp-misc/foo b.conf\n",
			want:     "app-misc/foo b.conf a.conf c.conf b.conf\n",
			findings: []string{"2 app-misc/foo b.conf a.conf: repeats line 1"},
		},
		{
			kind: maskFile,
			content: "app-misc/foo\n-app-misc/foo\napp-misc/foo\n" +
				"app-misc/foo\n>=dev-lang/go-2 # Too new.\napp-misc/a b\n",
			want: "app-misc/a b\napp-misc/foo\n-app-misc/foo\n" +
				"app-misc/foo\n# Too new.\n>=dev-lang/go-2\n",
			findings: []string{"4 app-misc/foo: repeats line 3"},
		},
	} {
		assertFormat(t, test.kind, test.content, test.want, test.findings)
	}
}

// TestFormatKeepOrder holds the order of the rules of a package, and of those with wildcards, when asked to keep it.
func TestFormatKeepOrder(t *testing.T) {
	t.Parallel()

	content := "<app-misc/foo-3 a\n>=app-misc/foo-1 -a\napp-misc/* b\n*/foo c\ndev-lang/go d\n"
	doc := parseDocument(formatSource, useFile, content)

	want := "app-misc/* b\n*/foo c\n<app-misc/foo-3 a\n>=app-misc/foo-1 -a\ndev-lang/go d\n"
	if got := doc.render(true); got != want {
		t.Errorf("kept order:\n%s\nwant:\n%s", got, want)
	}

	want = "*/foo c\napp-misc/* b\n>=app-misc/foo-1 -a\n<app-misc/foo-3 a\ndev-lang/go d\n"
	if got := doc.render(false); got != want {
		t.Errorf("by atom:\n%s\nwant:\n%s", got, want)
	}
}

func assertFormat(t *testing.T, kind, content, want string, findings []string) {
	t.Helper()

	doc := parseDocument(formatSource, kind, content)
	if got := doc.render(false); got != want {
		t.Errorf("%s:\n%s\nformatted:\n%s\nwant:\n%s", kind, content, got, want)
	}

	got := make([]string, 0, len(doc.findings))
	for _, finding := range doc.findings {
		got = append(got, strings.Join([]string{strconv.Itoa(finding.Line), finding.Entry + ":", finding.Reason}, " "))
	}

	if !slices.Equal(got, findings) {
		t.Errorf("%s: findings %q, want %q", kind, got, findings)
	}
}

// FuzzFormat holds a fix to its promises: formatting twice gives what formatting once does, and the effect that
// Portage takes from each atom of the file stays the same.
func FuzzFormat(f *testing.F) {
	f.Add(uint8(0), "app-misc/foo a -b L10N: es -* fr\napp-misc/foo b l10n_de -l10n_*\n# note\n*/* x\n")
	f.Add(uint8(1), "dev-lang/go ~amd64\ndev-lang/go -* **\napp-misc/foo\n")
	f.Add(uint8(2), "app-misc/foo -GPL-2 @FREE\napp-misc/foo MIT -MIT\n")
	f.Add(uint8(3), "app-misc/foo a.conf\napp-misc/foo a.conf\napp-misc/foo b.conf a.conf\n")
	f.Add(uint8(4), "app-misc/foo\n-app-misc/foo\napp-misc/foo\n# c\n\n")

	kinds := []string{useFile, keywordsGroup, licenseFile, envFile, maskFile, unmaskFile, providedFile}

	f.Fuzz(func(t *testing.T, which uint8, content string) {
		kind := kinds[int(which)%len(kinds)]

		once := parseDocument(formatSource, kind, content).render(false)
		if twice := parseDocument(formatSource, kind, once).render(false); twice != once {
			t.Fatalf("formatted twice:\n%q\nonce:\n%q", twice, once)
		}

		if kept := parseDocument(formatSource, kind, content).render(true); !sameEffect(kind, content, kept) {
			t.Fatalf("effect changed with the order kept:\n%q\nformatted:\n%q", content, kept)
		}

		if !sameEffect(kind, content, once) {
			t.Fatalf("effect changed:\n%q\nformatted:\n%q", content, once)
		}
	})
}

// sameEffect tells whether two versions of a package file have the same effect on each atom, as Portage reads
// them. Rules of different atoms may match the same package; their order is the safeguard's to judge.
func sameEffect(kind, before, after string) bool {
	doc := &document{source: formatSource, kind: kind, header: nil, rules: nil, trailer: nil, findings: nil}
	if doc.whole() {
		return slices.Equal(stackedTexts(doc, before), stackedTexts(doc, after))
	}

	beforeRules, afterRules := effectRules(doc, before), effectRules(doc, after)
	atoms := slices.Sorted(maps.Keys(beforeRules))

	if !slices.Equal(atoms, slices.Sorted(maps.Keys(afterRules))) {
		return false
	}

	for _, key := range atoms {
		universe := effectUniverse(slices.Concat(beforeRules[key], afterRules[key]))
		if !slices.Equal(effectOf(kind, beforeRules[key], universe), effectOf(kind, afterRules[key], universe)) {
			return false
		}
	}

	return true
}

// effectRules are the lines of each atom of content, each as its values; a line that the fix keeps as written is
// an atom of its own. Atoms without values are left out but in package.accept_keywords, where they mean something.
func effectRules(doc *document, content string) map[string][][]token {
	rules := map[string][][]token{}
	number := 0

	for text := range strings.Lines(content) {
		number++

		words := strings.Fields(WithoutComment(text))
		if len(words) == 0 {
			continue
		}

		// A word holds no space: "atom " and "line " part the atoms from the lines kept as written.
		key := "atom " + words[0]

		_, err := doc.parse(words)
		if err != nil {
			key = "line " + strings.Join(words, " ")
		}

		rules[key] = append(rules[key], doc.tokens(words[1:], number))
	}

	if doc.kind != keywordsGroup {
		maps.DeleteFunc(rules, func(key string, lines [][]token) bool {
			return strings.HasPrefix(key, "atom ") && len(slices.Concat(lines...)) == 0
		})
	}

	return rules
}

// stackedTexts are the lines of package.mask, package.unmask or package.provided that Portage keeps, as it stacks
// them, and those that it skips, which it warns of and which the fix keeps. It stacks package.provided as written,
// and the atoms alone of the others.
func stackedTexts(doc *document, content string) []string {
	var lines []line

	var skipped []string

	for text := range strings.Lines(content) {
		words := WithoutComment(text)
		if words == "" {
			continue
		}

		_, err := doc.parse(strings.Fields(words))
		if err != nil && doc.kind != providedFile {
			skipped = append(skipped, "skipped "+words)
		} else {
			lines = append(lines, line{text: words, source: "", number: 0})
		}
	}

	texts := make([]string, 0, len(lines))
	for _, kept := range stack([][]line{lines}, doc.kind != providedFile) {
		texts = append(texts, kept.text)
	}

	slices.Sort(texts)
	slices.Sort(skipped)

	return slices.Concat(texts, slices.Compact(skipped))
}

// effectUniverse are the names that the effect of an atom is told on: each named, and one more for each
// "name_*" of package.use and each @group of package.license that stands for those named nowhere.
func effectUniverse(lines [][]token) []string {
	universe := map[string]bool{"\x00": true}

	for _, tok := range slices.Concat(lines...) {
		name := tok.name()
		if prefix, wild := strings.CutSuffix(name, "*"); wild && strings.HasSuffix(prefix, "_") {
			name = prefix + "\x00"
		}

		universe[name] = true
		if strings.HasPrefix(name, "@") {
			universe["\x00"+name] = true
		}
	}

	return slices.Sorted(maps.Keys(universe))
}

// effectOf is what the lines of an atom do: in package.env what the files set; in the other files the names left
// set and unset.
func effectOf(kind string, lines [][]token, universe []string) []string {
	tokens := slices.Concat(lines...)
	if kind == envFile {
		return envEffect(tokenValues(tokens))
	}

	state := map[string]string{}

	for _, tok := range tokens {
		sign := "+"
		if strings.HasPrefix(tok.value, "-") {
			sign = "-"
		}

		if tok.reset() {
			sign = "-"
		}

		for _, name := range universe {
			if covers(kind, tok, name) {
				state[name] = sign
			}
		}
	}

	effect := make([]string, 0, len(state))
	for _, name := range slices.Sorted(maps.Keys(state)) {
		effect = append(effect, state[name]+name)
	}

	return effect
}

// envEffect applies files of package.env as Portage does, each a stand-in that a hash picks: it sets one of three
// variables to its name, the last file that sets one winning, and adds its name to an incremental variable or takes
// another name away.
func envEffect(files []string) []string {
	variables := map[string]string{}
	incremental := map[string]bool{}

	for _, file := range files {
		sum := fnvHash(file)

		variables[strconv.Itoa(int(sum%3))] = file
		if sum%2 == 0 {
			incremental[file] = true
		} else {
			delete(incremental, strconv.Itoa(int(sum%5)))
			incremental[strconv.Itoa(int(sum%7))] = true
		}
	}

	effect := make([]string, 0, len(variables)+len(incremental))
	for _, variable := range slices.Sorted(maps.Keys(variables)) {
		effect = append(effect, variable+"="+variables[variable])
	}

	return append(effect, slices.Sorted(maps.Keys(incremental))...)
}

// covers tells whether tok acts on name: "-*" on all, "name_*" of package.use on the flags that start with name_,
// and a @group of package.license on some licenses, which a hash picks, and on its own stand-in.
func covers(kind string, tok token, name string) bool {
	tokName := tok.name()

	prefix, wild := strings.CutSuffix(tokName, "*")

	switch {
	case tok.reset():
		return true
	case kind == useFile && wild && strings.HasSuffix(prefix, "_"):
		return strings.HasPrefix(name, prefix)
	case kind == licenseFile && strings.HasPrefix(tokName, "@"):
		return name == "\x00"+tokName || name == tokName ||
			!strings.HasPrefix(name, "\x00") && fnvHash(tokName+"\x00"+name)%2 == 0
	default:
		return name == tokName
	}
}

// fnvHash is the 32-bit FNV-1a hash of text.
func fnvHash(text string) uint32 {
	const (
		offset = 2166136261
		prime  = 16777619
	)

	sum := uint32(offset)
	for index := range len(text) {
		sum ^= uint32(text[index])
		sum *= prime
	}

	return sum
}

// FuzzMakeConf holds a fix of the lists of make.conf to what the file means: whatever the text, what a fix writes
// reads as the same variables, its lists with the same effect, and a second fix changes nothing.
func FuzzMakeConf(f *testing.F) {
	for _, seed := range []string{
		"USE=\"${USE} b a -a c\"\nL10N=\"es en es\"\n", "export USE=\"a \\\n  b\" # c\nUSE=$USE\nCFLAGS=\"-O2\"\n",
		"USE='a b'\nL10N=x\nA=1 USE=\"b\"\n", "USE=\"-* x_* -x_y +z\"\n", "USE=\"x_y -x_*\"\nUSE=\"${USE} -*\"\n",
	} {
		f.Add(seed)
	}

	root, err := fsroot.New(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, content string) {
		fixed, before, read := fixMakeConf(root, content)
		if !read {
			return
		}

		again, after, read := fixMakeConf(root, fixed)
		switch {
		case !read:
			t.Fatalf("fix of %q cannot be read:\n%s", content, fixed)
		case again != fixed:
			t.Fatalf("fix of %q changes again:\n%s\n%s", content, fixed, again)
		}

		names := maps.Clone(before)
		maps.Copy(names, after)

		for name := range names {
			if !sameVariable(name, before[name], after[name]) {
				t.Fatalf("fix of %q changes %s from %q to %q:\n%s", content, name, before[name], after[name], fixed)
			}
		}
	})
}

// fixMakeConf is content, a file of make.conf, as a fix rewrites its lists, with no flag judged: USE and L10N, a
// USE_EXPAND variable. It returns too the variables of content, and whether it can be read.
func fixMakeConf(root *fsroot.Root, content string) (string, map[string]string, bool) {
	parser := &varParser{
		root: root, expand: map[string]string{keyUse: "p q_r"}, values: map[string]string{}, overrides: nil,
		spans: nil, refs: nil, depth: 0, shell: false,
	}

	if parser.parse(makeConf, []rune(content)) != nil {
		return "", nil, false
	}

	conf := parseMakeConf(makeConf, content, parser.spans, []string{keyUse, "L10N"})
	conf.resolve()

	return conf.render(), parser.values, true
}

// sameVariable tells whether two values of the variable name mean the same: for USE, the same flags from any
// flags before; for L10N, the same set of values; for others, the same text.
func sameVariable(name, before, after string) bool {
	switch name {
	case keyUse:
		words := slices.Concat(strings.Fields(before), strings.Fields(after), []string{"p", "q_r", "x_y"})
		iuse := make([]string, 0, len(words))

		for _, word := range words {
			iuse = append(iuse, strings.TrimLeft(word, "+-"))
		}

		for _, start := range []bool{false, true} {
			if !maps.Equal(useEffect(before, iuse, start), useEffect(after, iuse, start)) {
				return false
			}
		}

		return true
	case "L10N":
		return slices.Equal(slices.Compact(slices.Sorted(strings.FieldsSeq(before))),
			slices.Compact(slices.Sorted(strings.FieldsSeq(after))))
	default:
		return before == after
	}
}

// useEffect is what the tokens of value do as the USE of a layer, to the flags iuse all set or all unset.
func useEffect(value string, iuse []string, set bool) map[string]bool {
	flags := map[string]bool{}

	if set {
		for _, flag := range iuse {
			flags[flag] = true
		}
	}

	for token := range strings.FieldsSeq(value) {
		applyUseToken(flags, token, iuse)
	}

	return flags
}

// TestMakeConfLists holds a fix of the lists of make.conf to their format: ${USE} first, the words sorted without
// their sign, lines of 130 columns at most that go on with " \" and four blanks, what goes before the name kept; and
// to the lists it leaves: one that shares its line, one that holds more than words, and one whose variable another
// assignment expands.
func TestMakeConfLists(t *testing.T) {
	t.Parallel()

	// The first line of this list takes 130 columns with its " \\", and z goes to the next.
	words := make([]string, 0, 24)
	for index := range 24 {
		words = append(words, fmt.Sprintf("w%03d", index))
	}

	long := strings.Join(words, " ")

	for content, want := range map[string]string{
		"export USE=\"${USE} b -a\"\n":     "export USE=\"${USE} -a b\"\n",
		"  L10N=es\n":                      "  L10N=\"es\"\n",
		"USE=\"z y x " + long + "\"\n":     "USE=\"" + long + " x y \\\n    z\"\n",
		"USE=\"b a\" # c\n":                "USE=\"b a\" # c\n",
		"USE=\"b a\"\nA=\"x${USE}\"\n":     "USE=\"b a\"\nA=\"x${USE}\"\n",
		"USE=\"b a\"\nUSE=\"$USE +c\"\n":   "USE=\"a b\"\nUSE=\"$USE +c\"\n",
		"USE=\"b a\"\nUSE=\"${USE} ${X}\"": "USE=\"a b\"\nUSE=\"${USE} ${X}\"",
	} {
		fixed, _, read := fixMakeConf(nil, content)
		if !read || fixed != want {
			t.Errorf("fix of %q:\n%s\nwant:\n%s", content, fixed, want)
		}
	}
}
