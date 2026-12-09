package apt_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/apt"
)

// simulate runs cmd, an apt-get -s of this host, whose package lists apt-get update fetched, and skips the test
// unless GLUS_REQUIRE_DPKG is set, as in the CI jobs that run in Debian and Ubuntu containers.
func simulate(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()

	if os.Getenv("GLUS_REQUIRE_DPKG") == "" {
		t.Skip("set GLUS_REQUIRE_DPKG to compare with the apt-get of this host")
	}

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if err != nil {
		t.Fatalf("%s: %v: %s", cmd.Args, err, stderr.String())
	}

	return stdout.String()
}

func TestSimulationAsAptGet(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		cmd     *exec.Cmd
		install string
	}{
		{exec.CommandContext(t.Context(), "apt-get", "-s", "-q", "dist-upgrade"), ""},
		{exec.CommandContext(t.Context(), "apt-get", "-s", "-q", "install", "hello"), "hello"},
		{exec.CommandContext(t.Context(), "apt-get", "-s", "-q", "autoremove"), ""},
	} {
		output := simulate(t, test.cmd)

		plan, err := apt.ReadSimulation(strings.NewReader(output))
		if err != nil {
			t.Fatalf("%s: %v", test.cmd.Args, err)
		}

		checkActions(t, test.cmd.Args, plan, output)

		if test.install != "" && !installs(plan, test.install) {
			t.Errorf("%s: no Inst %s in:\n%s", test.cmd.Args, test.install, output)
		}
	}
}

// checkActions checks that plan holds every action line of output, each one whole.
func checkActions(t *testing.T, args []string, plan apt.Plan, output string) {
	t.Helper()

	lines := 0

	for line := range strings.Lines(output) {
		kind, _, _ := strings.Cut(line, " ")
		if kind == apt.Install || kind == apt.Configure || kind == apt.Remove || kind == apt.Purge {
			lines++
		}
	}

	if len(plan.Actions) != lines {
		t.Errorf("%s: %d actions of %d lines:\n%s", args, len(plan.Actions), lines, output)
	}

	for _, action := range plan.Actions {
		if action.Name == "" || (action.Kind == apt.Install && (action.New == "" || len(action.Archives) == 0 ||
			action.Architecture == "")) {
			t.Errorf("%s: %+v is not whole", args, action)
		}
	}
}

// installs tells whether plan installs name.
func installs(plan apt.Plan, name string) bool {
	for _, action := range plan.Upgrades() {
		if action.Name == name {
			return true
		}
	}

	return false
}
