package emergecmd_test

import (
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	ignoreBindings  = "--ignore-built-slot-operator-deps=y"
	buildDependency = "BDEPEND"
	runDependency   = "RDEPEND"
	consumer        = "app-misc/consumer"
	binding         = "dev-lang/go:0/1.26.1="
)

func rebuildSystem(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed(consumer+"-1", "0", map[string]string{buildDependency: binding})
	tree.Installed("dev-lang/go-1.26.1", "0/1.26.1", nil)
	tree.Ebuild(portagetest.Main, consumer+"-1", map[string]string{
		keywordsVar: stable, buildDependency: "dev-lang/go:=",
	})
	tree.Ebuild(portagetest.Main, "dev-lang/go-1.26.1", map[string]string{keywordsVar: stable, "SLOT": "0/1.26.1"})
	tree.Ebuild(portagetest.Main, "dev-lang/go-1.26.2", map[string]string{keywordsVar: stable, "SLOT": "0/1.26.2"})

	return tree
}

func TestRunReportsCompilerRebuild(t *testing.T) {
	t.Parallel()

	tree := rebuildSystem(t)
	status, stdout, stderr := run(t, rootFlag, tree.Dir, "-D", consumer)

	want := "[R ] app-misc/consumer:0 1 -> 1::gentoo\n" +
		"     rebuild: " + binding + " -> dev-lang/go-1.26.2:0/1.26.2\n" +
		"[U ] dev-lang/go:0 1.26.1 -> 1.26.2::gentoo\nTotal: 2 packages (1 upgrade, 1 rebuild)\n"
	if status != cli.ExitFound || stdout != want || stderr != "" {
		t.Errorf("run = %d\n%s%s\nwant\n%s", status, stdout, stderr, want)
	}

	status, stdout, stderr = run(t, rootFlag, tree.Dir, "-D", consumer, "--json")

	records := decode(t, stdout)
	if status != cli.ExitFound || stderr != "" || len(records) != 4 {
		t.Fatalf("JSON = %d\n%s%s", status, stdout, stderr)
	}

	pkg := records[1]

	reasons, isArray := pkg["rebuild_reasons"].([]any)
	if pkg["status"] != "R" || !isArray || len(reasons) != 1 {
		t.Errorf("package record %v", pkg)
	}

	counts, isObject := records[3]["summary"].(map[string]any)
	if !isObject || counts["rebuilds"] != 1.0 || counts["updates"] != 1.0 || counts["current"] != 0.0 {
		t.Errorf("summary %v", records[3])
	}
}

func TestRunDependencyOptions(t *testing.T) {
	t.Parallel()

	tree := rebuildSystem(t)
	for _, test := range []struct {
		want string
		args []string
		code int
	}{
		{args: []string{"--with-bdeps=n"}, want: "Total: 0 packages\n", code: cli.ExitOK},
		{args: []string{bdepsFlag, "n"}, want: "Total: 0 packages\n", code: cli.ExitOK},
		{args: []string{ignoreBindings}, want: "Total: 1 package (1 upgrade)\n", code: cli.ExitFound},
		{
			args: []string{"--ignore-built-slot-operator-deps", "y"},
			want: "Total: 1 package (1 upgrade)\n", code: cli.ExitFound,
		},
		{
			args: []string{"--with-bdeps=y", "--ignore-built-slot-operator-deps=n"},
			want: "Total: 2 packages (1 upgrade, 1 rebuild)\n", code: cli.ExitFound,
		},
	} {
		args := append([]string{rootFlag, tree.Dir, "-D", consumer}, test.args...)

		status, stdout, stderr := run(t, args...)
		if status != test.code || !strings.HasSuffix(stdout, test.want) || stderr != "" {
			t.Errorf("%v = %d\n%s%s; want %d %q", test.args, status, stdout, stderr, test.code, test.want)
		}
	}

	for _, option := range []string{"--with-bdeps=bad", "--ignore-built-slot-operator-deps=bad", "--dynamic-deps=bad"} {
		status, _, stderr := run(t, rootFlag, tree.Dir, option)
		if status != cli.ExitUsage || !strings.Contains(stderr, "expects y or n") {
			t.Errorf("%s = %d %s", option, status, stderr)
		}
	}
}

