package compilerplan

import (
	"bytes"
	"context"
	"debug/elf"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/revdep/revdeptest"
)

const (
	gccPackage  = "app-misc/c-example-1"
	keywordsVar = "KEYWORDS"
	contentsVar = "CONTENTS"
	stable      = "amd64"
	mixedAtom   = "=app-misc/mixed-example-1:0::gentoo"
	mixed       = "mixed"
	// strippedFile is a program without the name of its compiler.
	strippedFile = "/usr/bin/stripped"
)

//go:embed testdata/*.bz2
var environments embed.FS

func compilerTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	for name, family := range map[string]string{
		gccPackage: GCC, "app-misc/llvm-example-1": Clang,
		"app-misc/mixed-example-1": mixed, "app-misc/stripped-1": unknown,
	} {
		tree.Installed(name, "0", nil)
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})

		data, err := environments.ReadFile("testdata/" + family + ".bz2")
		if err != nil {
			t.Fatal(err)
		}

		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(data))
	}
	// The installed version must remain selected even when a newer major is visible.
	tree.Ebuild(portagetest.Main, "app-misc/c-example-2", map[string]string{keywordsVar: stable})
	tree.File(strippedFile, string(revdeptest.Bytes(elf.ELFCLASS64, "")))
	tree.File("/var/db/pkg/app-misc/stripped-1/CONTENTS", "obj /usr/bin/stripped hash 1\n")
	tree.File("/var/lib/portage/world", "app-misc/c-example\n")

	return tree
}

// gccOptions select what GCC built among the packages atoms, or among all the installed ones without atoms.
func gccOptions(atoms ...string) Options {
	return Options{
		Compilers: GCC, Packages: atoms, Exclude: nil, IncludeUnknown: false, Deep: false, WithBdeps: true,
	}
}

func TestCompilerSelectionPreservesVersionsAndUnknowns(t *testing.T) {
	t.Parallel()

	tree := compilerTree(t)
	for _, test := range []struct {
		compiler string
		want     []string
		unknown  bool
	}{
		{compiler: GCC, unknown: false, want: []string{"=" + gccPackage + ":0::gentoo", mixedAtom}},
		{compiler: Clang, unknown: false, want: []string{"=app-misc/llvm-example-1:0::gentoo", mixedAtom}},
		{compiler: GCC, unknown: true, want: []string{
			"=" + gccPackage + ":0::gentoo", mixedAtom, "=app-misc/stripped-1:0::gentoo",
		}},
	} {
		plan, err := Build(
			t.Context(),
			tree.Root(),
			Options{
				Compilers:      test.compiler,
				IncludeUnknown: test.unknown,
				Deep:           false,
				WithBdeps:      true,
				Packages:       nil,
				Exclude:        nil,
			},
		)
		if err != nil {
			t.Fatal(err)
		}

		targets, err := plan.Targets()
		if err != nil || !slices.Equal(targets, test.want) {
			t.Fatalf("targets %v, %v; want %v", targets, err, test.want)
		}

		if len(plan.Records) != 4 {
			t.Fatalf("inventory omitted unselected packages: %+v", plan)
		}
	}
}

func TestCompilerPlanRefusesUnavailableVersionsAndBinaryRecipes(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		prepare func(*portagetest.Tree)
		name    string
		cpv     string
	}{
		{name: "missing", cpv: gccPackage, prepare: func(tree *portagetest.Tree) {
			err := os.Remove(path.Join(tree.Dir, portagetest.MainLocation, "app-misc/c-example/c-example-1.ebuild"))
			if err != nil {
				t.Fatal(err)
			}
		}},
		{name: "masked", cpv: gccPackage, prepare: func(tree *portagetest.Tree) {
			tree.File("/etc/portage/package.mask", "="+gccPackage+"\n")
		}},
		{name: "binary", cpv: "app-misc/example-bin-1", prepare: func(tree *portagetest.Tree) {
			tree.Installed("app-misc/example-bin-1", "0", nil)
			tree.Ebuild(portagetest.Main, "app-misc/example-bin-1", map[string]string{keywordsVar: stable})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			tree := compilerTree(t)
			test.prepare(tree)

			plan, err := Build(
				t.Context(),
				tree.Root(),
				Options{
					Compilers:      GCC,
					IncludeUnknown: true,
					Deep:           false,
					WithBdeps:      true,
					Packages:       []string{"=" + test.cpv},
					Exclude:        nil,
				},
			)
			if err != nil {
				t.Fatal(err)
			}

			_, err = plan.Targets()
			if err == nil || plan.Records[0].Blocked == "" {
				t.Fatalf("unsafe plan: %+v, %v", plan, err)
			}
		})
	}
}

