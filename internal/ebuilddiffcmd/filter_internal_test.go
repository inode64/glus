package ebuilddiffcmd

import (
	"slices"
	"testing"
)

func TestMeaningfulLeavesOutWhatNeedsNoRebuild(t *testing.T) {
	t.Parallel()

	ebuild := `# Copyright 2026
EAPI=8

PYTHON_COMPAT=( python3_{12..14} )
inherit python-r1
DESCRIPTION="A \"quoted\" description"
IUSE+=" ssl"
RDEPEND="
	ssl? ( dev-libs/openssl )
	dev-libs/a
"
ruby_add_rdepend "
	dev-ruby/b
"
X86_FIRMWARE_DEPEND="sys-firmware/seabios"
PATCHES=( "${FILESDIR}"/fix.patch )

pkg_postinst() {
	elog "Read the \" guide"
	einfo
	ewarn "careful"
	elog 'Set FOO="bar in make.conf'
	einfo "Don't forget"
	elog_extra
}
`

	want := []line{
		{text: eapi, number: 2},
		{text: "inherit python-r1", number: 5},
		{text: `PATCHES=( "${FILESDIR}"/fix.patch )`, number: 16},
		{text: "pkg_postinst() {", number: 18},
		{text: "\telog_extra", number: 24},
		{text: "}", number: 25},
	}

	got := meaningful(ebuild)
	if !slices.Equal(got, want) {
		t.Fatalf("meaningful = %+v, want %+v", got, want)
	}
}

func TestKeyword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		content, arch, want string
	}{
		{`KEYWORDS="~amd64 ~x86"`, arch, unstable},
		{`	KEYWORDS="amd64 arm64"`, "arm64", "arm64"},
		{`KEYWORDS="-amd64 x86"`, arch, "-amd64"},
		{`KEYWORDS="~amd64-linux x86"`, arch, ""},
		{`KEYWORDS="~amd64"`, "", ""},
		{"if [[ ${PV} != 9999 ]]; then\n\tKEYWORDS=\"~amd64\"\nfi", arch, unstable},
		{"KEYWORDS=\"\n\t~amd64\n\"", arch, unstable},
	}

	for _, test := range tests {
		got := keyword(test.content, test.arch)
		if got != test.want {
			t.Errorf("keyword(%q, %q) = %q, want %q", test.content, test.arch, got, test.want)
		}
	}
}
