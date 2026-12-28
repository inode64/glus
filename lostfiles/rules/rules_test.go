package rules_test

import (
	"errors"
	"fmt"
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

	// A name without a category is a package of dpkg, so [Cat] is bad for its capital.
	bad := "relative\n/a/../b\n/\n/**\n/a**/b\n/[a\n[]\n[Cat]\n[init:Open RC]\n[os:De bian]\n[a/b\n[* | a/b]\n" +
		"/ok\n"

	_, err := rules.Parse("bad.conf", strings.NewReader(bad))
	if !errors.Is(err, rules.ErrSyntax) {
		t.Fatalf("Parse() error = %v; want ErrSyntax", err)
	}

	for number := 1; number <= 12; number++ {
		if !strings.Contains(err.Error(), "bad.conf:"+strconv.Itoa(number)+":") {
			t.Fatalf("Parse() error does not report line %d:\n%v", number, err)
		}
	}

	if strings.Contains(err.Error(), "bad.conf:13:") {
		t.Fatalf("Parse() reports a valid line:\n%v", err)
	}
}

func TestConditionsFollowTheSystem(t *testing.T) {
	t.Parallel()

	env := rules.Env{
		Installed: installed("sys-process/fcron", "sys-apps/systemd"),
		RealDir:   nil,
		Versions:  nil,
		OS:        nil, Init: "systemd",
	}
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

	none := compile(t, rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: "openrc"}, sample)
	for _, rule := range none.Rules() {
		if rule.Pattern == "/etc/systemd/system/" && rule.Active {
			t.Fatal("[init:systemd | !init:openrc] holds under openrc")
		}
	}
}

func TestConditionsFollowTheDistribution(t *testing.T) {
	t.Parallel()

	const text = "[os:gentoo]\n/etc/portage/\n[os:debian]\n/var/lib/dpkg/\n[!os:debian]\n/var/db/pkg/\n" +
		"[openssh-server | sudo]\n/etc/ssh/ssh_host_*\n"

	sections := parse(t, text).Sections[1:]

	headers := make([]string, 0, len(sections))
	for _, section := range sections {
		headers = append(headers, section.Condition.String())
	}

	if strings.Join(headers, ", ") != "os:gentoo, os:debian, !os:debian, openssh-server | sudo" {
		t.Errorf("headers = %q", headers)
	}

	ubuntu := func(id string) bool { return id == "ubuntu" || id == debian }

	for _, test := range []struct {
		os   func(string) bool
		want map[string]bool
	}{
		{os: ubuntu, want: map[string]bool{
			"/etc/portage/": false, "/var/lib/dpkg/": true, "/var/db/pkg/": false, "/etc/ssh/ssh_host_*": true,
		}},
		{os: nil, want: map[string]bool{
			"/etc/portage/": false, "/var/lib/dpkg/": false, "/var/db/pkg/": true, "/etc/ssh/ssh_host_*": false,
		}},
	} {
		installedThere := installed()
		if test.os != nil {
			installedThere = installed("openssh-server")
		}

		set := compile(
			t,
			rules.Env{Installed: installedThere, RealDir: nil, Versions: nil, OS: test.os, Init: ""},
			text,
		)
		for _, rule := range set.Rules() {
			if rule.Active != test.want[rule.Pattern] {
				t.Errorf("rule %s active = %t; want %t", rule.Pattern, rule.Active, test.want[rule.Pattern])
			}
		}
	}
}