func TestCompilerPlanFiltersAndFailures(t *testing.T) {
	t.Parallel()
	tree := compilerTree(t)

	plan, err := Build(
		t.Context(),
		tree.Root(),
		Options{
			Compilers:      GCC,
			Packages:       []string{"@world"},
			Exclude:        []string{"app-misc/c-example"},
			IncludeUnknown: false, Deep: false, WithBdeps: true,
		},
	)
	if err != nil || len(plan.Records) != 0 {
		t.Fatalf("excluded plan %+v, %v", plan, err)
	}

	for _, opts := range []Options{
		{Compilers: "tcc", Packages: nil, Exclude: nil, IncludeUnknown: false, Deep: false, WithBdeps: true},
		// Whether a package uses Go is known without its C compiler.
		{Compilers: goFamily, Packages: nil, Exclude: nil, IncludeUnknown: true, Deep: false, WithBdeps: true},
		{Compilers: GCC, Packages: []string{"absent"}, Exclude: nil, IncludeUnknown: false, Deep: false, WithBdeps: true},
		{
			Compilers: GCC, Exclude: []string{"cat/pkg:bad:slot"}, Packages: nil,
			IncludeUnknown: false, Deep: false, WithBdeps: true,
		},
	} {
		_, err = Build(t.Context(), tree.Root(), opts)
		if err == nil {
			t.Fatalf("accepted %+v", opts)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = Build(ctx, tree.Root(), gccOptions())
	if !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("cancellation: %v", err)
	}

	tree.File("/var/db/pkg/"+gccPackage+"/environment.bz2", "broken")

	plan, err = Build(
		t.Context(),
		tree.Root(),
		Options{Compilers: GCC, IncludeUnknown: true, Deep: false, WithBdeps: true, Packages: nil, Exclude: nil},
	)
	if err != nil {
		t.Fatal(err)
	}

	_, err = plan.Targets()
	if err == nil {
		t.Fatal("corrupt environment accepted")
	}
}

// emerge refuses the whole command over an exclusion with a version, a repository or a set, which the inventory took.
func TestExclusionsAreToldToEmergeAsNamesAndSlots(t *testing.T) {
	t.Parallel()

	const llvmSlot = "app-misc/llvm-example:0"

	tree := compilerTree(t)
	tree.File("/etc/portage/sets/heavy", "app-misc/llvm-example\n@more\n")
	tree.File("/etc/portage/sets/more", "app-misc/mixed-example\napp-misc/absent\n")

	for _, test := range []struct {
		word     string
		excludes []string
		left     int
	}{
		{word: "app-misc/llvm-example", excludes: []string{"app-misc/llvm-example"}, left: 3},
		{word: llvmSlot, excludes: []string{llvmSlot}, left: 3},
		{word: "llvm-*", excludes: []string{"llvm-*"}, left: 3},
		{word: "app-misc/absent", excludes: []string{"app-misc/absent"}, left: 4},
		{word: "=app-misc/llvm-example-1", excludes: []string{llvmSlot}, left: 3},
		{word: "app-misc/llvm-example::gentoo", excludes: []string{llvmSlot}, left: 3},
		{word: ">app-misc/llvm-example-1", excludes: nil, left: 4},
		{word: "@heavy", excludes: []string{llvmSlot, "app-misc/mixed-example:0"}, left: 2},
	} {
		opts := gccOptions()
		opts.Exclude = []string{test.word}

		plan, err := Build(t.Context(), tree.Root(), opts)
		if err != nil {
			t.Fatal(err)
		}

		if len(plan.Records) != test.left || !slices.Equal(plan.Excludes, test.excludes) {
			t.Errorf("%s: %d packages left, exclusions %q", test.word, len(plan.Records), plan.Excludes)
		}
	}

	opts := gccOptions()
	opts.Exclude = []string{"@absent"}

	_, err := Build(t.Context(), tree.Root(), opts)
	if !errors.Is(err, config.ErrUnknownSet) {
		t.Errorf("unknown set accepted: %v", err)
	}
}

const (
	goTool   = "/usr/bin/go-tool"
	rustTool = "/usr/bin/rust-tool"
	cTool    = "/usr/bin/c-tool"
	library  = "/usr/lib/library.a"
	// vendorTool is prebuilt for the environment prebuilt.
	vendorTool = "/opt/vendor/bin/go-tool"
	goModule   = "go-module"
	cargo      = "toolchain-funcs rust cargo"
	prebuilt   = "prebuilt"
)

// toolTree is a tree with programs of Go, Rust and C, and a static library.
func toolTree(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := compilerTree(t)

	// The test itself is a program of Go.
	program, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}

	tree.File(goTool, string(program))
	tree.File(vendorTool, string(program))
	tree.File(library, "!<arch>\n")

	for file, fixture := range map[string]string{rustTool: "rust.elf", cTool: "hint-only.elf"} {
		content, readErr := objects.ReadFile("testdata/" + fixture)
		if readErr != nil {
			t.Fatal(readErr)
		}

		tree.File(file, string(content))
	}

	return tree
}

