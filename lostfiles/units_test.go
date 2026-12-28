package lostfiles_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// addUnits adds to the tree at dir packages with service units whose directives make systemd create directories,
// and what systemd created from them.
func addUnits(t *testing.T, dir string) {
	t.Helper()

	vdbtest.Install(t, dir, "x11-misc/colord-1", "0", "dir /usr/lib/systemd/system",
		"obj /usr/lib/systemd/system/colord.service 0 1", "obj /usr/lib/systemd/system/colord.socket 0 1",
		"obj /usr/lib/systemd/system/masked.service 0 1")
	vdbtest.Install(t, dir, "app-misc/dyn-1", "0", "obj /usr/lib/systemd/system/dyn@.service 0 1")

	files := map[string]string{
		"/usr/lib/systemd/system/colord.service": "[Unit]\nDescription=colord\n\n[Service]\n" +
			"ConfigurationDirectory=colord\nStateDirectory=colord\nCacheDirectory=colord\n" +
			"# LogsDirectory=commented\nLogsDirectory=reset\nLogsDirectory=\nLogsDirectory=colord colord-extra:colord-link\n",
		// With DynamicUser=, systemd puts the directories below private/ and links their names to them.
		"/usr/lib/systemd/system/dyn@.service": "[Service]\nDynamicUser=yes\nCacheDirectory=dyn dyn/%i\n" +
			"ConfigurationDirectory=dyn\n",
		"/usr/lib/systemd/system/masked.service": "[Service]\nStateDirectory=masked\n",
		"/usr/lib/systemd/system/orphan.service": "[Service]\nStateDirectory=orphan\n",
		"/usr/lib/systemd/system/colord.socket":  "[Socket]\nStateDirectory=socket\n",
		"/var/cache/colord/cache.db":             "",
		"/var/log/colord/colord.log":             "",
		"/var/log/colord-extra/log":              "",
		"/var/log/reset/log":                     "",
		"/var/cache/private/dyn/data":            "",
		"/var/lib/masked/data":                   "",
		"/var/lib/orphan/data":                   "",
		"/var/lib/socket/data":                   "",
		"/etc/colord/admin.conf":                 "",
		"/etc/dyn/admin.conf":                    "",
		"/dev/null":                              "",
	}
	for name, content := range files {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Dir(t, dir, "/var/lib/colord")
	vdbtest.Link(t, dir, "/var/log/colord-link", "colord-extra")
	vdbtest.Link(t, dir, "/var/cache/dyn", "private/dyn")
	vdbtest.Link(t, dir, "/etc/systemd/system/masked.service", "/dev/null")
}

func TestUnitDirectoriesOfPackagesAreExpectedUnderSystemd(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	addUnits(t, tree.root.Dir())
	cfg := tree.config(t)
	cfg.Init = systemdInit

	events, _ := scan(t, cfg, "/etc/colord", "/etc/dyn", "/var/cache", "/var/lib", "/var/log")

	// What the administrator puts in a configuration directory is still told, and so are the directories of a
	// masked unit, of a unit that no package records, of a setting outside [Service] and of one that a later empty
	// assignment drops.
	want := []string{
		"file /etc/colord/admin.conf",
		"file /etc/dyn/admin.conf",
		"dir /var/cache/old",
		"dir /var/lib/masked",
		"dir /var/lib/orphan",
		"dir /var/lib/socket",
		"dir /var/log/reset",
	}
	if !slices.Equal(events.lost, want) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"/etc/colord":          "systemd unit /usr/lib/systemd/system/colord.service:5 of x11-misc/colord-1",
		"/var/log/colord-link": "systemd unit /usr/lib/systemd/system/colord.service:11 of x11-misc/colord-1",
		"/var/cache/dyn":       "systemd unit /usr/lib/systemd/system/dyn@.service:3 of app-misc/dyn-1",
	} {
		explanation, err := scanner.Explain(t.Context(), name)
		if err != nil || explanation.Expected != want {
			t.Fatalf("Explain(%q).Expected = %q, %v; want %q", name, explanation.Expected, err, want)
		}
	}

	// systemd creates nothing under another init system, and the policy of tmpfiles.d turns them off too.
	for _, change := range []func(*lostfiles.Config){
		func(cfg *lostfiles.Config) { cfg.Init = openrcInit },
		func(cfg *lostfiles.Config) { cfg.NoTmpfiles = true },
	} {
		other := cfg
		change(&other)

		events, _ = scan(t, other, "/etc", "/var/cache")
		if !slices.Contains(events.lost, "dir /etc/colord") || !slices.Contains(events.lost, "dir /var/cache/colord") {
			t.Fatalf("lost:\n%s\nwant /etc/colord and /var/cache/colord", strings.Join(events.lost, "\n"))
		}
	}
}

// Trigger: a unit whose directory settings have the flags of systemd 257, "dir:link:ro" and "dir::ro", or go on in the
// next line after a backslash, with a comment in between: the link, and what the next lines name, read as lost.
func TestScanReadsTheFlagsAndTheContinuedLinesOfUnits(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Install(t, dir, "app-misc/unit-1", "0", "obj /usr/lib/systemd/system/unit.service 0 1")
	vdbtest.File(t, dir, "/usr/lib/systemd/system/unit.service",
		"[Service]\nStateDirectory=flag:flag-link:ro other::ro \\\n# a comment\n  third\nLogsDirectory=unit\n")

	for _, name := range []string{"/var/lib/flag/x", "/var/lib/other/x", "/var/lib/third/x", "/var/log/unit/x"} {
		vdbtest.File(t, dir, name, "")
	}

	vdbtest.Link(t, dir, "/var/lib/flag-link", "flag")

	cfg := tree.config(t)
	cfg.Init = systemdInit

	events, _ := scan(t, cfg, "/var/lib", "/var/log")
	if len(events.lost) > 0 {
		t.Errorf("lost %q; want nothing", events.lost)
	}
}

// Trigger: a service unit of a package whose last line ends in a backslash. systemd takes the setting, and the scan
// told its directory as lost.
func TestAUnitThatEndsInABackslashKeepsItsDirectory(t *testing.T) {
	t.Parallel()

	const unit = "/usr/lib/systemd/system/cut.service"

	tree := newFixture(t)
	dir := tree.root.Dir()
	vdbtest.Install(t, dir, "app-misc/cut-1", "0", "obj "+unit+" 0 1")
	vdbtest.File(t, dir, unit, "[Service]\nStateDirectory=cut \\\n")
	vdbtest.File(t, dir, "/var/lib/cut/data", "")

	cfg := tree.config(t)
	cfg.Init = systemdInit

	found, _ := scan(t, cfg)
	if slices.ContainsFunc(found.lost, func(line string) bool { return strings.Contains(line, "/var/lib/cut") }) {
		t.Errorf("the scan tells %q; want nothing of /var/lib/cut", found.lost)
	}
}
