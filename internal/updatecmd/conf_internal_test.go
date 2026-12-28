package updatecmd

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/distro"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/yamlconf"
)

const syncVariable = "GLUS_SYNC"

// writeConf writes the files of etc/portage, by name, and returns etc.
func writeConf(t *testing.T, files map[string]string) string {
	t.Helper()

	etc := t.TempDir()

	err := os.Mkdir(filepath.Join(etc, "portage"), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range files {
		err = os.WriteFile(filepath.Join(etc, "portage", name), []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	return etc
}

func TestGlusYmlSetsTheVariablesOfGlusConf(t *testing.T) {
	t.Parallel()

	etc := writeConf(t, map[string]string{confFile: `# Settings of the runs.
---
sync: auto
binary: "only"
check: false  # a comment
email:
log_retention_days: 7
exclude:
  - sys-kernel/gentoo*
  - 'sys-kernel/bliss-kernel-bin'
packages: app-admin/salt dev-lang/go
hooks:
  before_sync:
  after_compile: /etc/portage/hooks/update_vm.sh --quiet
environment:
  EMERGE_OPTS: ${EMERGE_OPTS:+${EMERGE_OPTS} }--usepkg=n
  EMPTY: ''
  MORE: ${EMERGE_OPTS} $GLUS_BINARY
`})

	var warnings []string

	dir := filepath.Join(etc, "portage")

	got, file, err := loadConf(dir, map[string]string{"EMERGE_OPTS": "-v"}, func(text string) {
		warnings = append(warnings, text)
	})
	if err != nil || file != filepath.Join(etc, "portage", confFile) || len(warnings) > 0 {
		t.Fatalf("loadConf = %v, %q, %v; warnings %q", got, file, err, warnings)
	}

	want := map[string]string{
		syncVariable: auto, "GLUS_BINARY": "only", "GLUS_CHECK": no, "GLUS_LOG_RETENTION_DAYS": "7",
		"GLUS_EXCLUDE": "sys-kernel/gentoo* sys-kernel/bliss-kernel-bin", "GLUS_PACKAGES": "app-admin/salt dev-lang/go",
		"GLUS_AFTER_COMPILE": "/etc/portage/hooks/update_vm.sh --quiet", "EMERGE_OPTS": "-v --usepkg=n", "EMPTY": "",
		"MORE": "-v --usepkg=n only",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("loadConf = %v; want %v", got, want)
	}
}

func TestGlusYmlReportsEveryMistake(t *testing.T) {
	t.Parallel()

	etc := writeConf(t, map[string]string{confFile: `sync: auto
syncs: true
check:
  - true
exclude:
  - a/b c/d
  -
packages:
  name: x
hooks: /bin/true
environment:
  GLUS_SYNC: false
  1X: y
  X: "${X#y}"
  Y: $(id)
`})

	_, _, err := loadConf(filepath.Join(etc, "portage"), nil, func(string) {})
	if err == nil {
		t.Fatal("loadConf accepted the mistakes")
	}

	assertContains(
		t,
		err.Error(),
		"glus.yml:2: invalid settings: unknown key \"syncs\"",
		"glus.yml:3: invalid settings: check takes one value",
		"glus.yml:6: invalid settings: write one word",
		"glus.yml:7: invalid settings: write one word",
		"glus.yml:8: invalid settings: packages takes a list",
		"glus.yml:10: invalid settings: write the keys of hooks below it",
		"glus.yml:12: invalid settings: set GLUS_SYNC",
		`glus.yml:13: invalid settings: "1X" is not the name`,
		"glus.yml:14: invalid settings: X: invalid syntax",
		"glus.yml:15: invalid settings: Y runs shell commands",
	)

	etc = writeConf(t, map[string]string{confFile: "hooks:\n  after_update: x\n"})

	_, _, err = loadConf(filepath.Join(etc, "portage"), nil, func(string) {})
	if err == nil || !strings.Contains(err.Error(), `glus.yml:2: invalid settings: unknown hook "after_update"`) {
		t.Fatalf("loadConf = %v; want the unknown hook", err)
	}
}

func TestGlusConfIsReadWhenThereIsNoGlusYml(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		files map[string]string
		file  string
		want  map[string]string
		warn  string
	}{
		{map[string]string{}, confFile, nil, ""},
		{
			map[string]string{legacyConfFile: "GLUS_SYNC=false\n"},
			legacyConfFile,
			map[string]string{syncVariable: no},
			"glus.conf is deprecated: write its settings in ",
		},
		{
			map[string]string{legacyConfFile: "GLUS_SYNC=false\n", confFile: "sync: true\n"},
			confFile,
			map[string]string{syncVariable: yes},
			"glus.conf is not read: ",
		},
	} {
		etc := writeConf(t, test.files)

		var warnings string

		got, file, err := loadConf(filepath.Join(etc, "portage"), nil, func(text string) { warnings += text })
		if err != nil || file != filepath.Join(etc, "portage", test.file) || !maps.Equal(got, test.want) {
			t.Errorf("%v: loadConf = %v, %q, %v", test.files, got, file, err)
		}

		if (test.warn == "") != (warnings == "") || !strings.Contains(warnings, test.warn) {
			t.Errorf("%v: warnings %q; want %q", test.files, warnings, test.warn)
		}
	}
}

// TestGlusYmlTemplateSetsTheDefaults checks that conf/glus.yml sets nothing, and that its examples, the commented
// keys and list items, are valid settings with every key.
func TestGlusYmlTemplateSetsTheDefaults(t *testing.T) {
	t.Parallel()

	template, err := os.ReadFile(filepath.Join("..", "..", "conf", confFile))
	if err != nil {
		t.Fatal(err)
	}

	etc := writeConf(t, map[string]string{confFile: string(template)})

	got, _, err := loadConf(filepath.Join(etc, "portage"), nil, func(string) {})
	if err != nil || len(got) > 0 {
		t.Fatalf("the template sets %v, %v", got, err)
	}

	examples := templateExamples(string(template))
	etc = writeConf(t, map[string]string{confFile: examples})

	_, _, err = loadConf(filepath.Join(etc, "portage"), nil, func(string) {})
	if err != nil {
		t.Fatalf("the examples of the template: %v\n%s", err, examples)
	}

	keys := exampleKeys(t, examples)
	sections := []string{hooksKey, environmentKey, healthchecksKey}

	for _, key := range slices.Concat(scalarKeys(), listKeys(), hookKeys(), sections) {
		if !slices.Contains(keys, key) {
			t.Errorf("the template lacks an example of %s", key)
		}
	}
}

// templateExamples are the lines of template that "# " comments out and that are keys or list items, without it.
func templateExamples(template string) string {
	var examples []string

	for line := range strings.Lines(template) {
		rest, found := strings.CutPrefix(line, "# ")
		content := strings.TrimLeft(rest, " ")
		key, value, colon := strings.Cut(strings.TrimSuffix(content, "\n"), ":")

		if found && (strings.HasPrefix(content, "- ") || colon && shellName(key) && (value == "" || value[0] == ' ')) {
			examples = append(examples, rest)
		}
	}

	return strings.Join(examples, "")
}

// exampleKeys are the keys of examples and of its hooks.
func exampleKeys(t *testing.T, examples string) []string {
	t.Helper()

	entries, err := yamlconf.Parse(confFile, examples)
	if err != nil {
		t.Fatal(err)
	}

	var keys []string

	for _, entry := range entries {
		keys = append(keys, entry.Key)

		if entry.Key == hooksKey {
			for _, field := range entry.Fields {
				keys = append(keys, field.Key)
			}
		}
	}

	return keys
}

func TestGlusYmlIsInTheDirectoryOfTheDistribution(t *testing.T) {
	t.Parallel()

	tests := []struct {
		osRelease string
		vars      map[string]string
		want      string
	}{
		{osRelease: "", vars: map[string]string{}, want: "/etc/portage"},
		{osRelease: "ID=gentoo\n", vars: map[string]string{"ETCDIR": "/tmp/etc"}, want: "/tmp/etc/portage"},
		{osRelease: "ID=ubuntu\nID_LIKE=debian\n", vars: map[string]string{}, want: "/etc/glus"},
		{osRelease: "ID=debian\n", vars: map[string]string{"ETCDIR": "/tmp/etc"}, want: "/tmp/etc/glus"},
	}

	for _, test := range tests {
		sys := defaultSystem()
		sys.release = distro.Parse(test.osRelease)

		if got := sys.confDir(test.vars); got != test.want {
			t.Errorf("confDir with %q and %v = %q; want %q", test.osRelease, test.vars, got, test.want)
		}
	}
}

// glus.yml is a link to a file that is gone, as to a configuration that is not mounted: the run went on with the
// defaults, without the exclusions, the clients or the hooks of the administrator.
func TestARunStopsWithoutTheGlusYMLOfADanglingLink(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	name := filepath.Join(fix.dir, "etc", "portage", confFile)

	err := os.Remove(name)
	if err == nil {
		err = os.Symlink(filepath.Join(fix.dir, "gone.yml"), name)
	}

	if err != nil {
		t.Fatal(err)
	}

	got := fix.run(t, noSync, noSec, colorOff)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "[ERROR] ", confFile)

	if calls := fix.calls(t, emergeFn); len(calls) > 0 {
		t.Errorf("emerge ran: %q", calls)
	}
}

// A system that still has a glus.conf, which is a link to a file that is gone: the run told that glus.conf is
// deprecated, and went on with the defaults, as it did with a glus.yml like that.
func TestARunStopsWithoutTheGlusConfOfADanglingLink(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	dir := filepath.Join(fix.dir, "etc", "portage")

	err := os.Remove(filepath.Join(dir, confFile))
	if err == nil {
		err = os.Symlink(filepath.Join(fix.dir, "gone.conf"), filepath.Join(dir, legacyConfFile))
	}

	if err != nil {
		t.Fatal(err)
	}

	got := fix.run(t, noSync, noSec, colorOff)
	assertStatus(t, got, cli.ExitUsage)
	assertContains(t, got.stderr, "[ERROR] ", legacyConfFile)

	if calls := fix.calls(t, emergeFn); len(calls) > 0 {
		t.Errorf("emerge ran: %q", calls)
	}
}
