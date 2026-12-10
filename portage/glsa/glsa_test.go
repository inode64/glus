package glsa_test

import (
	"errors"
	"path"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/glsa"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	amd64     = "amd64"
	revision3 = "1.0-r3"
	revision4 = "1.0-r4"
)

// advisory affects foo below 2, a glob of bar, the revisions of baz-1.0 below r3 and slot 1 of qux below 1.5, on
// every architecture, and quux on ppc alone.
const advisory = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE glsa SYSTEM "http://www.gentoo.org/dtd/glsa.dtd">
<glsa id="202601-01">
    <title>Foo:
        Multiple vulnerabilities</title>
    <synopsis>Multiple vulnerabilities have been found in Foo,
        the worst of which could result in arbitrary code execution.</synopsis>
    <announced>2026-01-12</announced>
    <bug>900001</bug>
    <bug> 900002 </bug>
    <affected>
        <package name="app-misc/foo" auto="yes" arch="*">
            <unaffected range="ge">2</unaffected>
            <vulnerable range="lt">2</vulnerable>
        </package>
        <package name="app-misc/bar" auto="yes" arch="*">
            <vulnerable range="eq">7.4*</vulnerable>
        </package>
        <package name="app-misc/baz" auto="yes" arch="x86 amd64">
            <unaffected range="rge">1.0-r3</unaffected>
            <vulnerable range="rlt">1.0-r3</vulnerable>
        </package>
        <package name="app-misc/qux" auto="yes" arch="*">
            <unaffected range="ge" slot="1">1.5</unaffected>
            <unaffected range="ge" slot="2">2.0</unaffected>
            <vulnerable range="lt" slot="1">1.5</vulnerable>
        </package>
        <package name="app-misc/quux" auto="yes" arch="ppc">
            <vulnerable range="lt">9</vulnerable>
        </package>
    </affected>
</glsa>
`

func matchOf(t *testing.T, cpv, slot string) atom.Match {
	t.Helper()

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		t.Fatal(err)
	}

	return atom.Match{Slot: atom.Slot{Main: slot, Sub: ""}, Repo: portagetest.Main, CPV: parsed}
}

func parsed(t *testing.T) glsa.Advisory {
	t.Helper()

	got, err := glsa.Parse(strings.NewReader(advisory))
	if err != nil {
		t.Fatal(err)
	}

	return got
}

func TestParse(t *testing.T) {
	t.Parallel()

	got := parsed(t)
	if got.ID != "202601-01" || got.Title != "Foo: Multiple vulnerabilities" || len(got.Packages) != 5 ||
		got.Synopsis != "Multiple vulnerabilities have been found in Foo, the worst of which could result in "+
			"arbitrary code execution." || got.Announced != "2026-01-12" ||
		strings.Join(got.Bugs, " ") != "900001 900002" {
		t.Fatalf("Parse() = %+v", got)
	}

	for _, test := range []struct {
		arch  string
		entry int
		want  bool
	}{
		{entry: 0, arch: amd64, want: true},
		{entry: 0, arch: "ppc", want: true},
		{entry: 2, arch: amd64, want: true},
		{entry: 2, arch: "arm", want: false},
		{entry: 4, arch: amd64, want: false},
		{entry: 4, arch: "ppc", want: true},
	} {
		if got.Packages[test.entry].For(test.arch) != test.want {
			t.Errorf("%s For(%s) = %t", got.Packages[test.entry].Name, test.arch, !test.want)
		}
	}
}

func TestAffects(t *testing.T) {
	t.Parallel()

	packages := parsed(t).Packages

	for _, test := range []struct {
		cpv, slot      string
		entry          int
		affects, fixes bool
	}{
		{cpv: "app-misc/foo-1.9", slot: "0", entry: 0, affects: true, fixes: false},
		{cpv: "app-misc/foo-2", slot: "0", entry: 0, affects: false, fixes: true},
		{cpv: "app-misc/foo-2.1-r1", slot: "0", entry: 0, affects: false, fixes: true},
		// Another package is never affected nor fixed.
		{cpv: "app-misc/other-1", slot: "0", entry: 0, affects: false, fixes: false},
		{cpv: "app-misc/bar-7.4.33_p1-r1", slot: "0", entry: 1, affects: true, fixes: false},
		{cpv: "app-misc/bar-7.40", slot: "0", entry: 1, affects: false, fixes: false},
		// The ranges on revisions only hold the revisions of 1.0.
		{cpv: "app-misc/baz-1.0", slot: "0", entry: 2, affects: true, fixes: false},
		{cpv: "app-misc/baz-1.0-r2", slot: "0", entry: 2, affects: true, fixes: false},
		{cpv: "app-misc/baz-1.0-r3", slot: "0", entry: 2, affects: false, fixes: true},
		{cpv: "app-misc/baz-0.9", slot: "0", entry: 2, affects: false, fixes: false},
		{cpv: "app-misc/baz-1.1", slot: "0", entry: 2, affects: false, fixes: false},
		{cpv: "app-misc/qux-1.4", slot: "1", entry: 3, affects: true, fixes: false},
		{cpv: "app-misc/qux-1.4", slot: "2", entry: 3, affects: false, fixes: false},
		{cpv: "app-misc/qux-1.5", slot: "1", entry: 3, affects: false, fixes: true},
		{cpv: "app-misc/qux-2.0", slot: "2", entry: 3, affects: false, fixes: true},
	} {
		pkg, match := packages[test.entry], matchOf(t, test.cpv, test.slot)
		if pkg.Affects(match) != test.affects || pkg.Fixes(match) != test.fixes {
			t.Errorf("%s:%s: Affects() = %t, Fixes() = %t; want %t, %t", test.cpv, test.slot, pkg.Affects(match),
				pkg.Fixes(match), test.affects, test.fixes)
		}
	}

	// The comparisons of revisions other than rlt and rge.
	for _, test := range []struct {
		rangeName string
		affected  []string
	}{
		{rangeName: "rle", affected: []string{"1.0", revision3}},
		{rangeName: "rgt", affected: []string{revision4}},
		{rangeName: "rge", affected: []string{revision3, revision4}},
	} {
		text := `<glsa id="1"><affected><package name="app-misc/baz" arch="*"><vulnerable range="` + test.rangeName +
			`">1.0-r3</vulnerable></package></affected></glsa>`

		got, err := glsa.Parse(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}

		var affected []string

		for _, version := range []string{"1.0", revision3, revision4, "1.1"} {
			if got.Packages[0].Affects(matchOf(t, "app-misc/baz-"+version, "0")) {
				affected = append(affected, version)
			}
		}

		if strings.Join(affected, " ") != strings.Join(test.affected, " ") {
			t.Errorf("%s 1.0-r3 affects %q; want %q", test.rangeName, affected, test.affected)
		}
	}
}

