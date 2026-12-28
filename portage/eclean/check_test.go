package eclean_test

import (
	"context"
	"crypto/md5" //nolint:gosec // The index of Portage records MD5.
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/eclean"
	"github.com/inode64/glus/portage/eclean/ecleantest"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	good     = "good"
	goodPath = "app-misc/good-1.tbz2"
)

// checked is a PKGDIR with a package of each problem that CheckPackages tells, and one without any.
func checked(t *testing.T) *portagetest.Tree {
	t.Helper()

	tree := system(t)
	md5Line := "MD5: " + md5Of(good) + "\n"

	binpkg(t, tree, goodPath, []byte(good), 1000)
	binpkg(t, tree, "app-misc/corrupt-1.tbz2", []byte("evil"), 1000)
	binpkg(t, tree, "app-misc/outdated-1.tbz2", []byte("rebuilt"), 2000)
	binpkg(t, tree, "app-misc/new/new-1-1.gpkg.tar", []byte("new"), 1000)
	tree.File(path.Join(pkgdir, "Packagesabc12345"), "an index that was not written whole")
	tree.File(path.Join(pkgdir, "app-misc/foo-1.tbz2.old"), "a copy")
	tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 4\nVERSION: 0\n\n"+
		indexEntry("app-misc/good-1", goodPath, "2", len(good), 1000)+md5Line+"\n"+
		indexEntry("app-misc/corrupt-1", "app-misc/corrupt-1.tbz2", "1", len(good), 1000)+md5Line+"\n"+
		indexEntry("app-misc/outdated-1", "app-misc/outdated-1.tbz2", "1", len(good), 1000)+"\n"+
		indexEntry("app-misc/gone-1", "app-misc/gone-1.tbz2", "1", len(good), 1000))
	binpkg(t, tree, "Packages.gz", []byte("compressed"), 3000)

	// The tree of another binary host, copied with its index.
	tree.File(path.Join(pkgdir, "old-host", "Packages"), "PACKAGES: 2\nVERSION: 0\n")
	binpkg(t, tree, "old-host/app-misc/foo-1.tbz2", []byte("foo"), 1000)
	binpkg(t, tree, "old-host/app-misc/bar-1.tbz2", []byte("bar"), 1000)
	tree.File(path.Join(pkgdir, "old-host", "app-misc", "bar-1.tbz2.part"), "a download")

	return tree
}

func describeProblems(problems []eclean.Problem) []string {
	described := make([]string, 0, len(problems))
	for _, problem := range problems {
		described = append(described, problem.Name+" "+problem.Kind+": "+problem.Reason)
	}

	return described
}

func TestCheckPackages(t *testing.T) {
	t.Parallel()

	tree := checked(t)

	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"Packages.gz index: it was not written with Packages: binary hosts that read it get another index",
		"Packagesabc12345 stray: neither a binary package nor the index",
		"app-misc/foo-1.tbz2.old stray: neither a binary package nor the index",
		"app-misc/gone-1.tbz2 missing: the index names it, but there is no such file",
		"app-misc/new/new-1-1.gpkg.tar unindexed: the index does not describe it",
		"app-misc/outdated-1.tbz2 outdated: the index describes another file: of 4 bytes and time 1000, where " +
			"this one has 7 bytes and time 2000",
		"old-host nested: a tree with its own index and 2 binary packages, as another binary host copied here: " +
			"Portage indexes none of them, as they lie outside the directories of their categories",
	}

	if got := describeProblems(check.Problems); !slices.Equal(got, want) {
		t.Fatalf("CheckPackages() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if check.Dir != pkgdir || check.Packages != 4 || check.Entries != 4 || check.Unread != nil {
		t.Fatalf("CheckPackages() = %+v", check)
	}

	check, err = open(t, tree).CheckPackages(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}

	corrupt := "app-misc/corrupt-1.tbz2 checksum: its MD5 is "
	if got := describeProblems(check.Problems); len(got) != len(want)+1 || !strings.HasPrefix(got[2], corrupt) ||
		!strings.HasSuffix(got[2], ", where the index records "+md5Of(good)) {
		t.Fatalf("CheckPackages() with checksums =\n%s", strings.Join(got, "\n"))
	}
}

func md5Of(text string) string {
	sum := md5.Sum([]byte(text)) //nolint:gosec // See the import.

	return hex.EncodeToString(sum[:])
}

func TestCheckPackagesTellsAPackageWherePortageDoesNotLookForIt(t *testing.T) {
	t.Parallel()

	tree := system(t)
	gone := ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion})
	binpkg(t, tree, "app-misc/gone-1.tbz2", gone, 1000)
	binpkg(t, tree, "backup/app-misc/gone-1.tbz2", gone, 1000)
	tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 0\nVERSION: 0\n")

	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"app-misc/gone-1.tbz2 unindexed: the index does not describe it",
		"backup/app-misc/gone-1.tbz2 misplaced: the index does not describe it, and Portage does not index it " +
			"there, outside the directory of its category or under another name than its version",
	}

	if got := describeProblems(check.Problems); !slices.Equal(got, want) {
		t.Fatalf("CheckPackages() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCheckPackagesWithoutIndex(t *testing.T) {
	t.Parallel()

	tree := system(t)

	check, err := open(t, tree).CheckPackages(t.Context(), true)
	if err != nil || check.Problems != nil || check.Packages != 0 {
		t.Fatalf("CheckPackages() without PKGDIR = %+v, %v", check, err)
	}

	binpkg(t, tree, goodPath, ecleantest.Xpak(map[string]string{category: appMisc, "PF": "good-1"}), 1000)

	check, err = open(t, tree).CheckPackages(t.Context(), true)

	want := []string{
		"Packages index: there is no index of the binary packages",
		goodPath + " unindexed: the index does not describe it",
	}
	if got := describeProblems(check.Problems); err != nil || !slices.Equal(got, want) {
		t.Fatalf("CheckPackages() without an index = %q, %v", got, err)
	}
}

func TestCheckPackagesTellsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}

	tree := checked(t)

	err := os.Chmod(filepath.Join(tree.Dir, pkgdir, goodPath), 0)
	if err != nil {
		t.Fatal(err)
	}

	check, err := open(t, tree).CheckPackages(t.Context(), true)
	if err != nil || len(check.Unread) != 1 || !strings.HasPrefix(check.Unread[0], goodPath+": ") {
		t.Fatalf("CheckPackages() of an unreadable package = %+v, %v", check, err)
	}
}

