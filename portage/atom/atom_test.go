package atom_test

import (
	"errors"
	"testing"

	"github.com/inode64/glus/portage/atom"
)

const category = "app-misc"

func TestParsePFSplitsAtTheVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pf, name, version, revision string
	}{
		{pf: "bash-5.2_p37", name: "bash", version: "5.2_p37", revision: ""},
		{pf: "gtk+-2.24.33-r3", name: "gtk+", version: "2.24.33", revision: "r3"},
		{pf: "font-misc-misc-1.1.3", name: "font-misc-misc", version: "1.1.3", revision: ""},
		{pf: "foo-1a_rc2_p1-r0", name: "foo", version: "1a_rc2_p1", revision: "r0"},
	}

	for _, test := range tests {
		want := atom.CPV{Category: category, Name: test.name, Version: test.version, Revision: test.revision}

		got, err := atom.ParsePF(category, test.pf)
		if err != nil || got != want {
			t.Fatalf("ParsePF(%q) = %+v, %v; want %+v", test.pf, got, err, want)
		}

		if got.PF() != test.pf || got.String() != category+"/"+test.pf || got.CP() != category+"/"+test.name {
			t.Fatalf("%+v does not round-trip to %q", got, test.pf)
		}
	}
}

func TestParseRejectsInvalidNames(t *testing.T) {
	t.Parallel()

	invalidCPVs := []string{
		"", "nocategory-1", "-cat/foo-1", "cat/foo", "cat/foo-", "cat/-foo-1", "cat/foo-1.x", "cat/foo-1-1",
	}
	for _, cpv := range invalidCPVs {
		got, err := atom.ParseCPV(cpv)
		if !errors.Is(err, atom.ErrInvalid) {
			t.Fatalf("ParseCPV(%q) = %+v, %v; want ErrInvalid", cpv, got, err)
		}
	}

	for _, cp := range []string{"cat", "cat/", "cat/foo-1", "cat/foo bar", ".cat/foo"} {
		gotCategory, gotName, err := atom.ParseCP(cp)
		if !errors.Is(err, atom.ErrInvalid) {
			t.Fatalf("ParseCP(%q) = %q, %q, %v; want ErrInvalid", cp, gotCategory, gotName, err)
		}
	}
}

func TestParseCP(t *testing.T) {
	t.Parallel()

	gotCategory, gotName, err := atom.ParseCP("dev-lang/python-exec")
	if err != nil || gotCategory != "dev-lang" || gotName != "python-exec" {
		t.Fatalf("ParseCP() = %q, %q, %v", gotCategory, gotName, err)
	}
}

func TestParseSlot(t *testing.T) {
	t.Parallel()

	slot, err := atom.ParseSlot("3.13/3.13\n")
	if err != nil || slot != (atom.Slot{Main: "3.13", Sub: "3.13"}) || slot.String() != "3.13/3.13" {
		t.Fatalf("ParseSlot() = %+v, %v", slot, err)
	}

	slot, err = atom.ParseSlot("0")
	if err != nil || slot.String() != "0" {
		t.Fatalf("ParseSlot(0) = %+v, %v", slot, err)
	}

	for _, invalid := range []string{"", "/1", "0/", "a b"} {
		_, err = atom.ParseSlot(invalid)
		if !errors.Is(err, atom.ErrInvalid) {
			t.Fatalf("ParseSlot(%q) error = %v; want ErrInvalid", invalid, err)
		}
	}
}

func TestWithoutBuildID(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"cat/foo-1.2-3": "cat/foo-1.2", "cat/bar-1.2-r1-12": "cat/bar-1.2-r1", "cat/baz-1-r1": "cat/baz-1-r1",
		"cat/zap": "cat/zap", "foo-": "foo-", "": "",
	} {
		if got := atom.WithoutBuildID(name); got != want {
			t.Errorf("WithoutBuildID(%q) = %q; want %q", name, got, want)
		}
	}
}

func FuzzParseCPV(f *testing.F) {
	for _, seed := range []string{"app-shells/bash-5.2_p37", "x11-libs/gtk+-2.24.33-r3", "cat/foo-1-1", "a/b-1"} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		cpv, err := atom.ParseCPV(input)
		if err != nil {
			return
		}

		if cpv.String() != input {
			t.Fatalf("ParseCPV(%q).String() = %q", input, cpv.String())
		}

		again, err := atom.ParseCPV(cpv.String())
		if err != nil || again != cpv {
			t.Fatalf("ParseCPV(%q) does not round-trip: %+v, %v", input, again, err)
		}
	})
}
