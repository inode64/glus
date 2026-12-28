package compilerplan

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
)

// usersTree is a tree with packages that name Go, Rust and LLVM in their dependencies in the ways that ebuilds do.
func usersTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)

	for name, metadata := range map[string]map[string]string{
		"app-misc/of-go-1":   {buildDepends: ">=dev-lang/go-1.26:="},
		"app-misc/of-rust-1": {depends: "virtual/rust"},
		// git: a program of C with parts in Rust, from any of its slots.
		"app-misc/like-git-1": {
			buildDepends: "|| ( dev-lang/rust-bin:1.98.1[llvm_slot_22] dev-lang/rust:1.98.1[llvm_slot_22] )",
		},
		"app-misc/like-mesa-1": {depends: "x11-libs/libdrm llvm? ( llvm-core/llvm:23/23.1=[abi_x86_64(-)] )", "USE": "llvm"},
		"app-misc/old-mesa-1":  {depends: "|| ( sys-devel/llvm:15 sys-devel/llvm:14 )"},
		"app-misc/no-llvm-1":   {depends: "llvm? ( llvm-core/llvm:23 ) !llvm-core/llvm:0", "USE": "X"},
		"app-misc/like-firefox-1": {
			buildDepends: "llvm-core/clang:22 llvm-core/llvm:22 dev-lang/rust", depends: "dev-libs/nss",
		},
		// MoarVM has the Clang that compiles it in DEPEND, as KDevelop has the one whose library it links.
		"app-misc/like-moarvm-1": {
			depends: "llvm-core/clang", neededVar: "X86_64;/usr/lib64/libmoar.so;libmoar.so;;libm.so.6,libc.so.6;x86_64",
		},
		"app-misc/like-kdevelop-1": {
			depends: "llvm-core/clang:23",
			neededVar: "X86_64;/usr/bin/kdevelop;;;libc.so.6;x86_64\n" +
				"X86_64;/usr/lib64/clang.so;clang.so;;libQt6Core.so.6,libclang.so.23.1;x86_64",
		},
		// A program that brings its own LLVM, as the packages of Rust that others built do.
		"app-misc/own-llvm-1": {
			neededVar: "X86_64;/opt/own/bin/own;;;libLLVM.so.23.1;x86_64",
		},
		"app-misc/either-1":           {depends: "|| ( sys-devel/gcc[openmp] llvm-core/llvm )"},
		"app-misc/runtime-only-1":     {"RDEPEND": "llvm-core/llvm dev-lang/go dev-lang/rust"},
		"app-misc/openmp-1":           {depends: "llvm-runtimes/openmp"},
		"dev-lang/go-1":               {buildDepends: "|| ( dev-lang/go dev-lang/go-bootstrap )"},
		"dev-lang/rust-1":             {buildDepends: "dev-lang/rust-bin", depends: "llvm-core/llvm:23"},
		"llvm-core/clang-1":           {depends: "llvm-core/llvm"},
		"llvm-runtimes/compiler-rt-1": {depends: "llvm-core/llvm"},
	} {
		tree.Installed(name, "0", metadata)
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
	}

	return tree
}

// usersOf builds the plan of a rebuild for compilers.
func usersOf(t *testing.T, tree *portagetest.Tree, compilers string) *Plan {
	t.Helper()

	opts := gccOptions()
	opts.Compilers = compilers

	plan, err := Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	return plan
}

func TestUsersOfAToolchainAreThoseThatBuildWithIt(t *testing.T) {
	t.Parallel()

	tree := usersTree(t)

	for compilers, want := range map[string][]string{
		goFamily:   {"app-misc/of-go"},
		rustFamily: {"app-misc/like-firefox", "app-misc/like-git", "app-misc/of-rust"},
		llvmFamily: {"app-misc/like-kdevelop", "app-misc/like-mesa", "app-misc/old-mesa", "dev-lang/rust"},
		"go llvm": {
			"app-misc/like-kdevelop", "app-misc/like-mesa", "app-misc/of-go", "app-misc/old-mesa", "dev-lang/rust",
		},
		GCC:   nil,
		Clang: nil,
	} {
		targets, err := usersOf(t, tree, compilers).Targets()
		if err != nil {
			t.Fatal(err)
		}

		atoms := make([]string, 0, len(want))
		for _, name := range want {
			atoms = append(atoms, "="+name+"-1:0::gentoo")
		}

		slices.Sort(targets)

		if !slices.Equal(targets, atoms) {
			t.Errorf("%s: targets %v; want %v", compilers, targets, atoms)
		}
	}
}

func TestUsersKeepTheirCompiler(t *testing.T) {
	t.Parallel()

	const name = "app-misc/like-git-1"

	tree := usersTree(t)

	environment, err := environments.ReadFile("testdata/" + GCC + ".bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))

	for _, compiler := range []string{GCC, rustFamily} {
		plan := usersOf(t, tree, compiler)
		record := &plan.Records[slices.IndexFunc(plan.Records, func(record Record) bool {
			return strings.Contains(record.Atom, name)
		})]

		const want = "[R] =" + name + ":0::gentoo compiler=gcc uses=rust native-files=0\n" +
			"    CC=ccache x86_64-pc-linux-gnu-gcc-16 (saved configuration)\n    CXX=g++ (saved configuration)\n" +
			"    BDEPEND needs rust"

		if got := record.String(); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", compiler, got, want)
		}
	}
}

// Some ebuilds install a program of Go or Rust that others built, which says so but does not change with a rebuild.
func TestProgramsOfOthersAreNotUsers(t *testing.T) {
	t.Parallel()

	const name = "app-misc/vendor-bin-1"

	program, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}

	tree := usersTree(t)
	tree.Installed(name, "0", map[string]string{contentsVar: "obj " + goTool + " hash 1"})
	tree.File(goTool, string(program))

	targets, err := usersOf(t, tree, goFamily).Targets()
	if err != nil || !slices.Equal(targets, []string{"=app-misc/of-go-1:0::gentoo"}) {
		t.Errorf("targets %v, %v; want only the package that builds with Go", targets, err)
	}
}

func TestUnreadableDependenciesRefuseTheSelection(t *testing.T) {
	t.Parallel()

	tree := usersTree(t)
	tree.Installed("app-misc/broken-1", "0", map[string]string{depends: "|| ( llvm-core/llvm"})

	plan := usersOf(t, tree, llvmFamily)

	_, err := plan.Targets()
	if err == nil {
		t.Fatalf("accepted a package whose dependencies are unknown: %+v", plan.Problems)
	}
}
