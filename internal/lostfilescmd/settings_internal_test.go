package lostfilescmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	stray = "/usr/bin/stray"
	// gentooSettings is the settings file of the Gentoo trees of the tests.
	gentooSettings = "/etc/portage/lostfiles.yml"
	journal        = "/var/log/journal/system.journal"
	initFlag       = "--init"
	listRulesFlag  = "--list-rules"
	keysAndValues  = "the settings are keys with their values"
	onePerLine     = "one per line"
)

func TestParseSettings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		text     string
		init     string
		excludes []string
		lines    []int
		accept   bool
	}{
		{name: "empty", text: "", init: "", excludes: nil, lines: nil, accept: false},
		{name: "comments only", text: "# nothing\n\n  # set\n", init: "", excludes: nil, lines: nil, accept: false},
		{name: "shipped", text: shippedSettings(t), init: autoInit, excludes: nil, lines: nil, accept: false},
		{
			name: "all",
			text: "---\ninit: openrc  # this host\naccept_open: true\nexclude:\n  - /srv/backup/\n\n  # old\n" +
				"  - /var/lib/a/**/*.tmp\n",
			init:     openrcInit,
			excludes: []string{"/srv/backup/", "/var/lib/a/**/*.tmp"},
			lines:    []int{5, 8},
			accept:   true,
		},
		{
			name: "quoted and indentless",
			text: "init: 'systemd'\nexclude:\n- '/opt/it''s'\n- \"/opt/a\\\\b\" # c\n- /opt/x#y\naccept_open: 'true'\n",
			init: systemdInit, excludes: []string{"/opt/it's", `/opt/a\b`, "/opt/x#y"}, lines: []int{3, 4, 5},
			accept: true,
		},
		{name: "off", text: "accept_open: false\n", init: "", excludes: nil, lines: nil, accept: false},
		{
			name: "nulls", text: "init: ~\nexclude: null\naccept_open: ~\n", init: "", excludes: nil, lines: nil,
			accept: false,
		},
		{
			name: "capital nulls", text: "init: NULL\nexclude: Null # none\n", init: "", excludes: nil, lines: nil,
			accept: false,
		},
		{name: "empty list", text: "init:\nexclude: []  # none\n", init: "", excludes: nil, lines: nil, accept: false},
	}

	for _, test := range tests {
		got, err := parseSettings(gentooSettings, test.text)
		if err != nil {
			t.Errorf("%s: %v", test.name, err)

			continue
		}

		texts, lines := make([]string, 0, len(got.excludes)), make([]int, 0, len(got.excludes))
		for _, pattern := range got.excludes {
			texts, lines = append(texts, pattern.Text), append(lines, pattern.Line)
		}

		if got.init != test.init || !slices.Equal(texts, test.excludes) || !slices.Equal(lines, test.lines) ||
			got.acceptOpen != test.accept {
			t.Errorf("%s: init %q, excludes %q at %v, accept_open %v; want %q, %q at %v, %v", test.name, got.init,
				texts, lines, got.acceptOpen, test.init, test.excludes, test.lines, test.accept)
		}
	}
}

func TestParseSettingsRejects(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"init: runit\n":                     ":1: invalid settings: init takes auto, openrc or systemd",
		"init: openrc\ninit: systemd\n":     ":2: invalid settings: init is set twice",
		"exlude:\n":                         `unknown key "exlude"`,
		"exclude: /srv\n":                   onePerLine,
		"- /srv\n":                          keysAndValues,
		"init: auto\n  - /srv\n":            `init takes auto, openrc or systemd, not "auto - /srv"`,
		"exclude:\n  - relative\n":          `:2: invalid settings: invalid rule: "relative" is not absolute`,
		"exclude:\n  -\n":                   `"" is not absolute`,
		"exclude:\n  - *.bak\n":             "unknown anchor",
		"exclude:\n  - /a: b\n":             ":2: invalid settings: an item of exclude holds more than one value",
		"exclude:\n  - '/a\n":               "unexpected end of stream",
		"exclude:\n  - '/a'b\n":             ":2: invalid settings: did not find expected",
		"init: auto\n\t- /a\n":              ":2: invalid settings: found a tab character",
		"exclude: ~\n  - /a\n":              onePerLine,
		"exclude:\n  - /a\n- /b\n":          ":3: invalid settings: did not find expected key",
		"exclude:\n  nested: 1\n":           onePerLine,
		"init\n":                            keysAndValues,
		"init:auto\n":                       keysAndValues,
		"exclude:\n  - /a\n---\n":           ":3: invalid settings: a second document",
		"init: openrc\nexclude:\n  - rel\n": ":3:",
		"accept_open: yes\n":                ":1: invalid settings: accept_open takes true or false",
		"accept_open: True\n":               "accept_open takes true or false",
		"accept_open:\n  - true\n":          "accept_open takes true or false",
		"confirm_delete: no\n":              ":1: invalid settings: confirm_delete takes true or false",
	} {
		_, err := parseSettings(gentooSettings, text)
		if !errors.Is(err, errSettings) || !strings.Contains(err.Error(), gentooSettings+":") ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("parseSettings(gentooSettings, %q) = %v; want an error with %q", text, err, want)
		}
	}

	// Every malformed line is reported, not only the first.
	_, err := parseSettings(gentooSettings, "init: runit\nexclude:\n  - relative\n")
	if err == nil || !strings.Contains(err.Error(), ":1:") || !strings.Contains(err.Error(), ":3:") {
		t.Errorf("two bad lines: %v", err)
	}
}

