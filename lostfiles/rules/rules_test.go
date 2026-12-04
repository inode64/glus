package rules_test

import (
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles/rules"
)

const (
	ldCache   = "/etc/ld.so.cache"
	runlevels = "/etc/runlevels"
	pycache   = "/usr/lib*/python3.*/**/__pycache__/"
)

const sample = `# comment
/etc/ld.so.cache
  /var/log/messages*

[sys-process/cronie | sys-process/fcron]
/var/spool/cron/
[!sys-apps/systemd]
/etc/runlevels
[init:systemd | !init:openrc]
/etc/systemd/system/
[*]
/usr/lib*/python3.*/**/__pycache__/
/opt/**/cache
`

func parse(t *testing.T, text string) *rules.File {
	t.Helper()

	file, err := rules.Parse("sample.conf", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}

	return file
}

func compile(t *testing.T, env rules.Env, texts ...string) *rules.Set {
	t.Helper()

	files := make([]*rules.File, 0, len(texts))
	for _, text := range texts {
		files = append(files, parse(t, text))
	}

	return rules.Compile(files, env)
}

func installed(packages ...string) func(string) bool {
	return func(cp string) bool { return slices.Contains(packages, cp) }
}

func TestParseKeepsSectionsAndLines(t *testing.T) {
	t.Parallel()

	file := parse(t, sample)

	var got []string

	for _, section := range file.Sections {
		for _, pattern := range section.Patterns {
			got = append(got, section.Condition.String()+" "+pattern.Text+" "+strconv.Itoa(pattern.Line))
		}
	}

	want := []string{
		"* /etc/ld.so.cache 2",
		"* /var/log/messages* 3",
		"sys-process/cronie | sys-process/fcron /var/spool/cron/ 6",
		"!sys-apps/systemd /etc/runlevels 8",
		"init:systemd | !init:openrc /etc/systemd/system/ 10",
		"* /usr/lib*/python3.*/**/__pycache__/ 12",
		"* /opt/**/cache 13",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sections:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseReportsEveryBadLine(t *testing.T) {
	t.Parallel()

	bad := "relative\n/a/../b\n/\n/**\n/a**/b\n/[a\n[]\n[cat]\n[init:Open RC]\n[a/b\n[* | a/b]\n/ok\n"

	_, err := rules.Parse("bad.conf", strings.NewReader(bad))
	if !errors.Is(err, rules.ErrSyntax) {
		t.Fatalf("Parse() error = %v; want ErrSyntax", err)
	}

	for number := 1; number <= 11; number++ {
		if !strings.Contains(err.Error(), "bad.conf:"+strconv.Itoa(number)+":") {
			t.Fatalf("Parse() error does not report line %d:\n%v", number, err)
		}
	}

	if strings.Contains(err.Error(), "bad.conf:12:") {
		t.Fatalf("Parse() reports a valid line:\n%v", err)
	}
}

func TestConditionsFollowTheSystem(t *testing.T) {
	t.Parallel()

	env := rules.Env{Installed: installed("sys-process/fcron", "sys-apps/systemd"), RealDir: nil, Init: "systemd"}
	set := compile(t, env, sample)

	active := map[string]bool{}
	for _, rule := range set.Rules() {
		active[rule.Pattern] = rule.Active
	}

	want := map[string]bool{
		ldCache:                true,
		"/var/spool/cron/":     true,
		runlevels:              false,
		"/etc/systemd/system/": true,
	}
	for pattern, wanted := range want {
		if active[pattern] != wanted {
			t.Fatalf("rule %s active = %v; want %v", pattern, active[pattern], wanted)
		}
	}

	none := compile(t, rules.Env{Installed: nil, RealDir: nil, Init: "openrc"}, sample)
	for _, rule := range none.Rules() {
		if rule.Pattern == "/etc/systemd/system/" && rule.Active {
			t.Fatal("[init:systemd | !init:openrc] holds under openrc")
		}
	}
}

func TestExplainMatchesComponents(t *testing.T) {
	t.Parallel()

	set := compile(t, rules.Env{Installed: installed("sys-process/cronie"), RealDir: nil, Init: ""}, sample)

	tests := []struct {
		name, want, at string
		isDir          bool
	}{
		{name: ldCache, want: ldCache, at: ldCache, isDir: false},
		{name: "/var/log/messages.1.gz", want: "/var/log/messages*", at: "/var/log/messages.1.gz", isDir: false},
		{name: "/var/spool/cron/crontabs/root", want: "/var/spool/cron/", at: "/var/spool/cron", isDir: false},
		{name: "/var/spool/cron", want: "", at: "", isDir: false},
		{name: "/etc/runlevels/default/sshd", want: runlevels, at: runlevels, isDir: false},
		{
			name: "/usr/lib64/python3.13/__pycache__/x.pyc", want: pycache, at: "/usr/lib64/python3.13/__pycache__",
			isDir: false,
		},
		{name: "/usr/lib/python3.12/site-packages/a/b/__pycache__", want: pycache, at: "", isDir: true},
		{name: "/usr/lib/python3.12/__pycache__", want: "", at: "", isDir: false},
		{name: "/opt/cache", want: "/opt/**/cache", at: "/opt/cache", isDir: false},
		{name: "/opt/a/b/cache/x", want: "/opt/**/cache", at: "/opt/a/b/cache", isDir: false},
		{name: "/opt/a/b/cachet", want: "", at: "", isDir: false},
		{name: "/", want: "", at: "", isDir: true},
	}
	for _, test := range tests {
		rule, matchedAt, found := set.Explain(test.name, test.isDir)
		if found != (test.want != "") || rule.Pattern != test.want {
			t.Fatalf("Explain(%q) = %+v, %q, %v; want %q", test.name, rule, matchedAt, found, test.want)
		}

		if test.at != "" && matchedAt != test.at {
			t.Fatalf("Explain(%q) matched at %q; want %q", test.name, matchedAt, test.at)
		}
	}
}

func TestRulesNeverHidePendingUpdates(t *testing.T) {
	t.Parallel()

	set := compile(t, rules.Env{Installed: nil, RealDir: nil, Init: ""}, "/etc/x/*.conf\n/etc/y/\n")

	for name, covered := range map[string]bool{
		"/etc/x/a.conf":            true,
		"/etc/x/._cfg0000_a.conf":  false,
		"/etc/x/._cfg_a.conf":      true,
		"/etc/x/._cfg00x0_a.conf":  true,
		"/etc/y/._cfg0001_b.conf":  true,
		"/etc/x/._cfg0002_c.conf/": true,
	} {
		_, _, found := set.Explain(strings.TrimSuffix(name, "/"), strings.HasSuffix(name, "/"))
		if found != covered {
			t.Errorf("Explain(%q) covered = %v; want %v", name, found, covered)
		}
	}
}

func TestCursorFollowsAWalk(t *testing.T) {
	t.Parallel()

	set := compile(t, rules.Env{Installed: nil, RealDir: nil, Init: ""}, "/a/b/c\n/a/**/z/\n/d*\n", "/a/b/\n")

	root := set.Root()
	if root.Empty() {
		t.Fatal("root cursor is empty")
	}

	cursorA, _, matched := root.Child("a", true)
	if matched {
		t.Fatal("/a matched")
	}

	_, rule, matched := cursorA.Child("b", true)
	if !matched || rule.Pattern != "/a/b/" || rule.File != "sample.conf" || rule.String() != "sample.conf:1: /a/b/" {
		t.Fatalf("/a/b = %+v, %v; want the directory rule of the second file", rule, matched)
	}

	_, _, matched = cursorA.Child("b", false)
	if matched {
		t.Fatal("/a/b/ matched a file")
	}

	other, _, _ := root.Child("x", true)
	if !other.Empty() {
		t.Fatal("cursor below /x is not empty")
	}

	if rules.Digest(nil) == rules.Digest([]*rules.File{parse(t, "/a\n")}) {
		t.Fatal("Digest() ignores the files")
	}
}

func FuzzParse(f *testing.F) {
	f.Add(sample)
	f.Add("[a/b|!c/d]\n/x/**/y/\n")

	f.Fuzz(func(_ *testing.T, text string) {
		file, err := rules.Parse("fuzz.conf", strings.NewReader(text))
		if err != nil {
			return
		}

		// A parsed file compiles and explains any path without failing.
		set := rules.Compile([]*rules.File{file}, rules.Env{Installed: nil, RealDir: nil, Init: ""})
		for _, rule := range set.Rules() {
			set.Explain(rule.Pattern, true)
		}
	})
}

// FuzzMatchesLikePathMatch checks the cursor against path.Match for patterns without "**": a pattern covers a
// path when it matches the path or one of the directories above it.
func FuzzMatchesLikePathMatch(f *testing.F) {
	f.Add("/a/*/c", "/a/b/c/d")
	f.Add("/[a-c]?/x", "/b1/x")
	f.Add(`/a\*`, "/a*")

	f.Fuzz(func(t *testing.T, pattern, name string) {
		if strings.Contains(pattern, "**") || !strings.HasPrefix(name, "/") {
			return
		}

		file, pattern, ok := singlePattern(pattern)
		if !ok {
			return
		}

		name = path.Clean(name)
		want := false

		for prefix := name; prefix != "/"; prefix = path.Dir(prefix) {
			matched, err := path.Match(pattern, prefix)
			if err == nil && matched {
				want = true
			}
		}

		_, _, got := rules.Compile([]*rules.File{file}, rules.Env{Installed: nil, RealDir: nil, Init: ""}).
			Explain(name, true)
		if got != want {
			t.Fatalf("pattern %q, path %q: Explain() = %v; path.Match says %v", pattern, name, got, want)
		}
	})
}

// singlePattern parses text as a file of one pattern and returns the pattern as parsed, since lines are trimmed.
// Directory-only patterns are refused: path.Match knows none.
func singlePattern(text string) (*rules.File, string, bool) {
	file, err := rules.Parse("fuzz.conf", strings.NewReader(text+"\n"))
	if err != nil || len(file.Sections[0].Patterns) != 1 {
		return nil, "", false
	}

	pattern := file.Sections[0].Patterns[0].Text

	return file, pattern, !strings.HasSuffix(pattern, "/")
}

func TestKnownDirectoriesAndResolvedPrefixes(t *testing.T) {
	t.Parallel()

	mergedUsr := func(dir string) string {
		if rest, found := strings.CutPrefix(dir, "/lib"); found && (rest == "" || strings.HasPrefix(rest, "/")) {
			return "/usr/lib" + rest
		}

		return dir
	}

	set := compile(t, rules.Env{Installed: nil, RealDir: mergedUsr, Init: ""},
		"dir /var/cache\n/lib/modules/*/build\n/lib*/x\n/var/cache/known/\n")

	tests := []struct {
		name, want string
		isDir      bool
	}{
		{name: "/var/cache", want: "dir /var/cache", isDir: true},
		{name: "/var/cache", want: "", isDir: false},
		{name: "/var/cache/other", want: "", isDir: true},
		{name: "/var/cache/known/file", want: "/var/cache/known/", isDir: false},
		{name: "/usr/lib/modules/6.6.1/build", want: "/lib/modules/*/build", isDir: true},
		{name: "/lib/modules/6.6.1/build", want: "", isDir: true},
		{name: "/lib64/x", want: "/lib*/x", isDir: false},
	}
	for _, test := range tests {
		rule, _, found := set.Explain(test.name, test.isDir)

		got := ""
		if found {
			got = strings.TrimPrefix(rule.String(), "sample.conf:"+strconv.Itoa(rule.Line)+": ")
		}

		if got != test.want {
			t.Fatalf("Explain(%q, %v) = %q; want %q", test.name, test.isDir, got, test.want)
		}
	}
}
