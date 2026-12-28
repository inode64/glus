package compilerplan

import (
	"bytes"
	"embed"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
)

//go:embed testdata/*.elf
var objects embed.FS

func TestELFProducerAndCommentHaveDifferentStrength(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		family string
	}{
		{name: GCC, family: GCC},
		{name: "clang", family: Clang},
		{name: "hint-only", family: ""},
	} {
		data, err := objects.ReadFile("testdata/" + test.name + ".elf")
		if err != nil {
			t.Fatal(err)
		}

		var record Record
		record.readFile(bytes.NewReader(data), test.name, false)

		if record.NativeFiles != 1 || len(record.Problems) > 0 {
			t.Fatalf("%s: %+v", test.name, record)
		}

		if test.family == "" {
			if len(record.Compilers) != 0 || !record.Unknown || len(record.Hints) == 0 {
				t.Fatalf("comment promoted to provenance: %+v", record)
			}
		} else if !slices.Equal(record.Compilers, []string{test.family}) || record.Unknown {
			t.Fatalf("%s: %+v", test.name, record)
		}
	}
}

func TestArchivesAndOpaqueCommandsRemainIndeterminate(t *testing.T) {
	t.Parallel()

	for _, header := range []string{"!<arch>\n", "BC\xc0\xde\x00\x00\x00\x00"} {
		var record Record
		record.readFile(bytes.NewReader([]byte(header)), "archive", true)

		if record.NativeFiles != 1 || !record.Unknown {
			t.Fatalf("%q: %+v", header, record)
		}
	}

	for value, want := range map[string]string{
		"ccache /usr/bin/gcc-16": GCC,
		"echo gcc":               "", "$(gcc)": "", "cc": "", "distcc clang++": Clang,
	} {
		if got := savedCompiler(value); got != want {
			t.Errorf("%q: %q, want %q", value, got, want)
		}
	}
}

func TestPartialDebugSectionsAreNotCorruptProvenance(t *testing.T) {
	t.Parallel()

	data, err := objects.ReadFile("testdata/gcc.elf")
	if err != nil {
		t.Fatal(err)
	}

	data = bytes.ReplaceAll(data, []byte(".debug_info\x00"), []byte(".debug_none\x00"))

	var record Record
	record.readFile(bytes.NewReader(data), "partial-debug", false)

	if len(record.Problems) != 0 || !record.Unknown || len(record.Compilers) != 0 {
		t.Fatalf("partial debug: %+v", record)
	}
}

func TestGoWithUnidentifiedCgoRemainsConservative(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		cgo                 string
		configured, unknown bool
	}{
		{cgo: "0", configured: false, unknown: false},
		{cgo: "1", configured: false, unknown: true},
		{cgo: "1", configured: true, unknown: false},
		{cgo: "", configured: false, unknown: true},
	} {
		var info debug.BuildInfo

		info.GoVersion = "go1.27.5"
		if test.cgo != "" {
			info.Settings = []debug.BuildSetting{{Key: "CGO_ENABLED", Value: test.cgo}}
		}

		var record Record
		record.recordGo(&info, test.configured)

		if record.Unknown != test.unknown || !slices.Equal(record.Compilers, []string{goFamily}) {
			t.Fatalf("%+v: %+v", test, record)
		}
	}
}

// TestGoBuildInformationNamesGo reads the test binary, which Go built: its build information names Go as the
// compiler, and build information that no longer parses is a problem that leaves the provenance unknown.
func TestGoBuildInformationNamesGo(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}

	var record Record
	record.readFile(bytes.NewReader(data), "go-binary", false)

	if record.NativeFiles != 1 || !slices.Contains(record.Compilers, goFamily) || len(record.Problems) > 0 {
		t.Fatalf("Go binary: %+v", record)
	}

	// debug/buildinfo looks for this mark at the start of the .go.buildinfo section.
	data = bytes.ReplaceAll(data, []byte("\xff Go buildinf:"), []byte("\xff Go brokeninf"))

	var broken Record
	broken.readFile(bytes.NewReader(data), "broken-go-binary", false)

	if !broken.Unknown || len(broken.Problems) != 1 || !strings.Contains(broken.Problems[0], "read Go build info") {
		t.Fatalf("broken Go binary: %+v", broken)
	}
}

// TestCompressedModulesAreCompiled takes the package of a kernel module built with USE=modules-compress and the
// CC=clang of make.conf: its only compiled file does not look like one.
func TestCompressedModulesAreCompiled(t *testing.T) {
	t.Parallel()

	const (
		name   = "app-misc/module-1"
		module = "/lib/modules/7.3.0/extra/module.ko.zst"
	)

	tree := compilerTree(t)

	environment, err := environments.ReadFile("testdata/clang.bz2")
	if err != nil {
		t.Fatal(err)
	}

	tree.File(module, "\x28\xb5\x2f\xfd compressed")
	tree.Installed(name, "0", map[string]string{contentsVar: "obj " + module + " hash 1"})
	tree.Ebuild(portagetest.Main, name, map[string]string{keywordsVar: stable})
	tree.File("/var/db/pkg/"+name+"/environment.bz2", string(environment))

	opts := gccOptions("=" + name)
	opts.Compilers = Clang

	plan, err := Build(t.Context(), tree.Root(), opts)
	if err != nil {
		t.Fatal(err)
	}

	targets, err := plan.Targets()
	if err != nil || !slices.Equal(targets, []string{"=" + name + ":0::gentoo"}) {
		t.Fatalf("targets %v, %v; want the package of the module: %+v", targets, err, plan.Records)
	}
}
