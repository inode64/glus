package atom_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
)

// reference answers with Portage itself, a line of output for each line of input: vercmp of two versions, as -1,
// 0 or 1, and whether an atom matches a package version of a slot and a repository, as 1 or 0, or "invalid".
const reference = `
import sys
from portage.dep import Atom, match_from_list
from portage.exception import InvalidAtom
from portage.versions import _pkg_str, vercmp

for line in sys.stdin:
    kind, *fields = line.rstrip("\n").split("\t")
    if kind == "vercmp":
        result = vercmp(fields[0], fields[1])
        print((result > 0) - (result < 0))
        continue
    text, cpv, slot, repo = fields
    try:
        dep = Atom(text, allow_repo=True)
    except InvalidAtom:
        print("invalid")
        continue
    print(int(bool(match_from_list(dep, [_pkg_str(cpv, slot=slot, repo=repo)]))))
`

// portage runs reference on lines, or skips the test where Python cannot import Portage, as outside Gentoo; with
// GLUS_REQUIRE_PORTAGE set, as in the CI job that runs on Gentoo, it fails instead.
func portage(t *testing.T, lines []string) []string {
	t.Helper()

	unavailable := t.Skip
	if os.Getenv("GLUS_REQUIRE_PORTAGE") != "" {
		unavailable = t.Fatal
	}

	err := exec.CommandContext(t.Context(), "python3", "-I", "-c", "import portage").Run()
	if err != nil {
		unavailable("Python cannot import Portage: ", err)
	}

	cmd := exec.CommandContext(t.Context(), "python3", "-I", "-c", reference)
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("Portage: %v: %s", err, stderr.String())
	}

	answers := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	if len(answers) != len(lines) {
		t.Fatalf("Portage answered %d lines of %d", len(answers), len(lines))
	}

	return answers
}

// corpus reads the lines of testdata/portage/name, but comments.
func corpus(t *testing.T, name string) []string {
	t.Helper()

	dir, err := os.OpenRoot("testdata/portage")
	if err != nil {
		t.Fatal(err)
	}

	content, err := dir.ReadFile(name)

	err = errors.Join(err, dir.Close())
	if err != nil {
		t.Fatal(err)
	}

	lines := []string{}

	for line := range strings.Lines(string(content)) {
		if line = strings.TrimSuffix(line, "\n"); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}

	if len(lines) == 0 {
		t.Fatalf("testdata/portage/%s is empty", name)
	}

	return lines
}

// TestCompareVersionsAsPortage compares each pair of the versions of the corpus as Portage's vercmp does.
func TestCompareVersionsAsPortage(t *testing.T) {
	t.Parallel()

	versions := corpus(t, "versions")
	lines := make([]string, 0, len(versions)*len(versions))

	for _, left := range versions {
		for _, right := range versions {
			lines = append(lines, "vercmp\t"+left+"\t"+right)
		}
	}

	for index, answer := range portage(t, lines) {
		left, right := versions[index/len(versions)], versions[index%len(versions)]
		if got := strconv.Itoa(min(max(atom.CompareVersions(left, right), -1), 1)); got != answer {
			t.Errorf("CompareVersions(%s, %s) = %s; Portage's vercmp says %s", left, right, got, answer)
		}
	}
}

// TestDepMatchesAsPortage matches each atom of the corpus against each package version of it as Portage does.
func TestDepMatchesAsPortage(t *testing.T) {
	t.Parallel()

	deps, candidates := corpus(t, "deps"), corpus(t, "candidates")
	lines := make([]string, 0, len(deps)*len(candidates))

	for _, text := range deps {
		for _, candidate := range candidates {
			lines = append(lines, "match\t"+text+"\t"+strings.ReplaceAll(candidate, " ", "\t"))
		}
	}

	answers := portage(t, lines)

	for index, line := range lines {
		fields := strings.Split(line, "\t")
		if got := glusMatches(t, fields[1], fields[2], fields[3], fields[4]); got != answers[index] {
			t.Errorf("%s matches %s:%s::%s: %s; Portage says %s", fields[1], fields[2], fields[3], fields[4], got,
				answers[index])
		}
	}
}

// glusMatches answers as reference does.
func glusMatches(t *testing.T, text, cpv, slot, repo string) string {
	t.Helper()

	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return "invalid"
	}

	parsedCPV, err := atom.ParseCPV(cpv)
	if err != nil {
		t.Fatal(err)
	}

	parsedSlot, err := atom.ParseSlot(slot)
	if err != nil {
		t.Fatal(err)
	}

	if dep.Matches(atom.Match{Slot: parsedSlot, Repo: repo, CPV: parsedCPV}) {
		return "1"
	}

	return "0"
}
