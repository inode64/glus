package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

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

			status := run(t.Context(), []string{test.arg}, &stdout, &stderr)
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

		status := run(t.Context(), args, &stdout, &stderr)
		if status != cli.ExitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), "\n  update ") {
			t.Fatalf("run(%q) = %d, stdout %q, stderr %q", args, status, stdout.String(), stderr.String())
		}
	}
}

func TestRunFailsWhenOutputCannotBeWritten(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	if status := run(t.Context(), []string{versionFlag}, failingWriter{}, &stderr); status != cli.ExitIncomplete {
		t.Fatalf("run(--version) with a closed stdout = %d; want %d", status, cli.ExitIncomplete)
	}
}

func TestRunDispatchesCommands(t *testing.T) {
	t.Parallel()

	for _, command := range []string{
		"clean", "emerge", "etc-update", "logs", "lostfiles", "maintain", "status", "sync", "update",
	} {
		var stdout, stderr bytes.Buffer

		// The help of update keeps the layout of glus.sh's.
		status := run(t.Context(), []string{command, "--help"}, &stdout, &stderr)
		if status != cli.ExitOK || !strings.Contains(strings.ToLower(stdout.String()), "usage: glus "+command+" ") {
			t.Fatalf("run(%s --help) = %d, stdout %q, stderr %q", command, status, stdout.String(), stderr.String())
		}
	}
}