func TestAcceptOpenOfTheSettings(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args    []string
		setting bool
		want    bool
	}{
		{args: nil, setting: true, want: true},
		{args: nil, setting: false, want: false},
		{args: []string{"--accept-open=false"}, setting: true, want: false},
		{args: []string{"--accept-open"}, setting: false, want: true},
		// The settings of a tree mounted elsewhere describe a system that is not running here.
		{args: []string{rootFlag, otherTree}, setting: true, want: false},
	} {
		opts, err := parse(test.args)
		if err != nil {
			t.Fatalf("parse(%q): %v", test.args, err)
		}

		opts.settings.acceptOpen = test.setting
		if got := opts.acceptsOpen(); got != test.want {
			t.Errorf("%q with accept_open %v: %v; want %v", test.args, test.setting, got, test.want)
		}
	}
}

func TestConfirmDeleteOfTheSettings(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		text string
		args []string
		want bool
	}{
		{text: "", args: nil, want: true},
		{text: shippedSettings(t), args: nil, want: true},
		{text: "confirm_delete: true\n", args: nil, want: true},
		{text: "confirm_delete: ~\n", args: nil, want: true},
		{text: "confirm_delete: false\n", args: nil, want: false},
		{text: "confirm_delete: false\n", args: []string{"--confirm-delete"}, want: true},
		{text: "confirm_delete: true\n", args: []string{atOnceFlag}, want: false},
		{text: "", args: []string{atOnceFlag}, want: false},
	} {
		got, err := parseSettings(gentooSettings, test.text)
		if err != nil {
			t.Fatalf("parseSettings(gentooSettings, %q): %v", test.text, err)
		}

		opts, err := parse(append([]string{"-i"}, test.args...))
		if err != nil {
			t.Fatalf("parse(%q): %v", test.args, err)
		}

		opts.settings = got
		if confirms := opts.confirmsDeletion(); confirms != test.want {
			t.Errorf("%q with %q: asks %v; want %v", test.args, test.text, confirms, test.want)
		}
	}
}

func TestSettingsFileOfTheTree(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, journal, "")
	vdbtest.File(t, dir, gentooSettings, "init: systemd\nexclude:\n  - "+stray+"\n")

	tests := []struct {
		want   string
		args   []string
		status int
	}{
		// The file's init system applies; --init overrides it.
		{want: "verdict: not reported\n", args: []string{explainFlag, journal}, status: cli.ExitOK},
		{
			want: "verdict: lost\n", args: []string{initFlag, openrcInit, explainFlag, journal},
			status: cli.ExitFound,
		},
		{
			want:   "rule: " + gentooSettings + ":3: " + stray + " at",
			args:   []string{explainFlag, stray},
			status: cli.ExitOK,
		},
		{
			want: "active   [*] " + gentooSettings + ":3: " + stray + "\n", args: []string{listRulesFlag},
			status: cli.ExitOK,
		},
		{want: "162 rule files are valid\n", args: []string{"--check-rules"}, status: cli.ExitOK},
	}

	for _, test := range tests {
		var stdout, stderr bytes.Buffer

		status := run(t.Context(), append([]string{rootFlag, dir}, test.args...), &stdout, &stderr, mountinfo)
		if status != test.status || !strings.Contains(stdout.String(), test.want) {
			t.Errorf("%q: %d\n%s%s\nwant %d with %q", test.args, status, stdout.String(), stderr.String(),
				test.status, test.want)
		}
	}

	var stdout, stderr bytes.Buffer

	run(t.Context(), []string{rootFlag, dir, "/usr/bin"}, &stdout, &stderr, mountinfo)

	if strings.Contains(stdout.String(), stray) {
		t.Errorf("a scan lists %s, which the settings exclude:\n%s", stray, stdout.String())
	}
}

