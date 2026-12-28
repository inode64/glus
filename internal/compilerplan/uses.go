package compilerplan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// toolchain is one whose users the recorded dependencies tell, whatever language the rest of the package is in.
type toolchain struct {
	name string
	// keys are the variables whose dependencies make a package a user.
	keys []string
	// packages are those that only its users name.
	packages []string
	// linked are those that a package may also name to be compiled by them: its users link their libraries too.
	linked []string
	// parts are the packages of the toolchain itself, or whole categories, which are not its users.
	parts []string
}

func toolchains() []toolchain {
	return []toolchain{
		{
			name: goFamily, keys: []string{depends, buildDepends},
			packages: []string{"dev-lang/go"}, linked: nil, parts: []string{"dev-lang/go", "dev-lang/go-bootstrap"},
		},
		// As USE=llvm and USE=clang differ in most ebuilds: Mesa is built against LLVM, which it has in DEPEND, while
		// Firefox has it in BDEPEND, with the Clang that compiles it. Some have that Clang in DEPEND, as MoarVM does.
		{
			name: llvmFamily, keys: []string{depends},
			packages: []string{"llvm-core/llvm", "sys-devel/llvm"}, linked: []string{clangPackage, oldClang},
			parts: []string{"llvm-core", "llvm-runtimes", oldClang, "sys-devel/lld", "sys-devel/llvm"},
		},
		{
			name: rustFamily, keys: []string{depends, buildDepends},
			packages: []string{"dev-lang/rust", "dev-lang/rust-bin", "virtual/rust"}, linked: nil,
			parts: []string{"dev-lang/rust", "dev-lang/rust-bin", "virtual/rust"},
		},
	}
}

// among tells whether names has the package cp, or its category.
func among(names []string, cp string) bool {
	category, _, _ := strings.Cut(cp, "/")

	return slices.Contains(names, cp) || slices.Contains(names, category)
}

// compiles tells whether family is of the compilers of C, which leave their evidence in what they build.
func compiles(family string) bool { return family == GCC || family == Clang }

// isOf tells whether a rebuild for family has to build the package. A program of Go or Rust that its recipe installs
// already built has their marks, but no compiler of this system changes it.
func (r *Record) isOf(family string) bool {
	if compiles(family) {
		return slices.Contains(r.Compilers, family)
	}

	return slices.Contains(r.Uses, family)
}

// dependencies are the recorded dependencies of pkg, by variable. Only those that building it needed have to be read.
func (r *Record) dependencies(database *vdb.DB, pkg vdb.Package) map[string]atom.Node {
	return maps.Collect(database.Dependencies(pkg, func(key string, err error) {
		if key == depends || key == buildDepends {
			r.problem(fmt.Errorf("%s: %w", key, err))
		}
	}))
}

// addUses adds the toolchains that the dependencies of pkg name. libraries is its NEEDED.ELF.2.
func (r *Record) addUses(pkg vdb.Package, dependencies map[string]atom.Node, libraries string) {
	for _, tools := range toolchains() {
		if among(tools.parts, pkg.CPV.CP()) {
			continue
		}

		for _, key := range tools.keys {
			if needs(dependencies[key], tools.packages) ||
				needs(dependencies[key], tools.linked) && linksLLVM(libraries) {
				r.Uses = append(r.Uses, tools.name)
				r.Evidence = append(r.Evidence, key+" needs "+tools.name)

				break
			}
		}
	}
}

// linksLLVM tells whether libraries, the lines "machine;file;soname;runpath;needed,needed;ABI" that Portage records,
// have a file that needs a library of LLVM or of Clang.
func linksLLVM(libraries string) bool {
	const neededField = 4

	for line := range strings.Lines(libraries) {
		fields := strings.Split(line, ";")
		if len(fields) > neededField &&
			slices.ContainsFunc(strings.Split(fields[neededField], ","), func(name string) bool {
				return strings.HasPrefix(name, "libLLVM") || strings.HasPrefix(name, "libclang")
			}) {
			return true
		}
	}

	return false
}

// needs tells whether no choice of the dependencies tree does without one of packages: "|| ( gcc clang )" does not need
// Clang, but one of several slots of Rust needs Rust.
func needs(tree atom.Node, packages []string) bool {
	needed := func(child atom.Node) bool { return needs(child, packages) }

	switch {
	case tree.Leaf != "":
		dep, err := atom.ParseDep(tree.Leaf, atom.DepOptions{Wildcards: false, Blockers: false})

		return err == nil && slices.Contains(packages, dep.CP())
	case tree.AnyOf:
		return len(tree.Children) > 0 &&
			!slices.ContainsFunc(tree.Children, func(child atom.Node) bool { return !needed(child) })
	default:
		return slices.ContainsFunc(tree.Children, needed)
	}
}