func TestCheckPackagesFailsWithAnIndexThatCannotBeRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}

	tree := checked(t)

	err := os.Chmod(filepath.Join(tree.Dir, pkgdir, "Packages"), 0)
	if err != nil {
		t.Fatal(err)
	}

	// Without its entries, every package would seem not indexed.
	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("CheckPackages() with an index that cannot be read = %v, %q", err, describeProblems(check.Problems))
	}
}

func TestCheckPackagesStops(t *testing.T) {
	t.Parallel()

	tree := checked(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := open(t, tree).CheckPackages(ctx, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckPackages() error = %v; want context.Canceled", err)
	}

	tree.File("/etc/portage/make.conf", "PKGDIR=\"/\"\n")

	_, err = open(t, tree).CheckPackages(t.Context(), false)
	if err == nil {
		t.Fatal("CheckPackages() of PKGDIR=/ succeeded")
	}

	tree.File("/etc/portage/make.conf", "PKGDIR=\""+pkgdir+"\"\n")

	err = os.Chmod(filepath.Join(tree.Dir, pkgdir), 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		chmodErr := os.Chmod(filepath.Join(tree.Dir, pkgdir), 0o755) //nolint:gosec // The test tree must be removable.
		if chmodErr != nil {
			t.Error(chmodErr)
		}
	})

	if os.Geteuid() != 0 {
		_, err = open(t, tree).CheckPackages(t.Context(), false)
		if err == nil {
			t.Fatal("CheckPackages() of an unreadable PKGDIR succeeded")
		}
	}
}

func TestCheckPackagesComparesSizesAndTimesAsNumbers(t *testing.T) {
	t.Parallel()

	tree := system(t)
	binpkg(t, tree, goodPath, []byte(good), 1000)

	// Portage reads "04" and "+1000" as the numbers that the file has.
	entry := strings.Replace(indexEntry("app-misc/good-1", goodPath, "2", len(good), 1000), "SIZE: 4", "SIZE: 04", 1)
	tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 1\nVERSION: 0\n\n"+
		strings.Replace(entry, "MTIME: 1000", "MTIME: +1000", 1))

	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if err != nil || len(check.Problems) != 0 {
		t.Fatalf("CheckPackages() = %q, %v", describeProblems(check.Problems), err)
	}
}

func TestCheckPackagesTellsNoneMissingInADirectoryThatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}

	tree := system(t)
	binpkg(t, tree, goodPath, []byte(good), 1000)
	tree.File(path.Join(pkgdir, "Packages"),
		"PACKAGES: 1\nVERSION: 0\n\n"+indexEntry("app-misc/good-1", goodPath, "2", len(good), 1000))

	dir := filepath.Join(tree.Dir, pkgdir, appMisc)
	chmod(t, dir, 0)
	t.Cleanup(func() { chmod(t, dir, 0o700) })

	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if err != nil || len(check.Problems) != 0 || len(check.Unread) != 1 ||
		!strings.HasPrefix(check.Unread[0], goodPath+": ") {
		t.Errorf("CheckPackages() = %+v, %v; want %s unread", check, err, goodPath)
	}
}

// A full disk cut a package, or left it empty, and emaint took its entry out of the index. emaint binhost --fix tells
// that the package is not recoverable and indexes it no more: to tell it as one that the index misses gave that
// command as the remedy for ever.
func TestAPackageThatIsNotWholeIsNoneThatTheIndexMisses(t *testing.T) {
	t.Parallel()

	whole := ecleantest.Xpak(map[string]string{category: appMisc, "PF": goneVersion})

	tree := system(t)
	binpkg(t, tree, "app-misc/cut-1.tbz2", whole[:len(whole)/2], 1000)
	binpkg(t, tree, "app-misc/empty-1.tbz2", nil, 1000)
	binpkg(t, tree, "app-misc/gone-1.tbz2", whole, 1000)
	tree.File(path.Join(pkgdir, "Packages"), "PACKAGES: 0\nVERSION: 0\n")

	check, err := open(t, tree).CheckPackages(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}

	kinds := make([]string, 0, len(check.Problems))
	for _, problem := range check.Problems {
		kinds = append(kinds, problem.Name+" "+problem.Kind)
	}

	want := []string{
		"app-misc/cut-1.tbz2 invalid", "app-misc/empty-1.tbz2 invalid",
		"app-misc/gone-1.tbz2 unindexed",
	}
	if !slices.Equal(kinds, want) {
		t.Errorf("CheckPackages() = %q, want %q", kinds, want)
	}
}
