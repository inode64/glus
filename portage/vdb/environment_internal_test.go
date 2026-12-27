package vdb

import (
	"maps"
	"strings"
	"testing"
)

// The ebuild of a program without a configure script may write its settings from a here-document, whose lines bash
// prints as they are within the function: the CC of one was read as that of the environment.
func TestEnvironmentLeavesOutTheTextOfFunctions(t *testing.T) {
	t.Parallel()

	const saved = `declare -x CHOST="x86_64-pc-linux-gnu"
declare -- DESCRIPTION="A value with a line such as
src_unpack () 
of its own"
declare -- SLOT="0"
src_configure () 
{ 
    cat <<-EOF > "configure.local" || die
CHOST="none"
CC="$(tc-getCC)"
EOF

}`

	got := environmentValues(strings.Split(saved, "\n"), []string{"CHOST", "CC", "SLOT"})

	want := map[string]string{"CHOST": "x86_64-pc-linux-gnu", "SLOT": "0"}
	if !maps.Equal(got, want) {
		t.Errorf("environmentValues() = %q; want %q", got, want)
	}
}
