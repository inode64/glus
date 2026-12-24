package updatecmd

import (
	"strings"
	"testing"

	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	librariesStep = "Rebuild packages built against older libraries"
	nokogiriBuild = "--oneshot --usepkg=n --getbinpkg=n -- dev-ruby/nokogiri"
)

// withNokogiri installs Nokogiri in the tree of fix, whose check by Ruby exits with status.
func withNokogiri(t *testing.T, fix *fixture, status string) {
	t.Helper()

	vdbtest.Install(t, fix.sys.root, "dev-ruby/nokogiri-1.19.7", "0")
	fix.fake(t, "ruby")
	fix.behave(t, "ruby", "exit "+status)
}

// librariesRow is the row of steps.tsv of the step, or nil.
func librariesRow(t *testing.T, fix *fixture) []string {
	t.Helper()

	for line := range strings.Lines(fix.runFile(t, "steps.tsv")) {
		row := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(row) > 4 && strings.HasPrefix(row[4], librariesStep) {
			return row
		}
	}

	return nil
}

func TestNokogiriBuildsAgainWhenItWarns(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	withNokogiri(t, fix, "3")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	// A package that fails leaves the others to be built.
	assertContains(t, fix.runFile(t, "commands.tsv"), " --keep-going --ask=n --color n "+nokogiriBuild)

	if row := librariesRow(t, fix); len(row) == 0 || row[1] == stepSkipped {
		t.Errorf("step %q", row)
	}
}

func TestNokogiriThatDoesNotWarnStays(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	withNokogiri(t, fix, "0")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag), 0)
	assertLacks(t, fix.runFile(t, "commands.tsv"), "--usepkg=n")

	if row := librariesRow(t, fix); len(row) == 0 || row[1] != stepSkipped ||
		!strings.Contains(row[4], "No package warns that its libraries changed") {
		t.Errorf("step %q", row)
	}

	// Without Nokogiri, the run has no such step.
	none := newFixture(t, "")
	assertStatus(t, none.run(t, noSync, noSec, colorOff, quietFlag), 0)

	if row := librariesRow(t, none); row != nil {
		t.Errorf("without Nokogiri, step %q", row)
	}
}

func TestBinaryOnlyRunsDoNotBuildNokogiri(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "")
	withPackages(t, fix, true)
	withNokogiri(t, fix, "3")

	assertStatus(t, fix.run(t, noSync, noSec, colorOff, quietFlag, "--binary", onlyMode), 0)
	assertLacks(t, fix.runFile(t, "commands.tsv"), nokogiriBuild)

	if row := librariesRow(t, fix); len(row) == 0 || row[1] != stepSkipped ||
		!strings.Contains(row[4], "Binary-only policy prevents rebuilding packages from source") {
		t.Errorf("step %q", row)
	}
}
