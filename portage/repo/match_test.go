package repo_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/repo"
)

const mainVersion = "1::gentoo"

func TestMatchingEbuildsFiltersBeforeReadingMetadata(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Ebuild(portagetest.Main, foo+"-1", map[string]string{"SLOT": "1/2"})
	tree.Ebuild(portagetest.Main, foo+"-2", nil)
	tree.Ebuild(overlay, foo+"-1", nil)

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		query string
		want  []string
		errs  int
	}{
		{query: "=" + foo + "-1:1/2::gentoo", want: []string{mainVersion}, errs: 0},
		{query: "<" + foo + "-2::gentoo", want: []string{mainVersion}, errs: 0},
		{query: "=" + foo + "-1:1/3::gentoo", want: nil, errs: 0},
		{query: "=" + foo + "-1:2::gentoo", want: nil, errs: 0},
		{query: "=" + foo + "-1::absent", want: nil, errs: 0},
		{query: "=" + foo + "-3", want: nil, errs: 0},
		{query: "=" + foo + "-1::overlay", want: nil, errs: 1},
		{query: foo + "::gentoo", want: []string{mainVersion}, errs: 1},
		{query: foo, want: []string{mainVersion}, errs: 2},
	} {
		dep, parseErr := atom.ParseDep(test.query, atom.DepOptions{Wildcards: false, Blockers: false})
		if parseErr != nil {
			t.Fatal(parseErr)
		}

		ebuilds, errs := set.MatchingEbuilds(dep)

		got := make([]string, 0, len(ebuilds))
		for _, ebuild := range ebuilds {
			got = append(got, ebuild.CPV.VR()+"::"+ebuild.Repo.Name)
		}

		if !slices.Equal(got, test.want) || len(errs) != test.errs {
			t.Errorf("%s: %v, %v; want %v, %d errors", test.query, got, errs, test.want, test.errs)
		}

		for _, err := range errs {
			if !errors.Is(err, repo.ErrNoMetadata) {
				t.Errorf("%s: unexpected error: %v", test.query, err)
			}
		}
	}
}

func TestMatchingEbuildsPreservesRepositoryOrder(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Repo(overlay, overlayLocation, portagetest.Main)
	tree.Ebuild(overlay, foo+"-1", map[string]string{})
	tree.Ebuild(portagetest.Main, foo+"-1", map[string]string{})

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		t.Fatal(err)
	}

	dep, err := atom.ParseDep("="+foo+"-1", atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		t.Fatal(err)
	}

	ebuilds, errs := set.MatchingEbuilds(dep)
	if len(errs) != 0 || len(ebuilds) != 2 || ebuilds[0].Repo.Name != overlay ||
		ebuilds[1].Repo.Name != portagetest.Main {
		t.Fatalf("ebuilds %+v, %v; want overlay before main", ebuilds, errs)
	}

	dep.Name = "*"

	_, errs = set.MatchingEbuilds(dep)
	if len(errs) != 1 || !errors.Is(errs[0], atom.ErrInvalid) {
		t.Fatalf("wildcard package: %v; want invalid atom", errs)
	}
}

func BenchmarkEbuildMetadataSelection(b *testing.B) {
	tree := portagetest.New(b)
	for version := range 128 {
		tree.Ebuild(portagetest.Main, foo+"-"+strconv.Itoa(version+1), map[string]string{})
	}

	set, err := repo.Load(tree.Root(), nil)
	if err != nil {
		b.Fatal(err)
	}

	dep, err := atom.ParseDep("="+foo+"-1::gentoo", atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		b.Fatal(err)
	}

	for name, read := range map[string]func() ([]repo.Ebuild, []error){
		"all":      func() ([]repo.Ebuild, []error) { return set.Ebuilds(foo) },
		"matching": func() ([]repo.Ebuild, []error) { return set.MatchingEbuilds(dep) },
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, errs := read()
				if len(errs) != 0 {
					b.Fatal(errs)
				}
			}
		})
	}
}
