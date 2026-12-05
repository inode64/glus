package updatecmd

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestShellQuoteMatchesBash compares with what bash's printf %q writes in the C locale, as glus.sh showed its
// commands.
func TestShellQuoteMatchesBash(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]string{
		"": "''", "plain": "plain", "a b": `a\ b`, "it's": `it\'s`, `x"y`: `x\"y`, "$HOME": `\$HOME`,
		"a*b": `a\*b`, "~user": `\~user`, "a=~b": `a=\~b`, "a:~b": `a:\~b`, "a~b": "a~b", "#c": `\#c`, "a#c": "a#c",
		"-p": "-p", "@set": "@set", "tab\tx": `$'tab\tx'`, "new\nline": `$'new\nline'`, "\x1b[0m": `$'\E[0m'`,
		"caf\xc3\xa9": `$'caf\303\251'`, "\x01\x7f": `$'\001\177'`, `back\slash`: `back\\slash`,
		"semi;colon": `semi\;colon`, "(paren)": `\(paren\)`, "a,b": `a\,b`, "{x}": `\{x\}`, "!bang": `\!bang`,
		"%~": "%~", "a=b": "a=b", "k=v w": `k=v\ w`, "it's\n": `$'it\'s\n'`, "^x": `\^x`, "[a]": `\[a\]`,
		"/usr/lib/python-exec/python3.14/emerge": "/usr/lib/python-exec/python3.14/emerge",
		"\a\b\v\f\r":                             `$'\a\b\v\f\r'`,
	} {
		if got := shellQuote(value); got != want {
			t.Errorf("%q: got %s, want %s", value, got, want)
		}
	}
}

func TestFormatCommandEndsEachArgumentWithASpace(t *testing.T) {
	t.Parallel()

	if got := formatCommand([]string{envProgram, "A=b c", "x"}); got != `env A=b\ c x ` {
		t.Fatalf("got %q", got)
	}
}

const (
	fetchLabel  = "emerge (fetch)"
	hookProgram = "hook"
	aBackslashB = `a\b`
)

func TestCommandLabelNamesTheProgram(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]string{
		"/usr/lib/python-exec/python3.13/emerge -f -1 x": fetchLabel,
		"/x/emerge --fetchonly":                          fetchLabel,
		"emerge -v -1 -f":                                fetchLabel,
		"emerge -v -1 x":                                 emergeFn,
		"env A=1 B=2 /usr/bin/hook --all":                hookProgram,
		"/usr/bin/env A=1":                               envProgram,
		"revdep-rebuild -i":                              revdepFn,
	} {
		if got := commandLabel(strings.Split(args, " ")); got != want {
			t.Errorf("%q: got %q, want %q", args, got, want)
		}
	}
}

func TestSplitHookQuotesAndEscapes(t *testing.T) {
	t.Parallel()

	for value, want := range map[string][]string{
		"":                          nil,
		"  \t ":                     nil,
		"/bin/hook a  b":            {"/bin/hook", "a", "b"},
		`hook "a b" 'c d' e\ f`:     {hookProgram, "a b", "c d", "e f"},
		`hook "" ''`:                {hookProgram, "", ""},
		`hook 'a\b' "a\b" a\\b`:     {hookProgram, aBackslashB, aBackslashB, aBackslashB},
		`hook "a\"b\$c\\d"`:         {hookProgram, `a"b$c\d`},
		`hook $HOME ~ *`:            {hookProgram, "$HOME", "~", "*"},
		`hook a"b c"'d'`:            {hookProgram, "ab cd"},
		`hook 'it'\''s'`:            {hookProgram, "it's"},
		"/usr/local/sbin/x aplicar": {"/usr/local/sbin/x", "aplicar"},
	} {
		got, err := splitHook(value)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: got %q, %v; want %q", value, got, err, want)
		}
	}
}

func TestSplitHookRefusesShellCode(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]error{
		"a; b": errShellOperators, "a | b": errShellOperators, "a && b": errShellOperators, "a > f": errShellOperators,
		"a < f": errShellOperators, "a `b`": errShellOperators, "a $(b)": errShellOperators, "a\nb": errShellOperators,
		"a\rb": errShellOperators, `a "b`: errUnbalanced, "a 'b": errUnbalanced, `a b\`: errUnbalanced,
		`a "b\`: errUnbalanced,
	} {
		_, err := splitHook(value)
		if !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", value, err, want)
		}
	}
}

// FuzzSplitHook checks that the words a hook splits into come back the same when quoted again.
func FuzzSplitHook(f *testing.F) {
	for _, seed := range []string{`hook "a b" 'c d' e\ f`, `a "b\"c"`, `x 'it'\''s'`, `a\\ b`, "a; b", `a "b`} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, value string) {
		args, err := splitHook(value)
		if err != nil {
			return
		}

		quoted := make([]string, 0, len(args))
		for _, arg := range args {
			quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
		}

		again, err := splitHook(strings.Join(quoted, " "))
		if errors.Is(err, errShellOperators) && strings.Contains(strings.Join(args, " "), "$(") {
			// "$\(" splits into "$(", which the quoted form spells out.
			return
		}

		if err != nil || !slices.Equal(again, args) {
			t.Fatalf("%q split into %q, which splits again into %q, %v", value, args, again, err)
		}
	})
}

func TestCompareVersionsOrdersAsSortV(t *testing.T) {
	t.Parallel()

	names := []string{"python3.9", "python3.13", "python3.10", "python2.7", "python3.13t", "python3.1"}
	slices.SortFunc(names, compareVersions)

	want := []string{"python2.7", "python3.1", "python3.9", "python3.10", "python3.13", "python3.13t"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
}

func TestProcessTimeSplitsHoursMinutesAndSeconds(t *testing.T) {
	t.Parallel()

	if got := processTime(3*3600 + 25*60 + 7); got != "Process time: 3h 25m 7s" {
		t.Fatalf("got %q", got)
	}
}
