package pkgdb_test

import (
	"context"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// source is a database of one package, "pkg", that records entries.
type source struct {
	root    *fsroot.Root
	entries []pkgdb.Entry
}

func (s source) Root() *fsroot.Root { return s.root }

func (source) Packages(context.Context) ([]pkgdb.Package, error) {
	return []pkgdb.Package{{Name: "pkg", Version: "1", Upstream: "1", Slot: "", Repo: "", ID: "pkg=1"}}, nil
}

func (s source) Contents(_ pkgdb.Package, visit func(pkgdb.Entry) error) (int, error) {
	for _, entry := range s.entries {
		err := visit(entry)
		if err != nil {
			return 0, err
		}
	}

	return 0, nil
}

func (source) Fingerprint() (string, error) { return "", nil }

func (source) Busy(context.Context) ([]string, error) { return nil, nil }

func TestVerifyLeavesAFileWithoutChecksumAsItIs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/usr/bin/tool", "changed by the administrator\n")
	vdbtest.File(t, dir, "/usr/bin/other", "changed too\n")

	src := source{root: vdbtest.Root(t, dir), entries: []pkgdb.Entry{
		{Path: "/usr/bin/tool", Target: "", MD5: "", MTime: 0, Type: pkgdb.Obj},
		{Path: "/usr/bin/other", Target: "", MD5: "d41d8cd98f00b204e9800998ecf8427e", MTime: 0, Type: pkgdb.Obj},
		{Path: "/usr/bin/gone", Target: "", MD5: "", MTime: 0, Type: pkgdb.Obj},
	}}

	packages, err := src.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	verified, err := pkgdb.NewVerifier(src).Verify(t.Context(), packages[0], pkgdb.VerifyOptions{
		Skip: nil, NoChecksum: false, NoMTime: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(verified.Differences))
	for _, difference := range verified.Differences {
		got = append(got, difference.Change.String()+" "+difference.Entry.Path)
	}

	want := []string{"checksum /usr/bin/other", "missing /usr/bin/gone"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || verified.Checked != 3 {
		t.Fatalf("Verify() = %q, %d checked; want %q, 3 checked", got, verified.Checked, want)
	}

	// The file that is gone was not compared.
	if verified.Unrecorded != 1 {
		t.Errorf("Verify() counted %d files without a checksum; want 1", verified.Unrecorded)
	}
}