// The ebuild no longer names the library that the package recorded: emerge --deep updates it only with
// --dynamic-deps=n, of its command line or else of EMERGE_DEFAULT_OPTS, where the last one counts.
func TestRunTakesTheDynamicDepsOfEmerge(t *testing.T) {
	t.Parallel()

	const (
		recorded = "Total: 1 package (1 upgrade)\n"
		current  = "Total: 0 packages\n"
		library  = "app-misc/library"
		without  = "--dynamic-deps=n"
	)

	for _, test := range []struct{ defaults, option, want string }{
		{defaults: "", option: "", want: current},
		{defaults: "", option: without, want: recorded},
		{defaults: "--jobs=2 " + without, option: "", want: recorded},
		{defaults: "--dynamic-deps n --jobs", option: "", want: recorded},
		{defaults: without + " --dynamic-deps y", option: "", want: current},
		{defaults: without, option: "--dynamic-deps=y", want: current},
		{defaults: "--dynamic-deps", option: "", want: current},
	} {
		tree := portagetest.New(t)
		tree.File("/etc/portage/make.conf", "ACCEPT_KEYWORDS=\"amd64\"\nEMERGE_DEFAULT_OPTS=\""+test.defaults+"\"\n")
		tree.Installed(consumer+"-1", "0", map[string]string{runDependency: library})
		tree.Ebuild(portagetest.Main, consumer+"-1", map[string]string{keywordsVar: stable})
		tree.Installed(library+"-1", "0", nil)
		tree.Ebuild(portagetest.Main, library+"-2", map[string]string{keywordsVar: stable})

		args := []string{rootFlag, tree.Dir, "-D", consumer}
		if test.option != "" {
			args = append(args, test.option)
		}

		_, stdout, stderr := run(t, args...)
		if !strings.HasSuffix(stdout, test.want) || stderr != "" {
			t.Errorf("%q %q:\n%s%s; want %q", test.defaults, test.option, stdout, stderr, test.want)
		}
	}
}

func TestRunCheckAnswersForRebuildOnly(t *testing.T) {
	t.Parallel()

	tree := rebuildSystem(t)
	tree.Installed(consumer+"-1", "0", map[string]string{buildDependency: "dev-lang/go:0/1.25="})

	for _, test := range []struct {
		args []string
		code int
	}{
		{nil, cli.ExitFound},
		{[]string{checkFlag}, cli.ExitOK},
		{[]string{checkFlag, ignoreBindings}, cli.ExitFound},
	} {
		args := append([]string{rootFlag, tree.Dir, consumer}, test.args...)

		status, _, stderr := run(t, args...)
		if status != test.code || stderr != "" {
			t.Errorf("%v = %d %s; want %d", test.args, status, stderr, test.code)
		}
	}
}

func TestCompilerQueryReportsReverseRebuilds(t *testing.T) {
	t.Parallel()

	tree := rebuildSystem(t)
	for _, args := range [][]string{{"go"}, {"-v", "go"}, {"-D", "go"}} {
		status, stdout, stderr := run(t, append([]string{rootFlag, tree.Dir}, args...)...)
		if status != cli.ExitFound || stderr != "" || !strings.Contains(stdout, "[R ] "+consumer) {
			t.Errorf("%v = %d\n%s%s", args, status, stdout, stderr)
		}
	}

	for _, option := range []string{"--with-bdeps=n", ignoreBindings} {
		status, stdout, stderr := run(t, rootFlag, tree.Dir, option, "go")
		if status != cli.ExitFound || stderr != "" || strings.Contains(stdout, consumer) {
			t.Errorf("%s = %d\n%s%s", option, status, stdout, stderr)
		}
	}

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json", "go")

	records := decode(t, stdout)
	if status != cli.ExitFound || stderr != "" || len(records) != 4 || records[1]["status"] != "R" {
		t.Errorf("JSON = %d\n%s%s", status, stdout, stderr)
	}
}
