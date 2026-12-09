package updatecmd

import (
	"testing"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
)

// newDebianFixture is a fixture of a Debian system, whose glus.yml, in the directory of glus's settings there,
// holds conf.
func newDebianFixture(t *testing.T, conf string) *fixture {
	t.Helper()

	fix := newFixture(t, "")
	fix.sys.release = distro.Parse("ID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n")
	fix.write(t, "etc/glus/"+confFile, conf)

	return fix
}

func TestDebianRefusesTheOptionsOfPortage(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for _, args := range [][]string{
		{"--world"}, {"-Sb", onlyMode}, {"--exclude=sys-kernel/*"}, {"--rebuild", "dev-ruby"},
	} {
		got := fix.run(t, args...)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, " is only for Gentoo")
	}
}

func TestDebianIgnoresTheSettingsOfGentoo(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "mount: false\nbinary: "+onlyMode+"\nclients: a b\nsync: false\n"+
		"hooks:\n  before_clients: /bin/true\n  before_sync: /bin/true\nhealthchecks:\n  webapps: "+pingURL+"\n"+
		"environment:\n  EMERGE_OPTS: -v\n")

	got := fix.run(t, "--help")
	assertStatus(t, got, cli.ExitOK)

	for _, name := range []string{
		"binary", "before_clients of the hooks", "clients", "EMERGE_OPTS of the environment", "mount",
		"webapps of the healthchecks",
	} {
		assertContains(t, got.stderr, "etc/glus/glus.yml: "+name+" is only for Gentoo, and is ignored")
	}

	assertLacks(t, got.stderr, "sync is only", "before_sync of the hooks")
	assertContains(t, got.stdout, "APT OPTIONS:", "(default: false)", `GLUS_BEFORE_SYNC: "/bin/true"`)
	assertLacks(t, got.stdout, "--world", "GLUS_BEFORE_CLIENTS", "PORTAGE_TMPDIR")
}

func TestDebianDescribesTheCommandsOfApt(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for command, about := range map[string]string{
		syncCommand: "Update apt's package lists", cleanCommand: "keeping their configuration files",
		maintainCommand: "configure what dpkg left",
	} {
		fix.command = command

		got := fix.run(t, "--help")
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, got.stdout, about)
		assertLacks(t, got.stdout, "--mount", "--binary", "Portage")
	}
}
