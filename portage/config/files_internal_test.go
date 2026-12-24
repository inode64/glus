package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
)

// TestEntriesApplyFromTheLeastSpecific holds the order to the one Portage's ordered_by_atom_specificity gives for
// app-misc/foo-1.0:0::gentoo and these lines: equals keep the first written for last, those with wildcards next to the
// others of the same package name, and between ">=" atoms the version closer to the package's comes later.
func TestEntriesApplyFromTheLeastSpecific(t *testing.T) {
	t.Parallel()

	texts := []string{
		"app-misc/* W", "app-misc/foo CP1", ">=app-misc/foo-1 GE1", "app-misc/foo:0 SLOT", "*/* ALL",
		"=app-misc/foo-1.0 EQ", ">=app-misc/foo-0.5 GE05", "app-misc/foo::gentoo CPREPO", "~app-misc/foo-1.0 TILDE",
		"=app-misc/foo-1* GLOB", "app-misc/f* W2", "app-misc/foo CP2", "app-misc/*::gentoo W3",
	}

	lines := make([]line, 0, len(texts))
	for _, text := range texts {
		lines = append(lines, line{text: text, source: "package.license", number: 0})
	}

	index := newIndex(lines, true, syntax{whole: false, noUse: false, build: false}, func(bad line, err error) {
		t.Errorf("%s: %v", bad.text, err)
	})

	cpv, err := atom.ParseCPV("app-misc/foo-1.0")
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, found := range index.bySpecificity(atom.Match{CPV: cpv, Slot: atom.Slot{Main: "0", Sub: ""}, Repo: "gentoo"}) {
		got = append(got, found.values...)
	}

	// The two lines of app-misc/foo make one atom, as Portage's grabdict joins them, in the order they are written.
	want := []string{"W2", "ALL", "W3", "W", "CPREPO", "CP1", "CP2", "GE05", "GE1", "SLOT", "GLOB", "TILDE", "EQ"}
	if !slices.Equal(got, want) {
		t.Errorf("order %s; want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}