// The CC that nearly every Go and Rust recipe saves selected its packages, though a rebuild with another GCC gives the
// same programs.
func TestPackagesOfOnlyGoOrRustAreNotSelected(t *testing.T) {
	t.Parallel()

	const name = "app-misc/tool-1"

	tree := toolTree(t)

	for _, test := range []struct {
		environment, inherited, family string
		files                          []string
	}{
		{environment: GCC, inherited: goModule, family: goFamily, files: []string{goTool}},
		{environment: GCC, inherited: "", family: goFamily, files: []string{goTool}},
		{environment: "default", inherited: "", family: goFamily, files: []string{goTool}},
		{environment: GCC, inherited: goModule, family: mixed, files: []string{goTool, cTool}},
		{environment: GCC, inherited: goModule, family: mixed, files: []string{goTool, library}},
		{environment: GCC, inherited: cargo, family: rustFamily, files: []string{rustTool}},
		{environment: "default", inherited: cargo, family: rustFamily, files: []string{rustTool}},
		{environment: GCC, inherited: cargo, family: GCC, files: []string{rustTool, cTool}},
		// git and clamav: C programs that Rust is a part of.
		{environment: GCC, inherited: cargo + " meson", family: GCC, files: []string{rustTool}},
		{environment: GCC, inherited: "rust", family: GCC, files: []string{rustTool}},
		{environment: GCC, inherited: cargo, family: GCC, files: []string{cTool}},
		// dev-lang/go declares all its files prebuilt.
		{environment: prebuilt, inherited: "go-env", family: goFamily, files: []string{vendorTool}},
		{environment: prebuilt, inherited: "", family: unknown, files: []string{vendorTool}},
		{environment: GCC, inherited: goModule, family: GCC, files: nil},
	} {
		environment, err := environments.ReadFile("testdata/" + test.environment + ".bz2")
		if err != nil {
			t.Fatal(err)
		}

		entries := make([]string, 0, len(test.files))
		for _, file := range test.files {
			entries = append(entries, "obj "+file+" hash 1")
		}

		tree.Installed(name, "0", map[string]string{
			"INHERITED": test.inherited, contentsVar: strings.Join(entries, "\n"),
		})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))

		opts := gccOptions("=" + name)
		opts.IncludeUnknown = true

		plan, err := Build(t.Context(), tree.Root(), opts)
		if err != nil {
			t.Fatal(err)
		}

		record := plan.Records[0]
		alone := test.family == goFamily || test.family == rustFamily

		if record.Family != test.family || record.Selected == alone || alone && record.Unknown {
			t.Errorf("%+v: %+v", test, record)
		}
	}
}

