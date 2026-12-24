package world_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
	"github.com/inode64/glus/portage/world"
)

const (
	top     = "app-misc/top"
	lib     = "dev-libs/lib"
	rdepend = "RDEPEND"
	useVar  = "USE"
	backup  = "/var/lib/portage/world.copy"
)

var errRefused = errors.New("emerge --depclean would also remove dev-libs/lib-1")

func redundantOptions(fix bool, verify func(context.Context, string) error) world.Options {
	return world.Options{Keep: nil, Leave: nil, Verify: verify, Backup: backup, Fix: fix, Redundant: true}
}

// redundantTree has top, which needs lib at run time, and both in world.
func redundantTree(t *testing.T, topVars map[string]string, extra ...string) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Installed(top+"-1", "0", topVars)
	tree.Installed(lib+"-1", "0", nil)
	tree.File(config.WorldFile, strings.Join(append([]string{top, lib}, extra...), "\n")+"\n")

	return tree
}

// redundantEntries are the entries that the review tells redundant, with a + for those it keeps.
func redundantEntries(t *testing.T, tree *portagetest.Tree, opts world.Options) []string {
	t.Helper()

	report, err := world.ReviewWith(t.Context(), tree.Root(), opts)
	if err != nil || len(report.Problems) != 0 {
		t.Fatalf("review: %+v, %v", report, err)
	}

	var entries []string

	for _, finding := range report.Findings {
		if !finding.Redundant {
			continue
		}

		if finding.Kept {
			entries = append(entries, "+"+finding.Entry)
		} else {
			entries = append(entries, finding.Entry)
		}
	}

	return entries
}

func TestRedundantEntriesAreThoseOthersNeed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		vars    map[string]string
		ebuild  map[string]string
		name    string
		profile string
		want    string
	}{
		{
			name:    "runtime dependency",
			vars:    map[string]string{rdepend: ">=" + lib + "-1"},
			ebuild:  nil,
			profile: "",
			want:    lib,
		},
		{name: "build dependency", vars: map[string]string{"BDEPEND": lib}, ebuild: nil, profile: "", want: ""},
		{
			name: "flag off", vars: map[string]string{rdepend: "ssl? ( " + lib + " )", useVar: "doc"}, ebuild: nil,
			profile: "", want: "",
		},
		{
			name: "flag on", vars: map[string]string{rdepend: "ssl? ( " + lib + " )", useVar: "ssl"}, ebuild: nil,
			profile: "", want: lib,
		},
		{
			name: "one alternative", vars: map[string]string{rdepend: "|| ( dev-libs/none " + lib + " )"}, ebuild: nil,
			profile: "", want: lib,
		},
		{
			name: "alternative without its flags", ebuild: nil, profile: "", want: lib,
			vars: map[string]string{rdepend: "|| ( doc? ( ssl? ( dev-libs/none ) ) " + lib + " )", useVar: "doc"},
		},
		{name: "ebuild adds it", vars: nil, ebuild: map[string]string{rdepend: lib}, profile: "", want: lib},
		{
			name: "ebuild drops it", vars: map[string]string{rdepend: lib}, ebuild: map[string]string{}, profile: "",
			want: "",
		},
		{name: "system", vars: nil, ebuild: nil, profile: "*" + lib + "\n", want: lib},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			tree := redundantTree(t, test.vars)
			if test.ebuild != nil {
				tree.Ebuild(portagetest.Main, top+"-1", test.ebuild)
			}

			if test.profile != "" {
				tree.File("/var/db/repos/gentoo/profiles/"+portagetest.Profile+"/packages", test.profile)
			}

			got := strings.Join(redundantEntries(t, tree, redundantOptions(false, nil)), " ")
			if got != test.want {
				t.Fatalf("redundant %q, want %q", got, test.want)
			}
		})
	}
}

func TestEntriesThatOnlyKeepEachOtherDoNotBothGo(t *testing.T) {
	t.Parallel()

	tree := redundantTree(t, map[string]string{rdepend: lib})
	tree.Installed(lib+"-1", "0", map[string]string{rdepend: top})

	got := redundantEntries(t, tree, redundantOptions(false, nil))
	if len(got) != 1 || got[0] != top {
		t.Fatalf("cycle: %v", got)
	}
}

func TestSeveralAlternativesKeepTheirEntries(t *testing.T) {
	t.Parallel()

	other := "dev-libs/other"
	// The blocker of an installed package does not rule its alternative out for Portage.
	for _, dep := range []string{other + " " + lib, "( " + other + " !dev-libs/blocked ) " + lib} {
		tree := redundantTree(t, map[string]string{rdepend: "|| ( " + dep + " )"}, other)
		tree.Installed(other+"-1", "0", nil)
		tree.Installed("dev-libs/blocked-1", "0", nil)

		got := redundantEntries(t, tree, redundantOptions(false, nil))
		if len(got) != 0 {
			t.Errorf("alternatives %s: %v", dep, got)
		}
	}
}

