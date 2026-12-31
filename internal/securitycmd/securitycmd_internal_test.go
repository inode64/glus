package securitycmd

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/glsa"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	rootFlag = "--root"
	keywords = "KEYWORDS"
	stable   = "amd64"
	// threeAffect is the summary of the check of system.
	threeAffect = "glus security: 3 of 5 advisories affect the system\n"
)

// advisory is a GLSA on name with the given ranges, for the architectures arch.
func advisory(id, name, arch, ranges string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<glsa id="` + id + `">
    <title>` + name + `: Multiple vulnerabilities</title>
    <affected>
        <package name="` + name + `" auto="yes" arch="` + arch + `">` + ranges + `</package>
    </affected>
</glsa>
`
}

// system has foo-1 installed, which 202601-01 fixes in foo-2 and 202601-04 in foo-3, which is not stable; bar-1,
// which 202601-02 does not fix; and baz-1, which 202601-03 does not affect, nor 202601-05, which is for ppc.
func system(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := portagetest.New(t)
	tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywords: stable})
	tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{keywords: stable})
	tree.Ebuild(portagetest.Main, "app-misc/foo-2.5", map[string]string{keywords: stable})
	tree.Ebuild(portagetest.Main, "app-misc/foo-3", map[string]string{keywords: "~amd64"})
	tree.Ebuild(portagetest.Main, "app-misc/bar-1", map[string]string{keywords: stable})
	tree.Installed("app-misc/foo-1", "0", nil)
	tree.Installed("app-misc/bar-1", "0", nil)
	tree.Installed("app-misc/baz-1", "0", nil)

	for name, content := range map[string]string{
		"202601-01": advisory("202601-01", "app-misc/foo", "*",
			`<unaffected range="ge">2</unaffected><vulnerable range="lt">2</vulnerable>`),
		"202601-02": advisory("202601-02", "app-misc/bar", "*", `<vulnerable range="le">9999</vulnerable>`),
		"202601-03": advisory("202601-03", "app-misc/baz", "*",
			`<unaffected range="ge">1</unaffected><vulnerable range="lt">1</vulnerable>`),
		"202601-04": advisory("202601-04", "app-misc/foo", "x86 amd64",
			`<unaffected range="ge">3</unaffected><vulnerable range="lt">3</vulnerable>`),
		"202601-05": advisory("202601-05", "app-misc/baz", "ppc", `<vulnerable range="lt">9</vulnerable>`),
	} {
		tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-"+name+".xml"), content)
	}

	return tree
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	status := Run(t.Context(), args, &stdout, &stderr)

	return status, stdout.String(), stderr.String()
}

func TestSecurity(t *testing.T) {
	t.Parallel()

	tree := system(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir)

	want := "202601-01: app-misc/foo-1: app-misc/foo: Multiple vulnerabilities; upgrade to app-misc/foo-2\n" +
		"202601-02: app-misc/bar-1: app-misc/bar: Multiple vulnerabilities; no version is fixed\n" +
		"202601-04: app-misc/foo-1: app-misc/foo: Multiple vulnerabilities; " +
		"no fixed version of its slot that emerge may install\n"
	if status != cli.ExitFound || stdout != want || stderr != threeAffect {
		t.Fatalf("security = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	tree.File("/var/lib/portage/glsa_injected", "202601-02\n202601-04\n")

	status, stdout, stderr = run(t, rootFlag, tree.Dir)
	if status != cli.ExitFound || !strings.HasPrefix(stdout, "202601-01: ") || strings.Count(stdout, "\n") != 1 ||
		stderr != "glus security: 1 of 5 advisories affects the system\n"+
			"glus security: 2 advisories marked as applied with glsa-check --inject: 202601-02, 202601-04\n" {
		t.Fatalf("security with injected advisories = %d, stdout %q, stderr %q", status, stdout, stderr)
	}

	tree.File("/var/lib/portage/glsa_injected", "202601-01\n202601-02\n202601-04\n")

	status, stdout, _ = run(t, rootFlag, tree.Dir)
	if status != cli.ExitOK || stdout != "" {
		t.Fatalf("security of a system that applied every advisory = %d, stdout %q", status, stdout)
	}
}

func TestSecurityTellsHowLongEachUpgradeTakesToBuild(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) app-misc/foo-1 to /\n"+
		"1700000090:  ::: completed emerge (1 of 1) app-misc/foo-1 to /\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "-t")

	want := "1m30s  202601-01: app-misc/foo-1: app-misc/foo: Multiple vulnerabilities; upgrade to app-misc/foo-2\n" +
		"       202601-02: app-misc/bar-1: app-misc/bar: Multiple vulnerabilities; no version is fixed\n" +
		"       202601-04: app-misc/foo-1: app-misc/foo: Multiple vulnerabilities; " +
		"no fixed version of its slot that emerge may install\n"
	if status != cli.ExitFound || stdout != want || stderr != threeAffect+"glus security: build time: about 1m30s\n" {
		t.Fatalf("security -t = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestSecurityAsJSON(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/var/lib/portage/glsa_injected", "202601-02\n")
	// An advisory that cannot be read, and the ebuild of qux, without metadata, that could fix qux.
	tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-202601-06.xml"), "<glsa")
	tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-202601-07.xml"), advisory("202601-07",
		"app-misc/qux", "*", `<unaffected range="ge">2</unaffected><vulnerable range="lt">2</vulnerable>`))
	tree.Installed("app-misc/qux-1", "0", nil)
	tree.Ebuild(portagetest.Main, "app-misc/qux-2", nil)

	status, stdout, stderr := run(t, rootFlag, tree.Dir, "--json")

	var got report

	err := json.Unmarshal([]byte(stdout), &got)
	if status != cli.ExitIncomplete || err != nil || stderr != "" {
		t.Fatalf("security --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	if got.Checked != 6 || len(got.Advisories) != 3 || len(got.Problems) != 2 ||
		strings.Join(got.Applied, " ") != "202601-02" || got.Advisories[2].ID != "202601-07" ||
		got.Advisories[0].Packages[0] != (packageReport{
			Package: "app-misc/foo-1", Slot: "0", Repository: portagetest.Main, Upgrade: "app-misc/foo-2", Unfixed: false,
		}) {
		t.Fatalf("security --json = %+v", got)
	}

	if !strings.Contains(stdout, `"packages":[{"package":"app-misc/foo-1","slot":"0","repository":"gentoo",`+
		`"upgrade":"app-misc/foo-2","unfixed":false}]`) {
		t.Fatalf("security --json = %s", stdout)
	}
}

func TestSecurityWithoutAdvisories(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitIncomplete || stdout != "" || !strings.HasPrefix(stderr, "glus security: read advisories: ") {
		t.Fatalf("security without advisories = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestSecurityWithoutMainRepository(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(
		"/usr/share/portage/config/repos.conf",
		"["+portagetest.Main+"]\nlocation = "+portagetest.MainLocation+"\n",
	)

	status, _, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || stderr != "glus security: no main repository holds the advisories\n" {
		t.Fatalf("security without a main repository = %d, stderr %q", status, stderr)
	}
}

func TestSecurityRefusesATreeThatIsNotMounted(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/fstab", "server:/var/db/repos /var/db/repos nfs noauto 0 0\n")

	status, stdout, stderr := run(t, rootFlag, tree.Dir)
	if status != cli.ExitUsage || stdout != "" ||
		stderr != "glus security: /var/db/repos "+fstab.ErrNotMounted.Error()+"\n" {
		t.Fatalf("security with the tree not mounted = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestSecurityUsage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		message string
		args    []string
	}{
		{args: []string{"all"}, message: "glus security: unexpected argument all\n\nusage: glus security "},
		{args: []string{"--time", "--json"}, message: "glus security: -t and --json do not go together\n"},
		{args: []string{"--bogus"}, message: "glus security: flag provided but not defined: -bogus\n"},
		{args: []string{rootFlag, t.TempDir()}, message: "glus security: "},
		{args: []string{rootFlag, "/nonexistent/glus"}, message: "glus security: "},
	} {
		status, stdout, stderr := run(t, test.args...)
		if status != cli.ExitUsage || stdout != "" || !strings.HasPrefix(stderr, test.message) {
			t.Errorf("security %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr,
				test.message)
		}
	}

	status, stdout, _ := run(t, "--help")
	if status != cli.ExitOK || !strings.HasPrefix(stdout, "usage: glus security ") {
		t.Fatalf("security --help = %d, stdout %q", status, stdout)
	}
}

func TestSecurityReportsUnreadableInjectedAndCanceledVDB(t *testing.T) {
	t.Parallel()

	t.Run("unreadable glsa_injected", func(t *testing.T) {
		t.Parallel()

		tree := system(t)
		vdbtest.Link(t, tree.Dir, injectedFile, injectedFile)

		status, _, stderr := run(t, rootFlag, tree.Dir)
		if status != cli.ExitIncomplete || !strings.Contains(stderr, injectedFile) {
			t.Fatalf("unreadable injected = %d, stderr %q; want %d", status, stderr, cli.ExitIncomplete)
		}
	})

	t.Run("canceled vdb scan exits incomplete", func(t *testing.T) {
		t.Parallel()

		tree := system(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		var stdout, stderr bytes.Buffer

		status := Run(ctx, []string{rootFlag, tree.Dir, "--no-interactive"}, &stdout, &stderr)
		if status != cli.ExitIncomplete {
			t.Fatalf("canceled security = %d, stderr %q; want %d", status, stderr.String(), cli.ExitIncomplete)
		}
	})
}

func TestSecurityHandlesStaleMetadataAndAppliedAdvisories(t *testing.T) {
	t.Parallel()

	t.Run("applied advisory skips ebuild lookup", func(t *testing.T) {
		t.Parallel()

		tree := portagetest.New(t)
		tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywords: stable})
		tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{
			keywords: stable, "_md5_": portagetest.StaleDigest,
		})
		tree.Installed("app-misc/foo-1", "0", nil)
		tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-202601-01.xml"),
			advisory("202601-01", "app-misc/foo", "*",
				`<vulnerable range="lt">2</vulnerable><unaffected range="ge">2</unaffected>`))
		tree.File(injectedFile, "202601-01\n")

		status, _, stderr := run(t, rootFlag, tree.Dir)
		if status != cli.ExitOK || strings.Contains(stderr, "metadata cache") {
			t.Fatalf("applied advisory = %d, stderr %q; want %d without metadata error", status, stderr, cli.ExitOK)
		}
	})

	t.Run("stale ebuild metadata marks check incomplete", func(t *testing.T) {
		t.Parallel()

		tree := portagetest.New(t)
		tree.Ebuild(portagetest.Main, "app-misc/foo-1", map[string]string{keywords: stable})
		tree.Ebuild(portagetest.Main, "app-misc/foo-2", map[string]string{
			keywords: stable, "_md5_": portagetest.StaleDigest,
		})
		tree.Installed("app-misc/foo-1", "0", nil)
		tree.File(path.Join(portagetest.MainLocation, glsa.Dir, "glsa-202601-01.xml"),
			advisory("202601-01", "app-misc/foo", "*",
				`<vulnerable range="lt">2</vulnerable><unaffected range="ge">2</unaffected>`))

		status, _, stderr := run(t, rootFlag, tree.Dir)
		if status != cli.ExitIncomplete || !strings.Contains(stderr, "metadata cache") {
			t.Fatalf("stale ebuild = %d, stderr %q; want %d with stale metadata problem", status, stderr,
				cli.ExitIncomplete)
		}
	})
}
