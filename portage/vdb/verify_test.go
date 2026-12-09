package vdb_test

import (
	"context"
	"crypto/md5" //nolint:gosec // The checksum that Portage records.
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	verifyCPV  = "app-misc/verify-1"
	changedRec = "/usr/share/t/changed"
	touchedRec = "/usr/share/t/touched"
	protected  = "/etc/t.conf"
)

// stamp is the modification time of the files that verifyTree records.
var stamp = time.Unix(1_700_000_000, 0) //nolint:gochecknoglobals // A fixed time shared by the tests.

// recordedFile writes a file with content and stamp as its time, and returns the CONTENTS line that records it with
// the checksum of recordedContent.
func recordedFile(tb testing.TB, dir, name, content, recordedContent string) string {
	tb.Helper()

	vdbtest.File(tb, dir, name, content)

	err := os.Chtimes(filepath.Join(dir, name), stamp, stamp)
	if err != nil {
		tb.Fatal(err)
	}

	sum := md5.Sum([]byte(recordedContent)) //nolint:gosec // The checksum that Portage records.

	return fmt.Sprintf("obj %s %x %d", name, sum, stamp.Unix())
}

// verifyTree is a merged-usr tree with a package whose CONTENTS records every case that Verify tells apart.
func verifyTree(t *testing.T) (string, *vdb.DB, vdb.Package) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.Dir(t, dir, "/usr/bin")
	vdbtest.Link(t, dir, "/bin", "usr/bin")
	vdbtest.Dir(t, dir, "/usr/share/t/isdir")
	vdbtest.Link(t, dir, "/usr/share/t/link", "ok")
	vdbtest.Link(t, dir, "/usr/share/t/relinked", "ok")
	vdbtest.File(t, dir, "/usr/share/t/flat", "file\n")

	contents := []string{
		"dir /bin", "dir /usr/share/t",
		recordedFile(t, dir, "/usr/share/t/ok", "good\n", "good\n"),
		recordedFile(t, dir, "/bin/tool", "tool\n", "tool\n"),
		recordedFile(t, dir, changedRec, "other\n", "original\n"),
		strings.Replace(recordedFile(t, dir, touchedRec, "same\n", "same\n"), " 1700000000", " 1600000000", 1),
		"obj /usr/share/t/isdir 0123456789abcdef0123456789abcdef 1",
		"sym /usr/share/t/link -> ok 1",
		"sym /usr/share/t/relinked -> elsewhere 1",
		"obj /usr/share/t/missing 0123456789abcdef0123456789abcdef 1",
		"dir /usr/share/t/nodir",
		"fif /usr/share/t/fifo",
		"obj /usr/share/t/ok/below 0123456789abcdef0123456789abcdef 1",
		recordedFile(t, dir, protected, "edited\n", "shipped\n"),
		// What a gone directory held is told with it.
		"dir /usr/share/t/gone", "obj /usr/share/t/gone/a 0123456789abcdef0123456789abcdef 1",
		"dir /usr/share/t/gone/sub", "sym /usr/share/t/gone/sub/b -> a 1",
		"dir /usr/share/t/flat", "fif /usr/share/t/flat/pipe",
	}
	vdbtest.Install(t, dir, verifyCPV, "0", contents...)

	_, database := openTree(t, dir)

	packages, err := database.Packages(t.Context())
	if err != nil || len(packages) != 1 {
		t.Fatalf("packages %v, %v", packages, err)
	}

	return dir, database, packages[0]
}

// changes are the differences as "change path found +below".
func changes(verified pkgdb.Verified) []string {
	text := make([]string, 0, len(verified.Differences))
	for _, difference := range verified.Differences {
		line := difference.Change.String() + " " + difference.Entry.Path + " " + difference.Found
		if difference.Below > 0 {
			line += fmt.Sprintf(" +%d", difference.Below)
		}

		text = append(text, strings.Join(strings.Fields(line), " "))
	}

	return text
}

