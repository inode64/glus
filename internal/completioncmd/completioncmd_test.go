package completioncmd_test

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/completioncmd"
	"github.com/inode64/glus/portage/vdb/vdbtest"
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

// Within quotes bash replaces all that they hold, $2, with the candidate: one of the last word alone would take the
// others off the line.
func TestCompletionWithinQuotesKeepsTheWordsBefore(t *testing.T) {
	t.Parallel()

	const quoted = "dev-lang/rust-bin app-shells/star"

	_, err := exec.LookPath(shell)
	if err != nil {
		t.Skip("bash is not installed")
	}

	var script, stderr bytes.Buffer

	completioncmd.Run(t.Context(), []string{shell}, &script, &stderr)

	call := `
offers() { echo app-shells/starship; }
COMP_LINE="glus emerge -X '` + quoted + `"
COMP_POINT=${#COMP_LINE}
_glus offers '` + quoted + `' -X
[[ ${#COMPREPLY[@]} -eq 0 ]] || printf '%s\n' "${COMPREPLY[@]}"
`

	cmd := exec.CommandContext(t.Context(), shell, "--norc", "--noprofile")
	cmd.Stdin = strings.NewReader(script.String() + call)

	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}

	for candidate := range strings.Lines(string(output)) {
		if !strings.HasPrefix(candidate, quoted) {
			t.Errorf("candidate %q; want it to begin with %q", candidate, quoted)
		}
	}
}

func TestCompleteSkipsAngleBracketPlaceholdersAndCompletesAssignedPackages(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Install(t, dir, "sys-apps/portage-3.0", "0")

	help := func(cmd string) string {
		if cmd == "" {
			return "usage:\n\nCommands:\n  update  run\n"
		}

		return "usage: glus update [options]\n\nOptions:\n" +
			"  --root DIR  root\n" +
			"  --log-dir <absolute path>  log directory\n" +
			"  --email <email>  address\n" +
			"  --exclude <EXCLUDE>  packages\n"
	}

	for _, opt := range []string{"--log-dir", "--email"} {
		var stdout bytes.Buffer

		status := completioncmd.Complete(t.Context(), help, []string{"update", opt, ""}, &stdout)
		if status != cli.ExitOK || stdout.Len() != 0 {
			t.Errorf("Complete(%s) = %d, %q; want empty", opt, status, stdout.String())
		}
	}

	var stdout bytes.Buffer

	status := completioncmd.Complete(t.Context(), help, []string{"update", "--root", dir, "--exclude=port"}, &stdout)
	if status != cli.ExitOK || !strings.Contains(stdout.String(), "--exclude=portage\n") {
		t.Fatalf("Complete(--exclude=port) = %d, %q; want --exclude=portage", status, stdout.String())
	}
}
