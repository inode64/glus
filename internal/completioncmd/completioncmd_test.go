package completioncmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/completioncmd"
)

const shell = "bash"

func TestRunPrintsTheScript(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	status := completioncmd.Run(t.Context(), []string{shell}, &stdout, &stderr)
	if status != cli.ExitOK || stderr.Len() != 0 ||
		!strings.HasSuffix(stdout.String(), "\ncomplete -o default -F _glus glus\n") ||
		!strings.Contains(stdout.String(), " "+completioncmd.Hidden+" ") {
		t.Fatalf("Run(bash) = %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}
}

func TestRunRefusesWhatIsNotBash(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{nil, {"tcsh"}, {shell, "zsh"}, {"--unknown"}} {
		var stdout, stderr bytes.Buffer

		status := completioncmd.Run(t.Context(), args, &stdout, &stderr)
		if status != cli.ExitUsage || stdout.Len() != 0 ||
			!strings.Contains(stderr.String(), "usage: glus completion bash") {
			t.Errorf("Run(%q) = %d, stdout %q, stderr %q", args, status, stdout.String(), stderr.String())
		}
	}
}
