package querycmd

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	fooName    = "foo"
	gentooRepo = "gentoo"
	objectType = "obj"
	missingZsh = "glus query: no installed package matches zsh\n"
)

func TestList(t *testing.T) {
	t.Parallel()

	dir := system(t)
	vdbtest.File(t, dir, pkgdir+"dev-lang/foo-2/repository", "test-overlay\n")

	const (
		bashLine = bashCPV + ":0::gentoo\n"
		fooOne   = "dev-lang/foo-1:1::gentoo\n"
		fooTwo   = "dev-lang/foo-2:2::test-overlay\n"
	)

	for _, test := range []struct {
		want, stderr string
		args         []string
		status       int
	}{
		{
			args: nil, want: bashLine + fooOne + fooTwo + libfooCPV + ":0/1::gentoo\n" +
				"sys-apps/baselayout-2.18:0::gentoo\n", stderr: "", status: cli.ExitOK,
		},
		{args: []string{fooName}, want: fooOne + fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{"dev-lang/*"}, want: fooOne + fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{"foo:2"}, want: fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{"*/*::test-overlay"}, want: fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{">=foo-2"}, want: fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{fooName, "dev-lang/*"}, want: fooOne + fooTwo, stderr: "", status: cli.ExitOK},
		{args: []string{"foo::gentoo", bash}, want: bashLine + fooOne, stderr: "", status: cli.ExitOK},
		{
			args: []string{bash, "zsh"}, want: bashLine,
			stderr: missingZsh, status: cli.ExitFound,
		},
	} {
		status, stdout, stderr := query(t, append([]string{listQuestion, rootFlag, dir}, test.args...)...)
		if status != test.status || stdout != test.want || stderr != test.stderr {
			t.Errorf("query list %q = %d, stdout %q, stderr %q; want %q", test.args, status, stdout, stderr, test.want)
		}
	}
}

func TestListAsJSON(t *testing.T) {
	t.Parallel()

	dir := system(t)
	status, stdout, stderr := query(t, listQuestion, fooName, jsonFlag, rootFlag, dir)

	var report map[string][]packageReport

	err := json.Unmarshal([]byte(stdout), &report)

	want := []packageReport{
		{Package: "dev-lang/foo-1", Slot: "1", Repository: gentooRepo},
		{Package: "dev-lang/foo-2", Slot: "2", Repository: gentooRepo},
	}
	if status != cli.ExitOK || stderr != "" || err != nil || !slices.Equal(report["packages"], want) {
		t.Fatalf("query list --json = %d, stdout %q, stderr %q: %v", status, stdout, stderr, err)
	}

	status, stdout, stderr = query(t, listQuestion, rootFlag, dir, jsonFlag, "zsh")
	if status != cli.ExitFound || stdout != "{\"packages\":[]}\n" ||
		stderr != missingZsh {
		t.Fatalf("query list of an absent package = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestListWithoutMetadata(t *testing.T) {
	t.Parallel()

	dir := system(t)
	vdbtest.File(t, dir, pkgdir+bashCPV+"/SLOT", "")
	vdbtest.File(t, dir, pkgdir+bashCPV+"/repository", "")

	status, stdout, stderr := query(t, listQuestion, rootFlag, dir, bash)
	if status != cli.ExitOK || stdout != bashCPV+"\n" || stderr != "" {
		t.Fatalf("query list without metadata = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

func TestListEmptyDatabase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Dir(t, dir, pkgdir)

	// An unfinished merge has no installed CONTENTS yet, and must not appear in the list.
	vdbtest.File(t, dir, pkgdir+"app-misc/pending-1/SLOT", "0\n")

	status, stdout, stderr := query(t, listQuestion, rootFlag, dir, jsonFlag)
	if status != cli.ExitOK || stdout != "{\"packages\":[]}\n" || stderr != "" {
		t.Fatalf("query list of an empty database = %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}