func TestCompilerInventoryOutput(t *testing.T) {
	t.Parallel()

	plan, err := Build(
		t.Context(),
		compilerTree(t).Root(),
		gccOptions(),
	)
	if err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer

	err = plan.Write(&output, true)
	if err != nil || !json.Valid(output.Bytes()) {
		t.Fatalf("JSON: %s, %v", output.String(), err)
	}

	output.Reset()

	err = plan.Write(&output, false)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"compiler=gcc", "compiler=mixed", "compiler=unknown", "4 inspected, 2 selected, 1 indeterminate",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in %s", want, output.String())
		}
	}
}

func TestCompilerNamesDoNotInferFromGenericDriversOrLLVMBackend(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]string{
		"cc": "", "ccache": "", "gcc-ar": "", "x86_64-linux-gnu-gcc-16": GCC, "clang++-23": Clang,
	} {
		if got := commandFamily(input); got != want {
			t.Errorf("command %q: %q, want %q", input, got, want)
		}
	}

	for input, want := range map[string]string{
		"GNU C17 16.2": GCC, "clang version 23": Clang, "rustc 1.94 (LLVM 23)": rustFamily,
		"Go cmd/compile go1.27": goFamily, "LLVM 23": "",
	} {
		if got := producerFamily(input); got != want {
			t.Errorf("producer %q: %q, want %q", input, got, want)
		}
	}
}

func TestCompilerPlanIgnoresUnrelatedMissingMetadata(t *testing.T) {
	t.Parallel()

	tree := compilerTree(t)
	tree.Ebuild(portagetest.Main, "app-misc/c-example-3", nil)
	tree.Repo("overlay", "/var/db/repos/overlay", portagetest.Main)
	tree.Ebuild("overlay", gccPackage, nil)

	plan, err := Build(t.Context(), tree.Root(), gccOptions("="+gccPackage))
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + gccPackage + ":0::gentoo"}) {
		t.Fatalf("unrelated metadata blocked the installed version: %+v, %v", plan, err)
	}
}

// What an installed program uses is what its package recorded, so an ebuild neither changes the packages that --deep
// reaches nor, when it cannot be read, refuses the rebuild of all of them.
func TestCompilerPlanFollowsTheRecordedDependencies(t *testing.T) {
	t.Parallel()

	const (
		top, lib = "app-misc/top", "app-misc/lib"
		slots    = "app-misc/slots"
		rdepend  = "RDEPEND"
		md5      = "_md5_"
	)

	for name, ebuilds := range map[string]map[string]map[string]string{
		"dropped in the ebuild": {top + "-1": {keywordsVar: stable}},
		"stale version of a dependency": {
			top + "-1": {keywordsVar: stable, rdepend: lib},
			lib + "-2": {keywordsVar: stable, md5: portagetest.StaleDigest},
		},
		"stale version of a package with a missing dependency": {
			top + "-2": {keywordsVar: stable, md5: portagetest.StaleDigest},
		},
		"damaged dependencies in the ebuild": {top + "-1": {keywordsVar: stable, rdepend: "|| ( " + lib}},
		"stale version of a dependency with two slots": {
			slots + "-3": {keywordsVar: stable, "SLOT": "3", md5: portagetest.StaleDigest},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tree := portagetest.New(t)
			tree.Installed(top+"-1", "0", map[string]string{rdepend: lib + " " + slots + " app-misc/missing"})
			tree.Installed(lib+"-1", "0", nil)
			tree.Installed(slots+"-1", "1", nil)
			tree.Installed(slots+"-2", "2", nil)

			for ebuild, vars := range ebuilds {
				tree.Ebuild(portagetest.Main, ebuild, vars)
			}

			opts := gccOptions(top)
			opts.Deep = true

			plan, err := Build(t.Context(), tree.Root(), opts)
			if err != nil {
				t.Fatal(err)
			}

			_, err = plan.Targets()
			if err != nil || len(plan.Records) != 3 {
				t.Fatalf("%d packages, %v: %q; want %s, %s and one slot of %s", len(plan.Records), err, plan.Problems,
					top, lib, slots)
			}
		})
	}
}

