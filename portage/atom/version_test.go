package atom_test

import (
	"testing"

	"github.com/inode64/glus/portage/atom"
)

// TestCompareVersions checks cases whose expected order comes from Portage's vercmp.
// base is the version most cases compare with.
const base = "1.0"

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		a, b string
		want int
	}{
		{a: base, b: "1.0-r0", want: 0},
		{a: "1.01", b: "1.1", want: -1},
		{a: "1.010", b: "1.01", want: 0},
		{a: "1.2a", b: "1.2.0", want: -1},
		{a: "1.0_alpha", b: "1.0_beta", want: -1},
		{a: "1.0_beta", b: "1.0_pre", want: -1},
		{a: "1.0_pre", b: "1.0_rc", want: -1},
		{a: "1.0_rc", b: base, want: -1},
		{a: base, b: "1.0_p1", want: -1},
		{a: "1.0_p1", b: "1.0_p1-r1", want: -1},
		{a: "2", b: "1.99999", want: 1},
		{a: "12345678901234567890", b: "12345678901234567889", want: 1},
		{a: "1.0a", b: base, want: 1},
		{a: "1.0_rc1", b: "1.0_rc2", want: -1},
		{a: "1.0_p", b: "1.0_p0", want: 0},
		{a: "1.0.0", b: base, want: 1},
		{a: "1.0_alpha_p1", b: "1.0_alpha", want: 1},
		{a: "0.10", b: "0.9", want: 1},
		{a: "1.0-r10", b: "1.0-r9", want: 1},
		{a: "3.12.1_p2", b: "3.12.1_p10", want: -1},
		{a: "1.002", b: "1.1", want: -1},
		{a: "1.0_rc1_p2", b: "1.0_rc1", want: 1},
	}
	for _, test := range tests {
		if got := atom.CompareVersions(test.a, test.b); got != test.want {
			t.Errorf("CompareVersions(%q, %q) = %d; want %d", test.a, test.b, got, test.want)
		}

		if got := atom.CompareVersions(test.b, test.a); got != -test.want {
			t.Errorf("CompareVersions(%q, %q) = %d; want %d", test.b, test.a, got, -test.want)
		}
	}

	if atom.CompareVersions("junk", base) >= 0 || atom.ValidVersion("1.0-r") {
		t.Fatal("an invalid version does not sort first")
	}
}

func FuzzCompareVersions(f *testing.F) {
	for _, seed := range []string{base, "1.0_rc1-r2", "1.2a", "0.010_p", "junk"} {
		f.Add(seed, base)
	}

	f.Fuzz(func(t *testing.T, a, b string) {
		if atom.CompareVersions(a, b) != -atom.CompareVersions(b, a) {
			t.Fatalf("CompareVersions(%q, %q) is not antisymmetric", a, b)
		}
	})
}

// BenchmarkCompareVersions orders versions as sorting the ebuilds of a package does.
func BenchmarkCompareVersions(b *testing.B) {
	versions := []string{base, "1.0-r1", "1.0_rc1-r2", "1.3b", "1.10.3_p20240101", "2.0_beta1", "9999"}

	for b.Loop() {
		for _, left := range versions {
			for _, right := range versions {
				atom.CompareVersions(left, right)
			}
		}
	}
}
