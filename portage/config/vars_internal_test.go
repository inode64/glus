package config

import (
	"errors"
	"testing"

	"github.com/inode64/glus/fsroot"
)

func FuzzParseVars(f *testing.F) {
	for _, seed := range []string{
		"A=1", "export B=\"${A} x\"", "C='q' # c", "source other.conf", "D=a\\\nb", "E=\"open", ". x\n", "F=$",
	} {
		f.Add(seed)
	}

	root, err := fsroot.New(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, text string) {
		parser := &varParser{root: root, expand: map[string]string{"A": "1"}, values: map[string]string{}, depth: 0}

		// Any text either parses or is a syntax error; it never loops, panics or reads outside the tree.
		err := parser.parse("/etc/portage/make.conf", []rune(text))
		if err != nil && !errors.Is(err, ErrSyntax) {
			t.Fatalf("parse(%q): %v", text, err)
		}
	})
}
