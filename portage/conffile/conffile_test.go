package conffile_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/conffile"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const useDir = "/etc/portage/package.use"

// listed are the files that Files yields for name, and how many directories it could not read.
func listed(t *testing.T, root *fsroot.Root, name string) ([]string, int) {
	t.Helper()

	var (
		files  []string
		unread int
	)

	for file, err := range conffile.Files(root, name) {
		if err != nil {
			unread++

			continue
		}

		files = append(files, file)
	}

	return files, unread
}

func TestFilesListsADirectoryAsPortage(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, useDir+"/b", "")
	vdbtest.File(t, dir, useDir+"/a/z", "")
	vdbtest.File(t, dir, useDir+"/c~", "")
	vdbtest.File(t, dir, useDir+"/.hidden/y", "")
	vdbtest.File(t, dir, useDir+"/RCS/b,v", "")
	vdbtest.File(t, dir, useDir+"/a/CVS/Entries", "")
	vdbtest.File(t, dir, useDir+"/SCCS", "")
	vdbtest.File(t, dir, "/etc/portage/make.conf", "")

	root := vdbtest.Root(t, dir)

	files, unread := listed(t, root, useDir)
	if want := []string{useDir + "/SCCS", useDir + "/a/z", useDir + "/b"}; !slices.Equal(files, want) || unread != 0 {
		t.Errorf("files %v and %d unread directories; want %v", files, unread, want)
	}

	if files, _ := listed(t, root, "/etc/portage/make.conf"); !slices.Equal(files, []string{"/etc/portage/make.conf"}) {
		t.Errorf("a file lists %v; want itself", files)
	}

	if files, unread := listed(t, root, "/etc/portage/missing"); len(files) != 0 || unread != 0 {
		t.Errorf("a missing path lists %v and %d unread directories; want nothing", files, unread)
	}
}

func TestFilesGoesOnPastADirectoryItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads a directory without permissions")
	}

	dir := t.TempDir()
	vdbtest.File(t, dir, useDir+"/a/z", "")
	vdbtest.File(t, dir, useDir+"/b", "")

	closed := filepath.Join(dir, useDir, "a")

	info, err := os.Stat(closed)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Chmod(closed, 0)
	if err != nil {
		t.Fatal(err)
	}

	// The test directory is removed afterwards, which needs its permissions back.
	t.Cleanup(func() {
		restoreErr := os.Chmod(closed, info.Mode().Perm())
		if restoreErr != nil {
			t.Error(restoreErr)
		}
	})

	root := vdbtest.Root(t, dir)

	files, unread := listed(t, root, useDir)
	if want := []string{useDir + "/b"}; !slices.Equal(files, want) || unread != 1 {
		t.Errorf("files %v and %d unread directories; want %v and 1", files, unread, want)
	}
}

func TestFilesBreaksDirectorySymlinkCyclesAndReportsUnreadableTopLevel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, useDir+"/a", "")
	vdbtest.Link(t, dir, useDir+"/loop", ".")
	vdbtest.Link(t, dir, "/etc/portage/broken", "/etc/portage/broken")

	root := vdbtest.Root(t, dir)

	files, unread := listed(t, root, useDir)
	if want := []string{useDir + "/a"}; !slices.Equal(files, want) || unread != 1 {
		t.Errorf("cycle: files %v and %d unread; want %v and 1", files, unread, want)
	}

	files, unread = listed(t, root, "/etc/portage/broken")
	if len(files) != 0 || unread != 1 {
		t.Errorf("unreadable top-level: files %v and %d unread; want none and 1", files, unread)
	}
}
