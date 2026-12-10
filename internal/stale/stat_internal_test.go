package stale

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStatReadsTheCommandBetweenTheOuterParentheses holds stat to the command between the first opening and the last
// closing parenthesis of a stat, which may hold both, and to the session that follows. A stat without them gives
// nothing, and one whose session is missing or no number gives the command alone.
func TestStatReadsTheCommandBetweenTheOuterParentheses(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		content, name string
		session       int
	}{
		{content: "300 (tmux: server (1)) S 1 300 299 0 -1\n", name: "tmux: server (1)", session: 299},
		{content: "300 (a) b) S 1 300 7 0\n", name: "a) b", session: 7},
		{content: "300 (cmd) S 1\n", name: "cmd", session: 0},
		{content: "300 (cmd) S 1 300 x\n", name: "cmd", session: 0},
		{content: "300 cmd S 1 300 7\n", name: "", session: 0},
		{content: "300 (cmd S 1 300 7\n", name: "", session: 0},
		{content: "300 )cmd( S 1 300 7\n", name: "", session: 0},
	} {
		dir := t.TempDir()

		err := os.WriteFile(filepath.Join(dir, "stat"), []byte(test.content), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		name, session := stat(dir)
		if name != test.name || session != test.session {
			t.Errorf("%q: %q, %d; want %q, %d", test.content, name, session, test.name, test.session)
		}
	}

	if name, session := stat(t.TempDir()); name != "" || session != 0 {
		t.Errorf("without a stat: %q, %d", name, session)
	}
}