func TestRedundantEntriesKeptByTheOptionsOrAService(t *testing.T) {
	t.Parallel()

	tree := redundantTree(t, map[string]string{rdepend: lib})
	opts := redundantOptions(false, nil)
	opts.Keep = func(entry string) string { return map[string]string{lib: "asked"}[entry] }

	got := redundantEntries(t, tree, opts)
	if len(got) != 1 || got[0] != "+"+lib {
		t.Fatalf("kept by the options: %v", got)
	}

	const unit = "/usr/lib/systemd/system/libd.service"

	for link, file := range map[string]string{
		"/etc/runlevels/default/libd":                          "/etc/init.d/libd",
		"/etc/systemd/system/web.service.upholds/libd.service": unit,
	} {
		tree = redundantTree(t, map[string]string{rdepend: lib})
		vdbtest.Install(t, tree.Dir, lib+"-1", "0", "obj "+file+" 00000000000000000000000000000000 1")
		tree.File(file, "#!/sbin/openrc-run\n")
		vdbtest.Link(t, tree.Dir, link, file)

		got = redundantEntries(t, tree, redundantOptions(false, nil))
		if len(got) != 1 || got[0] != "+"+lib {
			t.Errorf("kept by a service with %s: %v", link, got)
		}
	}
}

func TestRedundantEntriesAreRemovedOnceEmergeAgrees(t *testing.T) {
	t.Parallel()

	tree := redundantTree(t, map[string]string{rdepend: lib}, "app-misc/uninstalled")
	before := top + "\n" + lib + "\napp-misc/uninstalled\n"

	var checked string

	report, err := world.ReviewWith(
		t.Context(),
		tree.Root(),
		redundantOptions(true, func(_ context.Context, after string) error {
			checked = after

			return nil
		}),
	)
	if err != nil || len(report.Problems) != 0 || report.Backup != backup || checked != top+"\n" {
		t.Fatalf("repair: %+v, %v, %q", report, err, checked)
	}

	for _, finding := range report.Findings {
		if finding.Removed == (finding.Entry == top) ||
			finding.Redundant && finding.Reason != "redundant: needed by "+top {
			t.Errorf("not removed: %+v", finding)
		}
	}

	assertFile(t, tree, top+"\n")

	copied, err := os.ReadFile(filepath.Join(tree.Dir, backup))
	if err != nil || string(copied) != before {
		t.Fatalf("copy: %q, %v", copied, err)
	}
}

func TestLeftEntriesStay(t *testing.T) {
	t.Parallel()

	// lib is redundant and uninstalled has no installed match: Fix removes both unless Leave tells them.
	for _, test := range []struct {
		leave string
		want  string
	}{
		{leave: lib, want: top + "\n" + lib + "\n"},
		{leave: "app-misc/uninstalled", want: top + "\napp-misc/uninstalled\n"},
		{leave: "", want: top + "\n"},
	} {
		tree := redundantTree(t, map[string]string{rdepend: lib}, "app-misc/uninstalled")
		opts := redundantOptions(true, func(context.Context, string) error { return nil })
		opts.Leave = func(finding world.Finding) bool { return finding.Entry == test.leave }

		report, err := world.ReviewWith(t.Context(), tree.Root(), opts)
		if err != nil || len(report.Problems) != 0 {
			t.Fatalf("leave %s: %+v, %v", test.leave, report, err)
		}

		for _, finding := range report.Findings {
			if finding.Entry == test.leave && (finding.Removable || finding.Removed) {
				t.Errorf("leave %s: %+v", test.leave, finding)
			}
		}

		assertFile(t, tree, test.want)
	}
}

func TestRedundantEntriesStayWhenEmergeDisagrees(t *testing.T) {
	t.Parallel()

	for problems, verify := range []func(context.Context, string) error{
		nil, func(context.Context, string) error { return errRefused },
	} {
		tree := redundantTree(t, map[string]string{rdepend: lib}, "app-misc/uninstalled")

		report, err := world.ReviewWith(t.Context(), tree.Root(), redundantOptions(true, verify))
		if err != nil || len(report.Problems) != problems || report.Backup != "" {
			t.Fatalf("refused: %+v, %v", report, err)
		}

		assertFile(t, tree, top+"\n"+lib+"\n")

		_, err = os.Stat(filepath.Join(tree.Dir, backup))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("copy made: %v", err)
		}
	}
}
