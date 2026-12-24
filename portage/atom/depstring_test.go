package atom_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
)

func TestParseDepStringReduces(t *testing.T) {
	t.Parallel()

	const spec = "a/b || ( c/d ( e/f g/h ) ) ssl? ( dev-libs/openssl ) !ssl? ( dev-libs/libressl ) " +
		"x? ( y? ( z/z ) )"

	tests := []struct {
		name string
		want string
		use  []string
	}{
		{name: "no flags", use: nil, want: "a/b c/d e/f g/h dev-libs/libressl"},
		{name: "ssl", use: []string{"ssl"}, want: "a/b c/d e/f g/h dev-libs/openssl"},
		{name: "nested", use: []string{"x", "y"}, want: "a/b c/d e/f g/h dev-libs/libressl z/z"},
		{name: "outer only", use: []string{"y"}, want: "a/b c/d e/f g/h dev-libs/libressl"},
	}
	for _, test := range tests {
		tree, err := atom.ParseDepString(spec)
		if err != nil {
			t.Fatal(err)
		}

		reduced := tree.Reduce(func(flag string) bool { return slices.Contains(test.use, flag) })
		if got := strings.Join(reduced.Leaves(), " "); got != test.want {
			t.Errorf("%s: leaves %q; want %q", test.name, got, test.want)
		}
	}
}

func TestParseDepStringGroups(t *testing.T) {
	t.Parallel()

	tree, err := atom.ParseDepString("|| ( a/a ( b/b c/c ) )")
	if err != nil {
		t.Fatal(err)
	}

	if len(tree.Children) != 1 || !tree.Children[0].AnyOf || len(tree.Children[0].Children) != 2 {
		t.Fatalf("tree = %+v; want one any-of group of two members", tree)
	}

	if inner := tree.Children[0].Children[1]; inner.AnyOf || inner.Flag != "" || len(inner.Children) != 2 {
		t.Errorf("inner group = %+v; want an all-of group of two", inner)
	}

	empty, err := atom.ParseDepString("  ")
	if err != nil || len(empty.Children) != 0 {
		t.Errorf("ParseDepString(blank) = %+v, %v; want an empty group", empty, err)
	}
}

func TestReduceDropsTheGroupsLeftEmpty(t *testing.T) {
	t.Parallel()

	// As the use_reduce of Portage does. An any-of group left without alternatives stays: from EAPI 7 on, none
	// satisfies it.
	for spec, want := range map[string]int{
		"|| ( x? ( y? ( a/a ) ) b/b )":        1,
		"|| ( ( y? ( a/a ) ) b/b )":           1,
		"|| ( x? ( ( y? ( a/a ) ) ) b/b )":    1,
		"|| ( x? ( a/a y? ( c/c ) ) b/b )":    2,
		"|| ( x? ( || ( y? ( a/a ) ) ) b/b )": 2,
	} {
		tree, err := atom.ParseDepString(spec)
		if err != nil {
			t.Fatal(err)
		}

		reduced := tree.Reduce(func(flag string) bool { return flag == "x" })
		if len(reduced.Children) != 1 || len(reduced.Children[0].Children) != want {
			t.Errorf("%s reduces to %+v; want %d alternatives", spec, reduced, want)
		}
	}
}

func TestParseDepStringRejects(t *testing.T) {
	t.Parallel()

	for _, spec := range []string{"a/b )", "( a/b", "|| a/b", "ssl?", "flag? a/b", "|| ( a/b"} {
		_, err := atom.ParseDepString(spec)
		if !errors.Is(err, atom.ErrInvalid) {
			t.Errorf("ParseDepString(%q) error = %v; want ErrInvalid", spec, err)
		}
	}
}

func FuzzParseDepString(f *testing.F) {
	for _, seed := range []string{"a/b", "|| ( a b )", "x? ( a ) !y? ( b )", "( ( ) )", ")"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, spec string) {
		tree, err := atom.ParseDepString(spec)
		if err != nil {
			return
		}

		// Every leaf is a word of the specification, and reducing only drops leaves.
		all := tree.Leaves()
		checkSubset(t, spec, all, strings.Fields(spec))

		for _, enabled := range []bool{false, true} {
			checkSubset(t, spec, tree.Reduce(func(string) bool { return enabled }).Leaves(), all)
		}
	})
}

func checkSubset(t *testing.T, spec string, leaves, words []string) {
	t.Helper()

	for _, leaf := range leaves {
		if !slices.Contains(words, leaf) {
			t.Fatalf("%q: leaf %q is not among %q", spec, leaf, words)
		}
	}
}