func TestCompilerPlanStillRefusesMissingOrStaleTargetMetadata(t *testing.T) {
	t.Parallel()

	for _, stale := range []bool{false, true} {
		tree := compilerTree(t)
		if stale {
			tree.Ebuild(portagetest.Main, gccPackage, map[string]string{
				keywordsVar: stable, "_md5_": portagetest.StaleDigest,
			})
		} else {
			tree.File(portagetest.MainLocation+"/metadata/md5-cache/"+gccPackage, "")
		}

		plan, err := Build(t.Context(), tree.Root(), gccOptions("="+gccPackage))
		if err != nil {
			t.Fatal(err)
		}

		_, err = plan.Targets()
		if err == nil || plan.Records[0].Blocked == "" {
			t.Fatalf("stale=%v: unsafe plan %+v", stale, plan)
		}
	}
}

// The sources of a removed kernel left tens of thousands of these, and one was enough to refuse every rebuild.
func TestMissingFilesDoNotRefuseTheSelection(t *testing.T) {
	t.Parallel()

	tree := compilerTree(t)
	tree.File("/usr/share/now-a-file", "")
	tree.File("/var/db/pkg/"+gccPackage+"/CONTENTS",
		"obj /usr/src/removed/Makefile hash 1\nobj /usr/share/now-a-file/below hash 1\n")

	plan, err := Build(t.Context(), tree.Root(), gccOptions("="+gccPackage))
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + gccPackage + ":0::gentoo"}) {
		t.Fatalf("missing files refused the rebuild: %v, %v", targets, err)
	}

	record := plan.Records[0]
	if record.MissingFiles != 2 || !record.Unknown || !strings.Contains(record.String(), "2 recorded files missing") {
		t.Fatalf("missing files not told: %+v", record)
	}
}

func TestUnreadableFilesStillRefuseTheSelection(t *testing.T) {
	t.Parallel()

	tree := compilerTree(t)

	err := os.Symlink("loop", path.Join(tree.Dir, "loop"))
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/"+gccPackage+"/CONTENTS", "obj /loop/file hash 1\n")

	plan, err := Build(t.Context(), tree.Root(), gccOptions("="+gccPackage))
	if err != nil {
		t.Fatal(err)
	}

	_, err = plan.Targets()
	if err == nil || plan.Records[0].MissingFiles != 0 {
		t.Fatalf("unreadable file accepted: %+v, %v", plan, err)
	}
}

// The compiler of a vendor selected the package, and its -bin recipe then refused the rebuild of everything else.
func TestPrebuiltFilesAreNotCompilerEvidence(t *testing.T) {
	t.Parallel()

	const vendor = "app-misc/vendor-bin-1"

	tree := compilerTree(t)
	tree.Installed(vendor, "0", nil)
	tree.Ebuild(portagetest.Main, vendor, map[string]string{keywordsVar: stable})

	environment, err := environments.ReadFile("testdata/prebuilt.bz2")
	if err != nil {
		t.Fatal(err)
	}

	object, err := objects.ReadFile("testdata/gcc.elf")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/var/db/pkg/"+vendor+"/environment.bz2", string(environment))
	tree.File("/opt/vendor/bin/tool", string(object))
	tree.File("/usr/lib64/libvendor++.so", string(object))
	tree.File("/var/db/pkg/"+vendor+"/CONTENTS",
		"obj /opt/vendor/bin/tool hash 1\nobj /usr/lib64/libvendor++.so hash 1\n")

	opts := gccOptions("="+gccPackage, "="+vendor)

	plan, err := Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + gccPackage + ":0::gentoo"}) {
		t.Fatalf("prebuilt files taken as evidence: %v, %v", targets, err)
	}

	record := plan.Records[1]
	if record.PrebuiltFiles != 2 || record.NativeFiles != 0 || !record.Unknown ||
		!strings.Contains(record.String(), "2 prebuilt files not inspected") {
		t.Fatalf("prebuilt files not told: %+v", record)
	}

	// What the package has besides the files that it declares was built here.
	tree.File("/opt/vendor/lib/helper", string(object))
	tree.File("/var/db/pkg/"+vendor+"/CONTENTS",
		"obj /opt/vendor/bin/tool hash 1\nobj /opt/vendor/lib/helper hash 1\n")

	plan, err = Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if record = plan.Records[1]; !slices.Equal(record.Compilers, []string{GCC}) || record.Blocked == "" {
		t.Fatalf("file built from source ignored: %+v", record)
	}
}

