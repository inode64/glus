package config

import (
	"errors"
	"testing"

	"github.com/inode64/glus/fsroot"
)

func FuzzParseVars(f *testing.F) {
	for _, seed := range []string{
		"A=1", "export B=\"${A} x\"", "C='q' # c", "source other.conf", "D=a\\\nb", "E=\"open", ". x\n", "F=$",
		"G=\"${A:+${A} }x\"", "H=${U-a}${A:-b}${U+c}", "I=${A#x}",
	} {
		f.Add(seed)
	}

	root, err := fsroot.New(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, text string) {
		// Any text either parses or is a syntax error, read as make.conf or as glus.conf; it never loops, panics or
		// reads outside the tree.
		for _, shell := range []bool{false, true} {
			parser := &varParser{
				root:      root,
				expand:    map[string]string{"A": "1"},
				values:    map[string]string{},
				overrides: nil,
				spans:     nil,
				refs:      nil,
				depth:     0,
				shell:     shell,
			}

			err := parser.parse("/etc/portage/make.conf", []rune(text))
			if err != nil && !errors.Is(err, ErrSyntax) {
				t.Fatalf("parse(%q), shell %v: %v", text, shell, err)
			}
		}
	})
}