func TestExplainMatchesComponents(t *testing.T) {
	t.Parallel()

	set := compile(
		t,
		rules.Env{Installed: installed("sys-process/cronie"), RealDir: nil, Versions: nil, OS: nil, Init: ""},
		sample,
	)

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

	set := compile(
		t,
		rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: ""},
		"/etc/x/*.conf\n/etc/y/\n/etc/z/*\n",
	)

	for name, covered := range map[string]bool{
		"/etc/z/a.conf.dpkg-dist":  false,
		"/etc/z/a.conf.ucf-new":    false,
		"/etc/z/.dpkg-dist":        true,
		"/etc/z/a.conf.dpkg-old":   true,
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

	set := compile(
		t,
		rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: ""},
		"/a/b/c\n/a/**/z/\n/d*\n",
		"/a/b/\n",
	)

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
		set := rules.Compile(
			[]*rules.File{file},
			rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: ""},
		)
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

		env := rules.Env{Installed: nil, RealDir: nil, Versions: nil, OS: nil, Init: ""}

		_, _, got := rules.Compile([]*rules.File{file}, env).Explain(name, true)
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

	set := compile(t, rules.Env{Installed: nil, RealDir: mergedUsr, Versions: nil, OS: nil, Init: ""},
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

// A "generated" line covers what it matches, as a plain one does; a plain line that matches the same path is the one
// named, since it keeps a lost directory that holds the path from deletion and a "generated" one does not.
func TestGeneratedRules(t *testing.T) {
	t.Parallel()

	isInstalled, versions := versionsOf(map[string][]string{"dev-lang/python": {"3.14.10_p1"}})
	set := compile(t, rules.Env{Installed: isInstalled, RealDir: nil, Versions: versions, OS: nil, Init: ""},
		"generated /usr/share/fonts/**/fonts.dir\n/usr/share/fonts/kept/fonts.dir\n"+
			"[dev-lang/python]\ngenerated /usr/**/__pycache__/*.cpython-${MAJOR}${MINOR}.*pyc\n")

	for _, test := range []struct {
		name, want string
		generated  bool
	}{
		{
			name: "/usr/share/fonts/OTF/fonts.dir", want: "sample.conf:1: generated /usr/share/fonts/**/fonts.dir",
			generated: true,
		},
		{
			name: "/usr/share/fonts/kept/fonts.dir", want: "sample.conf:2: /usr/share/fonts/kept/fonts.dir",
			generated: false,
		},
		{
			name: "/usr/lib/python3.13/__pycache__/a.cpython-314.pyc",
			want: "sample.conf:4: generated /usr/**/__pycache__/*.cpython-314.*pyc", generated: true,
		},
	} {
		rule, _, found := set.Explain(test.name, false)
		if !found || rule.String() != test.want || rule.Generated != test.generated {
			t.Errorf("Explain(%q) = %q, generated %v, %v; want %q, generated %v", test.name, rule.String(),
				rule.Generated, found, test.want, test.generated)
		}
	}

	if rules.Digest([]*rules.File{parse(t, "/a\n")}) == rules.Digest([]*rules.File{parse(t, "generated /a\n")}) {
		t.Error("Digest() ignores the generated prefix")
	}
}

// versionsOf gives the installed versions of each package to Env.
func versionsOf(versions map[string][]string) (func(string) bool, func(string) []string) {
	return func(cp string) bool { return len(versions[cp]) > 0 }, func(cp string) []string { return versions[cp] }
}

func TestMacrosExpandForEachInstalledVersion(t *testing.T) {
	t.Parallel()

	const text = `[dev-lang/python | dev-lang/pypy]
/usr/lib/python${MAJOR}.${MINOR}/foo/
dir /usr/share/doc/python-${PV}
[dev-db/postgresql]
/etc/postgresql-${MAJOR}/pg_hba.conf
/etc/postgresql-${MAJOR}.${MINOR}/old
[app-misc/absent]
/opt/absent-${PV}
`

	isInstalled, versions := versionsOf(map[string][]string{
		"dev-lang/python":   {"3.13.9", "3.14.10_p1"},
		"dev-lang/pypy":     {"3.11.7.3.20"},
		"dev-db/postgresql": {"18"},
	})
	set := compile(t, rules.Env{Installed: isInstalled, RealDir: nil, Versions: versions, OS: nil, Init: ""}, text)

	got := make([]string, 0, len(set.Rules()))
	for _, rule := range set.Rules() {
		got = append(got, fmt.Sprintf("%v %d %s", rule.Active, rule.Line, rule))
	}

	// 18 has no minor number, so the last postgresql line has no version to apply to.
	want := []string{
		"true 2 sample.conf:2: /usr/lib/python3.13/foo/",
		"true 2 sample.conf:2: /usr/lib/python3.14/foo/",
		"true 2 sample.conf:2: /usr/lib/python3.11/foo/",
		"true 3 sample.conf:3: dir /usr/share/doc/python-3.13.9",
		"true 3 sample.conf:3: dir /usr/share/doc/python-3.14.10_p1",
		"true 3 sample.conf:3: dir /usr/share/doc/python-3.11.7.3.20",
		"true 5 sample.conf:5: /etc/postgresql-18/pg_hba.conf",
		"false 6 sample.conf:6: /etc/postgresql-${MAJOR}.${MINOR}/old",
		"false 8 sample.conf:8: /opt/absent-${PV}",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rules:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for name, want := range map[string]bool{
		"/usr/lib/python3.14/foo/x": true, "/usr/lib/python3.12/foo/x": false, "/etc/postgresql-18/pg_hba.conf": true,
		"/etc/postgresql-17/pg_hba.conf": false,
	} {
		if _, _, matched := set.Explain(name, false); matched != want {
			t.Errorf("Explain(%s) matched = %v; want %v", name, matched, want)
		}
	}

	// Without the versions of the system, the patterns with macros apply nowhere.
	none := compile(t, rules.Env{Installed: isInstalled, RealDir: nil, Versions: nil, OS: nil, Init: ""}, text)
	if _, _, matched := none.Explain("/usr/lib/python3.14/foo/x", false); matched {
		t.Error("a pattern with macros applies without versions")
	}
}

func TestMacrosNeedAPackageHeader(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"/opt/foo-${PV}\n",
		"[*]\n/opt/foo-${PV}\n",
		"[!dev-lang/python]\n/opt/foo-${MAJOR}\n",
		"[init:openrc]\n/opt/foo-${MINOR}\n",
		"[dev-lang/python]\n/opt/foo-${SLOT}\n",
		"[dev-lang/python]\n/opt/foo-${PV\n",
		"[dev-lang/python]\n/opt/foo-$PV}/${PV\n",
	} {
		_, err := rules.Parse("macros.conf", strings.NewReader(text))
		if !errors.Is(err, rules.ErrSyntax) {
			t.Errorf("Parse(%q) error = %v; want ErrSyntax", text, err)
		}
	}

	_, err := rules.ParsePattern("/opt/foo-${PV}")
	if !errors.Is(err, rules.ErrSyntax) {
		t.Errorf("ParsePattern() error = %v; want ErrSyntax", err)
	}

	_, err = rules.Parse("macros.conf", strings.NewReader("[dev-lang/python | !sys-apps/systemd]\n/opt/foo-${PV}/\n"))
	if err != nil {
		t.Errorf("Parse() error = %v; want none below a header with a package", err)
	}
}

// Trigger: a Gentoo system with ccache, sccache, distcc or icecream: after each installation of a compiler,
// "eselect compiler-shadow" writes the links to the wrapper in the directory that the package names in
// /usr/share/shadowman/tools. No package records them, so they were lost; without them FEATURES=ccache is dropped.
func TestShippedRulesKeepTheLinksOfTheCompilerWrappers(t *testing.T) {
	t.Parallel()

	files, err := rules.Load(treeRoot(t, nil), rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct{ pkg, dir, link string }{
		{pkg: "dev-util/ccache", dir: "/usr/lib/ccache", link: "/usr/lib/ccache/bin/gcc"},
		{pkg: "dev-util/sccache", dir: "/usr/lib/sccache", link: "/usr/lib/sccache/bin/gcc"},
		{pkg: "sys-devel/distcc", dir: "", link: "/usr/lib/distcc/gcc"},
		{pkg: "sys-devel/icecream", dir: "/usr/libexec/icecc", link: "/usr/libexec/icecc/bin/gcc"},
	} {
		for _, pkg := range []string{test.pkg, "app-misc/other"} {
			set := rules.Compile(files, rules.Env{
				Installed: installed(pkg), RealDir: nil, Versions: nil,
				OS: func(id string) bool { return id == gentoo }, Init: "",
			})
			want := pkg == test.pkg

			if _, _, found := set.Explain(test.link, false); found != want {
				t.Errorf("with %s, Explain(%s) = %v; want %v", pkg, test.link, found, want)
			}

			if test.dir == "" {
				continue
			}

			if _, _, found := set.Explain(test.dir, true); found != want {
				t.Errorf("with %s, Explain(%s) = %v; want %v", pkg, test.dir, found, want)
			}
		}
	}
}