func TestParseRejectsInvalidAdvisories(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"<glsa",
		`<glsa><title>No id</title></glsa>`,
		`<glsa id="1"><affected><package name="foo" arch="*"/></affected></glsa>`,
		`<glsa id="1"><affected><package name="app-misc/foo" arch="*"><vulnerable range="xx">1</vulnerable>` +
			`</package></affected></glsa>`,
		`<glsa id="1"><affected><package name="app-misc/foo" arch="*"><vulnerable range="req">1-r1</vulnerable>` +
			`</package></affected></glsa>`,
		`<glsa id="1"><affected><package name="app-misc/foo" arch="*"><unaffected range="ge">one</unaffected>` +
			`</package></affected></glsa>`,
		`<glsa id="1"><affected><package name="app-misc/foo" arch="*"><vulnerable range="rlt">one</vulnerable>` +
			`</package></affected></glsa>`,
	} {
		_, err := glsa.Parse(strings.NewReader(text))
		if !errors.Is(err, glsa.ErrInvalid) {
			t.Errorf("Parse(%q) error = %v; want ErrInvalid", text, err)
		}
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	dir := path.Join(portagetest.MainLocation, glsa.Dir)
	tree.File(path.Join(dir, "glsa-202601-02.xml"), `<glsa id="202601-02"><title>Bar</title></glsa>`)
	tree.File(path.Join(dir, "glsa-202601-01.xml"), advisory)
	tree.File(path.Join(dir, "glsa-202601-03.xml"), "<glsa")
	tree.File(path.Join(dir, "glsa-202601-04.xml", "glsa-202601-05.xml"), advisory)
	tree.File(path.Join(dir, "timestamp.chk"), "")

	advisories, errs := glsa.Load(tree.Root(), dir)
	if len(advisories) != 2 || advisories[0].ID != "202601-01" || advisories[1].ID != "202601-02" ||
		len(errs) != 1 || !strings.Contains(errs[0].Error(), "glsa-202601-03.xml") {
		t.Fatalf("Load() = %+v, %v", advisories, errs)
	}

	advisories, errs = glsa.Load(tree.Root(), "/nonexistent")
	if advisories != nil || len(errs) != 1 {
		t.Fatalf("Load() of a missing directory = %+v, %v", advisories, errs)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(advisory)
	f.Add(`<glsa id="1"><affected><package name="a/b" arch="*"><vulnerable range="rle">1-r1</vulnerable>` +
		`<unaffected range="eq" slot="2/3">1*</unaffected></package></affected></glsa>`)

	f.Fuzz(func(t *testing.T, text string) {
		got, err := glsa.Parse(strings.NewReader(text))
		if err != nil {
			return
		}

		if got.ID == "" {
			t.Fatalf("Parse(%q) has no ID", text)
		}

		// A parsed advisory judges any version of its packages without failing.
		for _, pkg := range got.Packages {
			for _, version := range []string{"0", "1-r1", "9999"} {
				match := matchOf(t, pkg.Name+"-"+version, "0")
				pkg.Affects(match)
				pkg.Fixes(match)
			}
		}
	})
}

func BenchmarkParse(b *testing.B) {
	b.SetBytes(int64(len(advisory)))

	for b.Loop() {
		_, err := glsa.Parse(strings.NewReader(advisory))
		if err != nil {
			b.Fatal(err)
		}
	}
}
