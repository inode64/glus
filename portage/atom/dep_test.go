package atom_test

import (
	"testing"

	"github.com/inode64/glus/portage/atom"
)

func match(t *testing.T, cpv, slot, repo string) atom.Match {
	t.Helper()

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		t.Fatal(err)
	}

	parsedSlot, err := atom.ParseSlot(slot)
	if err != nil {
		t.Fatal(err)
	}

	return atom.Match{CPV: parsed, Slot: parsedSlot, Repo: repo}
}

func TestDepMatches(t *testing.T) {
	t.Parallel()

	python := match(t, "dev-lang/python-3.12.4_p1-r2", "3.12/3.12", "gentoo")

	tests := []struct {
		dep  string
		want bool
	}{
		{dep: "dev-lang/python", want: true},
		{dep: "dev-lang/perl", want: false},
		{dep: ">=dev-lang/python-3.12", want: true},
		{dep: ">dev-lang/python-3.12.4_p1-r2", want: false},
		{dep: "<=dev-lang/python-3.12.4_p1-r2", want: true},
		{dep: "<dev-lang/python-3.12.4_p1-r2", want: false},
		{dep: "=dev-lang/python-3.12.4_p1-r2", want: true},
		{dep: "=dev-lang/python-3.12.4_p1", want: false},
		{dep: "~dev-lang/python-3.12.4_p1", want: true},
		{dep: "=dev-lang/python-3.12*", want: true},
		{dep: "=dev-lang/python-3.1*", want: false},
		{dep: "=dev-lang/python-3*", want: true},
		{dep: "dev-lang/python:3.12", want: true},
		{dep: "dev-lang/python:3.12/3.12=", want: true},
		{dep: "dev-lang/python:3.13", want: false},
		{dep: "dev-lang/python:*", want: true},
		{dep: "dev-lang/python:=", want: true},
		{dep: "dev-lang/python::gentoo", want: true},
		{dep: "dev-lang/python:3.12::other", want: false},
		{dep: ">=dev-lang/python-3.11:3.12[ssl,-tk(+)]", want: true},
	}
	for _, test := range tests {
		dep, err := atom.ParseDep(test.dep, atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			t.Fatalf("ParseDep(%q): %v", test.dep, err)
		}

		if got := dep.Matches(python); got != test.want {
			t.Errorf("%q matches %v: %v; want %v", test.dep, python.CPV, got, test.want)
		}
	}
}

func TestDepExtensions(t *testing.T) {
	t.Parallel()

	wild := atom.DepOptions{Wildcards: true, Blockers: true}

	dep, err := atom.ParseDep("dev-lang/*", wild)
	if err != nil || !dep.Wildcard || !dep.Matches(match(t, "dev-lang/go-1.25", "0", "gentoo")) {
		t.Fatalf("ParseDep(dev-lang/*) = %+v, %v", dep, err)
	}

	dep, err = atom.ParseDep("!!<sys-apps/portage-3", wild)
	if err != nil || !dep.Blocker || dep.CP() != "sys-apps/portage" || dep.String() != "!!<sys-apps/portage-3" {
		t.Fatalf("ParseDep(blocker) = %+v, %v", dep, err)
	}

	for _, bad := range []string{"dev-lang/*", "!dev-lang/go", "dev-lang", ">=dev-lang/go", "dev-lang/go::bad/repo", ""} {
		_, err := atom.ParseDep(bad, atom.DepOptions{Wildcards: false, Blockers: false})
		if err == nil {
			t.Errorf("ParseDep(%q) succeeded", bad)
		}
	}
}

func FuzzParseDep(f *testing.F) {
	for _, seed := range []string{"dev-lang/python", ">=a/b-1:2/3::r[x]", "=a/b-1*", "!!a/*", "~a/b-1.0"} {
		f.Add(seed)
	}

	f.Fuzz(func(_ *testing.T, text string) {
		dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: true, Blockers: true})
		if err == nil {
			dep.Matches(atom.Match{
				CPV:  atom.CPV{Category: "a", Name: "b", Version: "1", Revision: ""},
				Slot: atom.Slot{Main: "0", Sub: ""}, Repo: "",
			})
		}
	})
}