// Most ebuilds save no CC, and Portage strips .comment and the debug information: without the default compiler the
// inventory left out nearly everything that GCC built.
func TestStrippedPackageWithoutSavedCompilerIsOfTheDefaultOne(t *testing.T) {
	t.Parallel()

	const (
		native  = "app-misc/native-1"
		scripts = "app-misc/scripts-1"
		vendor  = "app-misc/vendor-bin-1"
	)

	tree := compilerTree(t)

	environment, err := environments.ReadFile("testdata/default.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/usr/bin/script", "#!/bin/sh\n")

	for name, file := range map[string]string{
		native: strippedFile, scripts: "/usr/bin/script", vendor: strippedFile,
	} {
		tree.Installed(name, "0", nil)
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))
		tree.File("/var/db/pkg/"+name+"/CONTENTS", "obj "+file+" hash 1\n")
	}

	for _, test := range []struct {
		compiler string
		want     []string
	}{
		{compiler: GCC, want: []string{"=" + native + ":0::gentoo"}},
		{compiler: Clang, want: nil},
	} {
		plan, err := Build(t.Context(), tree.Root(), Options{
			Compilers: test.compiler, Packages: []string{"=" + native, "=" + scripts, "=" + vendor},
			Exclude: nil, IncludeUnknown: false, Deep: false, WithBdeps: true,
		})
		if err != nil {
			t.Fatal(err)
		}

		targets, err := plan.Targets()
		if err != nil || !slices.Equal(targets, test.want) {
			t.Fatalf("%s: targets %v, %v; want %v", test.compiler, targets, err, test.want)
		}

		record := plan.Records[0]
		if record.Family != GCC || !record.Unknown || !slices.Equal(record.Evidence, []string{
			"x86_64-pc-linux-gnu-gcc (default, as the saved configuration sets no compiler)",
		}) {
			t.Fatalf("default compiler not told as such: %+v", record)
		}
	}
}

// The ebuild of a runtime may choose Clang inside a phase, which only the .comment of its files tells. A program that
// Clang built names GCC there too, for the startup objects of the C library, and so tells nothing.
func TestPackageThatOnlyNamesClangIsNotOfTheDefaultCompiler(t *testing.T) {
	t.Parallel()

	const (
		runtime = "app-misc/runtime-1"
		started = "app-misc/started-1"
	)

	tree := compilerTree(t)

	environment, err := environments.ReadFile("testdata/default.bz2")
	if err != nil {
		t.Fatal(err)
	}

	for name, fixtures := range map[string][]string{
		runtime: {"clang-hint"}, started: {"clang-hint", "hint-only"},
	} {
		tree.Installed(name, "0", nil)
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))

		contents := make([]string, 0, len(fixtures))

		for _, fixture := range fixtures {
			data, readErr := objects.ReadFile("testdata/" + fixture + ".elf")
			if readErr != nil {
				t.Fatal(readErr)
			}

			tree.File("/usr/lib/"+fixture+".o", string(data))
			contents = append(contents, "obj /usr/lib/"+fixture+".o hash 1\n")
		}

		tree.File("/var/db/pkg/"+name+"/CONTENTS", strings.Join(contents, ""))
	}

	plan, err := Build(t.Context(), tree.Root(), gccOptions("="+runtime, "="+started))
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + started + ":0::gentoo"}) {
		t.Fatalf("targets %v, %v; want only the one that names GCC too", targets, err)
	}

	if record := plan.Records[0]; record.Family != unknown || !record.Unknown || len(record.Hints) == 0 {
		t.Fatalf("package of Clang not told as indeterminate: %+v", record)
	}
}

