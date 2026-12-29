package stale

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStatReadsTheCommandBetweenTheOuterParentheses holds stat to the command between the first opening and the last
// closing parenthesis of a stat, which may hold both, and to the parent and the session that follow. A stat without
// them gives nothing, and one whose session is missing or no number gives the command alone.
func TestStatReadsTheCommandBetweenTheOuterParentheses(t *testing.T) {
	t.Parallel()

	for content, want := range map[string]status{
		"300 (tmux: server (1)) S 1 300 299 0 -1\n": {name: "tmux: server (1)", parent: 1, session: 299},
		"300 (a) b) S 2 300 7 0\n":                  {name: "a) b", parent: 2, session: 7},
		"300 (cmd) S 1\n":                           {name: "cmd", parent: 0, session: 0},
		"300 (cmd) S 1 300 x\n":                     {name: "cmd", parent: 0, session: 0},
		"300 cmd S 1 300 7\n":                       {name: "", parent: 0, session: 0},
		"300 (cmd S 1 300 7\n":                      {name: "", parent: 0, session: 0},
		"300 )cmd( S 1 300 7\n":                     {name: "", parent: 0, session: 0},
	} {
		dir := t.TempDir()

		err := os.WriteFile(filepath.Join(dir, "stat"), []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		if got := stat(dir); got != want {
			t.Errorf("%q: %+v; want %+v", content, got, want)
		}
	}

	if got := stat(t.TempDir()); got != (status{name: "", parent: 0, session: 0}) {
		t.Errorf("without a stat: %+v", got)
	}
}
