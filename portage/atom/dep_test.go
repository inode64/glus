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

// TestTildeMatchesTheVersionAsWritten checks "~", which takes any revision of the version written as such: Portage
// compares the text, so a version with other zeros, equal for vercmp, is another one.
func TestTildeMatchesTheVersionAsWritten(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		dep, cpv string
		want     bool
	}{
		{dep: "~app-misc/foo-1.0", cpv: "app-misc/foo-1.0-r3", want: true},
		{dep: "~app-misc/foo-1.0-r1", cpv: "app-misc/foo-1.0", want: true},
		{dep: "~app-misc/foo-1.0", cpv: "app-misc/foo-1.00", want: false},
		{dep: "~app-misc/foo-00.3-r01", cpv: "app-misc/foo-0.3", want: false},
	} {
		dep, err := atom.ParseDep(test.dep, atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			t.Fatalf("ParseDep(%q): %v", test.dep, err)
		}

		if got := dep.Matches(match(t, test.cpv, "0", "local")); got != test.want {
			t.Errorf("%q matches %s: %v; want %v", test.dep, test.cpv, got, test.want)
		}
	}
}

// TestGlobMatchesAtVersionBoundaries checks "=*" where the pattern ends in a letter or a suffix without a number:
// a revision or a later suffix starts a new part, as "._-" do in Portage's match_from_list.
func TestGlobMatchesAtVersionBoundaries(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		dep, cpv string
		want     bool
	}{
		{dep: "=dev-libs/openssl-1.1.1w*", cpv: "dev-libs/openssl-1.1.1w-r1", want: true},
		{dep: "=app-misc/foo-1.0_rc*", cpv: "app-misc/foo-1.0_rc-r1", want: true},
		{dep: "=app-misc/foo-1.0_rc*", cpv: "app-misc/foo-1.0_rc2", want: true},
		{dep: "=app-misc/foo-2.0a*", cpv: "app-misc/foo-2.0a_p1", want: true},
		{dep: "=app-misc/foo-1*", cpv: "app-misc/foo-10", want: false},
		{dep: "=app-misc/foo-1.0*", cpv: "app-misc/foo-1.01", want: false},
	} {
		dep, err := atom.ParseDep(test.dep, atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			t.Fatalf("ParseDep(%q): %v", test.dep, err)
		}

		if got := dep.Matches(match(t, test.cpv, "0", "local")); got != test.want {
			t.Errorf("%q matches %s: %v; want %v", test.dep, test.cpv, got, test.want)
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

	for _, bad := range []string{
		"dev-lang/*", "!dev-lang/go", "dev-lang", ">=dev-lang/go", "dev-lang/go::bad/repo", "", "dev-lang/go:",
		"dev-lang/go:1/", "dev-lang/go:/1", "dev-lang/go:*=", "dev-lang/go:=1", "dev-lang/go:1 2",
	} {
		_, err := atom.ParseDep(bad, atom.DepOptions{Wildcards: false, Blockers: false})
		if err == nil {
			t.Errorf("ParseDep(%q) succeeded", bad)
		}
	}
}

// liveAtom is the example of portage(5): every live ebuild.
const liveAtom = "=*/*-*9999*"

// TestWildcardsWithAVersionHoldAWord checks the wildcard atom with a version of portage(5), "=*/*-*9999*", which
// matches the versions, with their revisions, that hold the word, with literal names too.
func TestWildcardsWithAVersionHoldAWord(t *testing.T) {
	t.Parallel()

	wild := atom.DepOptions{Wildcards: true, Blockers: false}

	for _, test := range []struct {
		dep, cpv string
		want     bool
	}{
		{dep: liveAtom, cpv: "app-misc/live-9999", want: true},
		{dep: liveAtom, cpv: "app-misc/live-1.9999-r1", want: true},
		{dep: liveAtom, cpv: "app-misc/foo-1.2", want: false},
		{dep: "=app-misc/live-*9999*", cpv: "app-misc/live-9999", want: true},
		{dep: "=app-*/l*-*r1*", cpv: "app-misc/live-1.2-r1", want: true},
		{dep: "=app-*/l*-*r1*", cpv: "dev-libs/live-1.2-r1", want: false},
	} {
		dep, err := atom.ParseDep(test.dep, wild)
		if err != nil {
			t.Fatalf("ParseDep(%q): %v", test.dep, err)
		}

		if got := dep.Matches(match(t, test.cpv, "0", "")); got != test.want {
			t.Errorf("%q matches %s: %v; want %v", test.dep, test.cpv, got, test.want)
		}
	}

	for _, bad := range []string{"=*/*-**9999*", "=*/*-*9.9*"} {
		_, err := atom.ParseDep(bad, wild)
		if err == nil {
			t.Errorf("ParseDep(%q) succeeded", bad)
		}
	}

	_, err := atom.ParseDep(liveAtom, atom.DepOptions{Wildcards: false, Blockers: false})
	if err == nil {
		t.Error("ParseDep took a wildcard atom without Wildcards")
	}
}

func FuzzParseDep(f *testing.F) {
	for _, seed := range []string{
		"dev-lang/python", ">=a/b-1:2/3::r[x]", "=a/b-1*", "!!a/*", "~a/b-1.0", liveAtom,
	} {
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

func TestCPVMatchHasNoSlotOrRepository(t *testing.T) {
	t.Parallel()

	cpv, err := atom.ParseCPV("app-misc/foo-1.2-r1")
	if err != nil {
		t.Fatal(err)
	}

	for text, want := range map[string]bool{
		"=app-misc/foo-1.2-r1": true, "app-misc/foo:0": false,
		"app-misc/foo::gentoo": false, ">app-misc/foo-1.2-r1": false,
	} {
		dep, parseErr := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: false})
		if parseErr != nil {
			t.Fatal(parseErr)
		}

		if got := dep.Matches(cpv.Match()); got != want {
			t.Errorf("%s matches %s = %t; want %t", text, cpv, got, want)
		}
	}
}

// TestParseDepRefusesWhatPortageRefuses holds ParseDep to the atoms that Portage's Atom takes. The trigger is a line
// such as "dev-python/*[test]" in package.mask or package.unmask: Portage warns of an invalid atom and skips the
// line, so a glus that takes it masks, or unmasks, packages that emerge does not, and config-check says nothing.
func TestParseDepRefusesWhatPortageRefuses(t *testing.T) {
	t.Parallel()

	opts := atom.DepOptions{Wildcards: true, Blockers: true}

	for _, text := range []string{
		"dev-python/*[test]", "*/foo[-test]", "=dev-lang/python-*3*[test]", "dev-python/**",
		"dev-python/f?o*", "dev-python/f[o]o*", "dev-python/foo.b*", "app-misc/foo[a,]", "app-misc/foo[,a]",
		"app-misc/foo[a b]", "app-misc/foo[+a]", "app-misc/foo[!a]", "app-misc/foo[-a?]", "app-misc/foo[@a]",
		"app-misc/foo::x.y", "app-misc/foo::x+y",
	} {
		dep, err := atom.ParseDep(text, opts)
		if err == nil {
			t.Errorf("ParseDep(%q) = %+v; want the error of Portage", text, dep)
		}
	}

	for _, text := range []string{
		"app-misc/foo[a,-b,c?,!d?,e=,!f=,g(+),-h(-),i(+)?,!j(-)=,k@l,m+_-]", "app-misc/foo:0/1=::my-overlay[a]",
		"*/*", "dev-*/foo*:1::my_overlay", "app.x*/a+*", "=*/*-*9999*",
	} {
		_, err := atom.ParseDep(text, opts)
		if err != nil {
			t.Errorf("ParseDep(%q): %v; Portage takes it", text, err)
		}
	}
}