func TestVerify(t *testing.T) {
	t.Parallel()

	_, database, pkg := verifyTree(t)

	skip := func(entry pkgdb.Entry) bool { return strings.HasPrefix(entry.Path, "/etc/") }

	verified, err := pkgdb.NewVerifier(database.Source()).
		Verify(t.Context(), pkg.Neutral(), pkgdb.VerifyOptions{Skip: skip, NoChecksum: false, NoMTime: false})
	if err != nil {
		t.Fatal(err)
	}

	// The tool below the link /bin and the directory /bin, which is the link to /usr/bin, are where recorded.
	want := []string{
		"checksum " + changedRec, "mtime " + touchedRec, "type /usr/share/t/isdir a directory",
		"target /usr/share/t/relinked ok", "missing /usr/share/t/missing", "missing /usr/share/t/nodir",
		"missing /usr/share/t/fifo", "missing /usr/share/t/ok/below", "missing /usr/share/t/gone +3",
		"type /usr/share/t/flat a file +1",
	}
	if got := changes(verified); !slices.Equal(got, want) {
		t.Errorf("differences\n%q\nwant\n%q", got, want)
	}

	if verified.Checked != 19 || verified.Skipped != 1 || verified.Malformed != 0 {
		t.Errorf("checked %d, skipped %d, malformed %d; want 19, 1, 0", verified.Checked, verified.Skipped,
			verified.Malformed)
	}
}

func TestVerifyWithoutChecksumsOrTimes(t *testing.T) {
	t.Parallel()

	_, database, pkg := verifyTree(t)

	for _, test := range []struct {
		opts       pkgdb.VerifyOptions
		gone, kept string
	}{
		// The changed file keeps its time, and the touched one its content.
		{
			opts: pkgdb.VerifyOptions{Skip: nil, NoChecksum: true, NoMTime: false},
			gone: "checksum " + changedRec, kept: "mtime " + touchedRec,
		},
		{
			opts: pkgdb.VerifyOptions{Skip: nil, NoChecksum: false, NoMTime: true},
			gone: "mtime " + touchedRec, kept: "checksum " + changedRec,
		},
	} {
		verified, err := pkgdb.NewVerifier(database.Source()).Verify(t.Context(), pkg.Neutral(), test.opts)
		if err != nil {
			t.Fatal(err)
		}

		got := changes(verified)
		if slices.Contains(got, test.gone) || !slices.Contains(got, test.kept) {
			t.Errorf("with %+v: %q; want %q and no %q", test.opts, got, test.kept, test.gone)
		}
	}
}

func TestVerifyUnreadable(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	dir, database, pkg := verifyTree(t)

	err := os.Chmod(filepath.Join(dir, "usr", "share", "t", "ok"), 0)
	if err != nil {
		t.Fatal(err)
	}

	verified, err := pkgdb.NewVerifier(database.Source()).
		Verify(t.Context(), pkg.Neutral(), pkgdb.VerifyOptions{Skip: nil, NoChecksum: false, NoMTime: false})
	if err != nil {
		t.Fatal(err)
	}

	unreadable := slices.IndexFunc(verified.Differences, func(difference pkgdb.Difference) bool {
		return difference.Change == pkgdb.Unreadable
	})
	if unreadable < 0 || verified.Differences[unreadable].Entry.Path != "/usr/share/t/ok" ||
		!strings.Contains(verified.Differences[unreadable].Found, syscall.EACCES.Error()) {
		t.Errorf("differences %+v; want /usr/share/t/ok unreadable", verified.Differences)
	}
}

func TestVerifyStopsWithTheContext(t *testing.T) {
	t.Parallel()

	_, database, pkg := verifyTree(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := pkgdb.NewVerifier(database.Source()).
		Verify(ctx, pkg.Neutral(), pkgdb.VerifyOptions{Skip: nil, NoChecksum: false, NoMTime: false})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Verify = %v; want the context's error", err)
	}
}

// BenchmarkVerify checks a package of a few big files, which take the time of the biggest packages, such as
// firmware or an IDE, in reading them.
func BenchmarkVerify(b *testing.B) {
	dir := b.TempDir()
	content := strings.Repeat("glus", 1<<20)

	contents := make([]string, 0, 16)
	for index := range cap(contents) {
		contents = append(contents, recordedFile(b, dir, fmt.Sprintf("/usr/share/big/%02d", index), content, content))
	}

	vdbtest.Install(b, dir, verifyCPV, "0", contents...)

	_, database := openTree(b, dir)

	packages, err := database.Packages(b.Context())
	if err != nil || len(packages) != 1 {
		b.Fatalf("packages %v, %v", packages, err)
	}

	b.SetBytes(int64(len(content) * len(contents)))

	for b.Loop() {
		verified, err := pkgdb.NewVerifier(database.Source()).
			Verify(b.Context(), packages[0].Neutral(), pkgdb.VerifyOptions{})
		if err != nil || len(verified.Differences) > 0 {
			b.Fatalf("verified %v, %v", verified, err)
		}
	}
}