// The ebuilds of the LLVM runtimes take Clang in a local variable, of which only the text of the function tells: a
// rebuild for GCC selected them. That text is the same with USE=-clang, but then the package did not need Clang.
func TestPackageWithALocalClangIsOfClangWhenItNeededIt(t *testing.T) {
	t.Parallel()

	const (
		byClang = "app-misc/runtime-1"
		byGCC   = "app-misc/runtime-2"
		pinned  = "app-misc/runtime-3"
	)

	tree := compilerTree(t)

	environment, err := environments.ReadFile("testdata/local.bz2")
	if err != nil {
		t.Fatal(err)
	}

	for name, needs := range map[string]string{
		byClang: "dev-build/cmake llvm-core/clang",
		byGCC:   "dev-build/cmake llvm-core/clang-linker-config:23",
		pinned:  "|| ( ~llvm-core/clang-23.1.8:23[llvm_targets_AMDGPU] )",
	} {
		tree.Installed(name, name[len(name)-1:], map[string]string{buildDepends: needs})
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable, "SLOT": name[len(name)-1:]})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))
		tree.File("/var/db/pkg/"+name+"/CONTENTS", "obj /usr/bin/stripped hash 1\n")
	}

	for compiler, want := range map[string][]string{
		GCC:   {"=" + byGCC + ":2::gentoo"},
		Clang: {"=" + byClang + ":1::gentoo", "=" + pinned + ":3::gentoo"},
	} {
		opts := gccOptions("app-misc/runtime")
		opts.Compilers = compiler

		plan, buildErr := Build(t.Context(), tree.Root(), opts)
		if buildErr != nil {
			t.Fatal(buildErr)
		}

		targets, targetsErr := plan.Targets()
		if targetsErr != nil || !slices.Equal(targets, want) {
			t.Errorf("%s: targets %v, %v; want %v", compiler, targets, targetsErr, want)
		}
	}
}

// The profiles of LLVM set CC=clang, which every ebuild saves then: also those that install only data, and those of
// prebuilt programs, whose -bin recipe refused the rebuild of everything else.
func TestSavedCompilerOfAPackageWithoutNativeFilesSelectsNothing(t *testing.T) {
	t.Parallel()

	const (
		native = "app-misc/native-1"
		data   = "app-misc/data-1"
		vendor = "app-misc/vendor-bin-1"
	)

	tree := compilerTree(t)

	environment, err := environments.ReadFile("testdata/clang.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File("/usr/share/data", "data\n")

	for name, file := range map[string]string{
		native: strippedFile, data: "/usr/share/data", vendor: "/usr/share/data",
	} {
		tree.Installed(name, "0", nil)
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))
		tree.File("/var/db/pkg/"+name+"/CONTENTS", "obj "+file+" hash 1\n")
	}

	opts := gccOptions("="+native, "="+data, "="+vendor)
	opts.Compilers = Clang

	plan, err := Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + native + ":0::gentoo"}) {
		t.Fatalf("targets %v, %v; want only the package with a program", targets, err)
	}
}

