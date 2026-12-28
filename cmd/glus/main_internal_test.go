package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
)

const statusCommand = "status"

var errClosed = errors.New("closed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errClosed
}

func TestRunAnswersVersionAndHelp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		arg    string
		prefix string
	}{
		{arg: versionFlag, prefix: "glus "},
		{arg: "-v", prefix: "glus "},
		{arg: helpFlag, prefix: "glus, the Gentoo Linux Utility Suite"},
		{arg: "-h", prefix: "glus, the Gentoo Linux Utility Suite"},
	}

	for _, test := range tests {
		t.Run(test.arg, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			status := run(t.Context(), distro.Gentoo, []string{test.arg}, &stdout, &stderr)
			if status != cli.ExitOK || !strings.HasPrefix(stdout.String(), test.prefix) || stderr.Len() != 0 {
				t.Fatalf("run(%q) = %d, stdout %q, stderr %q", test.arg, status, stdout.String(), stderr.String())
			}
		})
	}
}

// TestRunRejectsMaintenanceArguments checks that the options of a maintenance run need the update command.
func TestRunRejectsMaintenanceArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{nil, {"--world"}, {versionFlag, helpFlag}} {
		var stdout, stderr bytes.Buffer

		status := run(t.Context(), distro.Gentoo, args, &stdout, &stderr)
		if status != cli.ExitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), "\n  update ") {
			t.Fatalf("run(%q) = %d, stdout %q, stderr %q", args, status, stdout.String(), stderr.String())
		}
	}
}

func TestRunFailsWhenOutputCannotBeWritten(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	status := run(t.Context(), distro.Gentoo, []string{versionFlag}, failingWriter{}, &stderr)
	if status != cli.ExitIncomplete {
		t.Fatalf("run(--version) with a closed stdout = %d; want %d", status, cli.ExitIncomplete)
	}
}

func TestRunDispatchesCommands(t *testing.T) {
	t.Parallel()

	for _, command := range []string{
		"binpkg-check", "clean", "config-check", "cron2systemd", "emerge", "etc-update", "history", "logs", "lostfiles",
		"maintain", "metrics", "qcheck", "query", "rc2systemd", "security", statusCommand, "sync", "systemd2cron",
		updateCommand, "webapps", "world",
	} {
		var stdout, stderr bytes.Buffer

		// The help of update keeps the layout that glus.sh's had.
		status := run(t.Context(), distro.Gentoo, []string{command, helpFlag}, &stdout, &stderr)
		if status != cli.ExitOK || !strings.Contains(strings.ToLower(stdout.String()), "usage: glus "+command+" ") {
			t.Fatalf("run(%s --help) = %d, stdout %q, stderr %q", command, status, stdout.String(), stderr.String())
		}
	}
}

func TestCalledGlusShItRunsUpdate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ argv, want []string }{
		{[]string{"/usr/sbin/glus.sh", "--system", "--quiet"}, []string{updateCommand, "--system", "--quiet"}},
		{[]string{"glus.sh"}, []string{updateCommand}},
		{[]string{"/usr/sbin/glus", statusCommand}, []string{statusCommand}},
		{[]string{"glus"}, []string{}},
		{nil, nil},
	} {
		if got := commandLine(test.argv); !slices.Equal(got, test.want) {
			t.Errorf("commandLine(%q) = %q; want %q", test.argv, got, test.want)
		}
	}
}

func TestDebianRefusesTheCommandsOfGentoo(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"eclean", helpFlag}, {"world"}, {"clients"}} {
		var stdout, stderr bytes.Buffer

		status := run(t.Context(), distro.Debian, args, &stdout, &stderr)
		if status != cli.ExitUsage || stdout.Len() != 0 || stderr.String() != "glus "+args[0]+": only for Gentoo\n" {
			t.Errorf("run(%q) on Debian = %d, stdout %q, stderr %q", args, status, stdout.String(), stderr.String())
		}
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), distro.Debian, []string{statusCommand, helpFlag}, &stdout, &stderr)
	if status != cli.ExitOK || !strings.Contains(stdout.String(), "usage: glus status") {
		t.Fatalf("run(status --help) on Debian = %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}
}

func TestTheHelpListsTheCommandsThatRun(t *testing.T) {
	t.Parallel()

	for name := range commands() {
		if !listed(gentooUsage, name) {
			t.Errorf("the help on Gentoo does not list %s", name)
		}
	}

	for line := range strings.Lines(strings.TrimPrefix(debianUsage, usageHead)) {
		name := strings.Fields(line)[0]
		if _, found := commands()[name]; !found || !listed(gentooUsage, name) {
			t.Errorf("the help on Debian lists %s, which is no command", name)
		}
	}

	if usage(distro.Unknown) != gentooUsage || listed(debianUsage, "eclean") {
		t.Error("usage() does not follow the family")
	}
}