func TestBrokenSettingsStopTheScan(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, gentooSettings, "init: runit\n")

	for _, args := range [][]string{{rootFlag, dir}, {rootFlag, dir, "--check-rules"}} {
		var stdout, stderr bytes.Buffer

		status := run(t.Context(), args, &stdout, &stderr, mountinfo)
		if status != cli.ExitUsage || !strings.Contains(stderr.String(), gentooSettings+":1: invalid settings") {
			t.Errorf("%q: %d\n%s", args, status, stderr.String())
		}
	}

	err := os.Chmod(filepath.Join(dir, gentooSettings), 0)
	if err != nil {
		t.Fatal(err)
	}

	root := vdbtest.Root(t, dir)

	_, err = root.ReadFile(gentooSettings)
	if err == nil {
		t.Skip("running as root: the settings stay readable")
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), []string{rootFlag, dir}, &stdout, &stderr, mountinfo)
	if status != cli.ExitUsage || !strings.Contains(stderr.String(), "settings: read "+gentooSettings) {
		t.Errorf("unreadable settings: %d\n%s", status, stderr.String())
	}
}

func FuzzParseSettings(f *testing.F) {
	for _, seed := range []string{
		"init: auto\nexclude:\n  - /a/\n", "exclude: []\n", "- '/x''y'\n", "init: \"o\\\"\"\n", "exclude:\n-\n",
		"---\ninit: systemd # x\n", "exclude:\n  - /a #b\n  - \"/c\" # d\n",
		"exclude:\n-\n /0", "exclude: [/a,\n /b]\n", "exclude:\r  - /a\r",
	} {
		f.Add(seed)
	}

	// YAML breaks lines at each of these.
	breaks := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

	f.Fuzz(func(t *testing.T, text string) {
		got, err := parseSettings(gentooSettings, text)
		if err != nil {
			if !errors.Is(err, errSettings) {
				t.Fatalf("parseSettings(gentooSettings, %q): %v does not wrap errSettings", text, err)
			}

			return
		}

		// An accepted file names a known init system, and each exclusion comes from its line, which need not be that of
		// the dash of its item.
		lines := strings.Split(breaks.Replace(text), "\n")
		if got.init != "" && !isInitSystem(got.init) {
			t.Fatalf("parseSettings(gentooSettings, %q): init %q", text, got.init)
		}

		for _, pattern := range got.excludes {
			if pattern.Line < 1 || pattern.Line > len(lines) || strings.TrimSpace(lines[pattern.Line-1]) == "" {
				t.Fatalf("parseSettings(gentooSettings, %q): %q at line %d", text, pattern.Text, pattern.Line)
			}
		}
	})
}

// shippedSettings is the file that "make install" puts in /etc/portage.
func shippedSettings(t *testing.T) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join("..", "..", "conf", "lostfiles.yml"))
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func TestWithExclusion(t *testing.T) {
	t.Parallel()

	shipped := shippedSettings(t)
	head, examples, _ := strings.Cut(shipped, "exclude:\n")

	tests := []struct{ text, want string }{
		{text: "", want: "exclude:\n  - /n\n"},
		{text: "init: openrc", want: "init: openrc\nexclude:\n  - /n\n"},
		{text: shipped, want: head + "exclude:\n  - /n\n" + examples},
		{
			text: "exclude:\n  - /a\n  # old\n  - /b  # c\n\n# end\ninit: auto\n",
			want: "exclude:\n  - /a\n  # old\n  - /b  # c\n  - /n\n\n# end\ninit: auto\n",
		},
		{text: "exclude:\n- /a\ninit: auto\n", want: "exclude:\n- /a\n- /n\ninit: auto\n"},
		{text: "exclude: []  # none\ninit: auto\n", want: "exclude:\n  - /n\ninit: auto\n"},
		{text: "exclude: ~\n", want: "exclude:\n  - /n\n"},
		{text: "exclude:\n  - /a", want: "exclude:\n  - /a\n  - /n\n"},
		{text: "init: auto\r\nexclude:\r\n  - /a\r\n", want: "init: auto\r\nexclude:\r\n  - /a\r\n  - /n\r\n"},
	}

	for _, test := range tests {
		if got := withExclusion(test.text, "/n"); got != test.want {
			t.Errorf("withExclusion(%q) =\n%q\nwant\n%q", test.text, got, test.want)
		}
	}
}

