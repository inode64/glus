package vdb

import (
	"maps"
	"slices"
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

// A variable that a phase declares local is in its function alone, on a line of its own or behind a condition, with
// others or not. The text of a variable of the environment is not of a function.
func TestLocalValuesAreThoseOfTheFunctions(t *testing.T) {
	t.Parallel()

	const saved = `declare -x CC="x86_64-pc-linux-gnu-gcc"
declare -- DESCRIPTION="A value with a line such as
    local -x CC=none;
of its own"
src_configure () 
{ 
    if use clang; then
        local -x CC=${CHOST}-clang-${LLVM_MAJOR};
    fi;
    use native || local LD=ld.lld CC="${CTARGET}-gcc";
    local CFLAGS;
    export CC=exported
}`

	names := []string{"CC", "LD"}

	got := localValues(strings.Split(saved, "\n"), names)
	if want := []string{"${CHOST}-clang-${LLVM_MAJOR}", "ld.lld", "${CTARGET}-gcc"}; !slices.Equal(got, want) {
		t.Errorf("localValues() = %q; want %q", got, want)
	}

	variables, _, _ := strings.Cut(saved, "src_configure")
	if got = localValues(strings.Split(variables, "\n"), names); got != nil {
		t.Errorf("localValues() = %q for an environment without functions; want none", got)
	}
}