// FEATURES=splitdebug leaves the debug information of each program below /usr/lib/debug. That of Go refused the
// rebuild of everything, and that of Rust had GCC rebuild its package for nothing.
func TestSplitDebugInformationIsNoProgramMore(t *testing.T) {
	t.Parallel()

	const name = "app-misc/tool-1"

	loaded := func(section *elf.Section) bool { return section.Flags&elf.SHF_ALLOC != 0 }
	tree := toolTree(t)

	environment, err := environments.ReadFile("testdata/gcc.bz2")
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct{ file, inherited, family string }{
		{file: goTool, inherited: goModule, family: goFamily},
		{file: rustTool, inherited: cargo, family: rustFamily},
		{file: cTool, inherited: "", family: GCC},
	} {
		program, readErr := os.ReadFile(path.Join(tree.Dir, test.file))
		if readErr != nil {
			t.Fatal(readErr)
		}

		debugFile := "/usr/lib/debug" + test.file + ".debug"
		tree.File(debugFile, string(withoutContent(t, program, loaded)))
		tree.Installed(name, "0", map[string]string{
			"INHERITED": test.inherited, contentsVar: "obj " + test.file + " hash 1\nobj " + debugFile + " hash 1",
		})
		tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
		tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))

		plan, buildErr := Build(t.Context(), tree.Root(), gccOptions("="+name))
		if buildErr != nil {
			t.Fatal(buildErr)
		}

		record := plan.Records[0]
		if len(plan.Problems) > 0 || record.Family != test.family || record.Selected != (test.family == GCC) {
			t.Errorf("%s: %+v", test.file, record)
		}
	}
}

// The .debug_gdb_scripts of Rust is loaded with the program: its file of debug information keeps only the header of it.
func TestDebugSectionWithoutContentIsNoProblem(t *testing.T) {
	t.Parallel()

	program, err := objects.ReadFile("testdata/gcc.elf")
	if err != nil {
		t.Fatal(err)
	}

	program = withoutContent(t, program, func(section *elf.Section) bool { return section.Name == ".debug_line" })

	var record Record
	record.readFile(bytes.NewReader(program), "/usr/lib/debug/usr/bin/tool.debug", false)

	if len(record.Problems) > 0 {
		t.Fatalf("section of debug information without content: %v", record.Problems)
	}
}

// withoutContent returns program with only the headers of the sections that match, as "objcopy --only-keep-debug"
// leaves those that a process loads.
func withoutContent(t *testing.T, program []byte, matches func(*elf.Section) bool) []byte {
	t.Helper()

	file, err := elf.NewFile(bytes.NewReader(program))
	if err != nil {
		t.Fatal(err)
	}

	const (
		tableOffset = 0x28
		headerSize  = 0x40
		typeOffset  = 4
	)

	program = slices.Clone(program)
	table := file.ByteOrder.Uint64(program[tableOffset:])

	for index, section := range file.Sections {
		if section.Type == elf.SHT_NOBITS || !matches(section) {
			continue
		}

		clear(program[section.Offset : section.Offset+section.FileSize])
		file.ByteOrder.PutUint32(program[table+uint64(index)*headerSize+typeOffset:], uint32(elf.SHT_NOBITS))
	}

	return program
}

// emerge --exclude refuses a USE dependency too, and with it the whole command.
func TestExclusionWithAUseDependencyIsToldAsItsSlot(t *testing.T) {
	t.Parallel()

	opts := gccOptions()
	opts.Exclude = []string{"app-misc/llvm-example[ssl]"}

	plan, err := Build(t.Context(), compilerTree(t).Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"app-misc/llvm-example:0"}; !slices.Equal(plan.Excludes, want) {
		t.Errorf("exclusions for emerge %q; want %q", plan.Excludes, want)
	}
}

// A record of its dependencies that cannot be read does not tell that a package uses no Rust.
func TestUnreadableDependenciesAreAProblem(t *testing.T) {
	t.Parallel()

	tree := compilerTree(t)
	// Read as a file, a directory fails as a damaged one does.
	tree.File("/var/db/pkg/app-misc/stripped-1/BDEPEND/damaged", "")

	opts := gccOptions()
	opts.Compilers = rustFamily

	plan, err := Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if len(plan.Problems) == 0 {
		t.Error("the unreadable BDEPEND of app-misc/stripped-1 is not told")
	}
}