func TestAddExclusion(t *testing.T) {
	t.Parallel()

	dir, _ := lostfilestest.Tree(t)

	root := vdbtest.Root(t, dir)

	vdbtest.Dir(t, dir, "/etc/portage")

	for _, pattern := range []string{"/srv/a/", "/srv/it's #1", `/srv/\*`} {
		added, addErr := addExclusion(root, pattern)
		if !added || addErr != nil {
			t.Fatalf("addExclusion(%q) = %t, %v", pattern, added, addErr)
		}
	}

	content, err := root.ReadFile(gentooSettings)
	if err != nil {
		t.Fatal(err)
	}

	want := "exclude:\n  - /srv/a/\n  - '/srv/it''s #1'\n  - /srv/\\*\n"
	if string(content) != want {
		t.Fatalf("settings\n%s\nwant\n%s", content, want)
	}

	// Already listed: nothing changes.
	added, err := addExclusion(root, "/srv/a/")
	if added || err != nil {
		t.Errorf("addExclusion(listed) = %t, %v; want false", added, err)
	}

	for _, pattern := range []string{"/srv/tab\there", "/srv/line\nbreak", "relative", "/srv/\xffname"} {
		_, err = addExclusion(root, pattern)
		if !errors.Is(err, errSettings) {
			t.Errorf("addExclusion(%q) = %v; want an error", pattern, err)
		}
	}

	after, err := root.ReadFile(gentooSettings)
	if err != nil || string(after) != want {
		t.Errorf("refused exclusions changed the settings: %q, %v", after, err)
	}
}

// The items are added one per line, so a list written as [...] would lose its own: it is left alone.
func TestAddExclusionLeavesAFlowList(t *testing.T) {
	t.Parallel()

	dir, _ := lostfilestest.Tree(t)

	root := vdbtest.Root(t, dir)

	flow := "exclude: [/srv/a, /srv/b]\n"
	vdbtest.File(t, dir, gentooSettings, flow)

	_, err := addExclusion(root, "/srv/y")
	content, readErr := root.ReadFile(gentooSettings)

	if !errors.Is(err, errSettings) || readErr != nil || string(content) != flow {
		t.Errorf("addExclusion() on a [...] list = %v, settings %q, %v; want an error and the file unchanged", err,
			content, readErr)
	}
}

func TestAddExclusionKeepsTheFile(t *testing.T) {
	t.Parallel()

	dir, _ := lostfilestest.Tree(t)

	root := vdbtest.Root(t, dir)

	// A link to the real file, with its own mode: the link stays, the file gets the item and keeps its mode.
	target := "/etc/glus/lostfiles.yml"
	vdbtest.File(t, dir, target, "init: openrc\n")
	vdbtest.Link(t, dir, gentooSettings, target)

	err := os.Chmod(filepath.Join(dir, target), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	added, err := addExclusion(root, "/srv/x")
	if !added || err != nil {
		t.Fatalf("addExclusion() = %t, %v", added, err)
	}

	info, err := os.Lstat(filepath.Join(dir, gentooSettings))
	if err != nil || info.Mode().Type() != fs.ModeSymlink {
		t.Errorf("the link was replaced: %v, %v", info, err)
	}

	info, err = os.Stat(filepath.Join(dir, target))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode of the settings %v, %v; want 0600", info, err)
	}

	content, err := root.ReadFile(target)
	if err != nil || string(content) != "init: openrc\nexclude:\n  - /srv/x\n" {
		t.Errorf("settings %q, %v", content, err)
	}

	// A broken file is left alone.
	vdbtest.File(t, dir, target, "init: runit\n")

	_, err = addExclusion(root, "/srv/y")
	if !errors.Is(err, errSettings) {
		t.Errorf("addExclusion() on a broken file = %v; want an error", err)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "etc", "glus"))
	if err != nil || len(entries) != 1 {
		t.Errorf("files next to the settings: %v, %v; want no temporary file left", entries, err)
	}
}

func TestSettingsFileFollowsTheDistribution(t *testing.T) {
	t.Parallel()

	const debianSettings = "/etc/glus/lostfiles.yml"

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=debian\n")
	vdbtest.File(t, dir, debianSettings, "init: systemd\n")
	vdbtest.File(t, dir, gentooSettings, "init: openrc\n")

	root := vdbtest.Root(t, dir)

	read, err := readSettings(root)
	if err != nil || read.file != debianSettings || read.init != systemdInit {
		t.Errorf("readSettings() = %+v, %v; want %s and init systemd", read, err, debianSettings)
	}

	added, err := addExclusion(root, "/srv/x")
	if err != nil || !added {
		t.Fatalf("addExclusion() = %t, %v", added, err)
	}

	content, err := root.ReadFile(debianSettings)
	if err != nil || string(content) != "init: systemd\nexclude:\n  - /srv/x\n" {
		t.Errorf("%s = %q, %v", debianSettings, content, err)
	}
}

// Debian has no /etc/glus until something puts it there.
func TestAddExclusionMakesTheDirectoryOfTheSettings(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=debian\n")

	root := vdbtest.Root(t, dir)

	added, err := addExclusion(root, "/srv/x")
	if err != nil || !added {
		t.Fatalf("addExclusion() = %t, %v", added, err)
	}

	content, err := root.ReadFile("/etc/glus/lostfiles.yml")
	if err != nil || string(content) != "exclude:\n  - /srv/x\n" {
		t.Errorf("/etc/glus/lostfiles.yml = %q, %v", content, err)
	}
}
