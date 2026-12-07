package fsroot_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	usrBin   = "/usr/bin"
	usrLib64 = "/usr/lib64"
	motd     = "/etc/motd"
)

// tree builds a merged-usr layout with a relative and an absolute directory link, a loop and a dangling link.
func tree(t *testing.T) *fsroot.Root {
	t.Helper()

	dir := t.TempDir()
	for _, sub := range []string{usrBin, usrLib64, "/etc"} {
		err := os.MkdirAll(filepath.Join(dir, sub), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}

	links := map[string]string{
		"bin":       "usr/bin",
		"lib64":     usrLib64,
		"etc/up":    "../../../../usr",
		"etc/loop1": "loop2",
		"etc/loop2": "loop1",
		"etc/gone":  "/nowhere",
	}
	for name, target := range links {
		err := os.Symlink(target, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
	}

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	return root
}

func TestRealpathResolvesInsideTheTree(t *testing.T) {
	t.Parallel()

	root := tree(t)

	tests := map[string]string{
		"/bin":           usrBin,
		"/lib64":         usrLib64,
		"/bin/..":        "/usr",
		"/etc/up/bin":    usrBin,
		"//usr/./lib64/": usrLib64,
	}
	for input, want := range tests {
		got, err := root.Realpath(input)
		if err != nil || got != want {
			t.Fatalf("Realpath(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestRealpathReportsMissingPathsAndLoops(t *testing.T) {
	t.Parallel()

	root := tree(t)

	_, err := root.Realpath("/etc/gone")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Realpath(dangling) error = %v; want ErrNotExist", err)
	}

	_, err = root.Realpath("/etc/loop1")
	if !errors.Is(err, fsroot.ErrLoop) {
		t.Fatalf("Realpath(loop) error = %v; want ErrLoop", err)
	}
}

func TestRealDirKeepsAMissingTail(t *testing.T) {
	t.Parallel()

	root := tree(t)

	tests := map[string]string{
		"/":                "/",
		"/bin":             usrBin,
		"/lib64/security":  usrLib64 + "/security",
		"/bin/missing/sub": "/usr/bin/missing/sub",
		"/etc/loop1/x":     "/etc/loop1/x",
	}
	for input, want := range tests {
		// The second lookup comes from the cache.
		for range 2 {
			if got := root.RealDir(input); got != want {
				t.Fatalf("RealDir(%q) = %q; want %q", input, got, want)
			}
		}
	}
}

func TestReadsGoThroughTheTree(t *testing.T) {
	t.Parallel()

	root := tree(t)

	err := os.WriteFile(root.Host(motd), []byte("hello"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	file, err := root.Open(motd)
	if err != nil {
		t.Fatal(err)
	}

	err = file.Close()
	if err != nil {
		t.Fatal(err)
	}

	info, err := root.Lstat("/bin")
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat(/bin) = %v, %v; want a symbolic link", info, err)
	}

	target, err := root.Readlink("/bin")
	if err != nil || target != "usr/bin" {
		t.Fatalf("Readlink(/bin) = %q, %v", target, err)
	}

	entries, err := root.ReadDir("/usr")
	if err != nil || len(entries) != 2 || entries[0].Name() != "bin" {
		t.Fatalf("ReadDir(/usr) = %v, %v", entries, err)
	}

	if root.Dir() == "/" || fsroot.Clean("a/../b") != "/b" {
		t.Fatalf("Dir() = %q, Clean() = %q", root.Dir(), fsroot.Clean("a/../b"))
	}
}

func TestReadFileLimitReadsTheStartOfAFile(t *testing.T) {
	t.Parallel()

	root := tree(t)

	err := os.WriteFile(root.Host(motd), []byte("hello"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	content, err := root.ReadFileLimit(motd, 4)
	if err != nil || string(content) != "hell" {
		t.Fatalf("ReadFileLimit(/etc/motd, 4) = %q, %v; want hell", content, err)
	}

	_, err = root.ReadFileLimit("/etc/gone", 4)

	pathErr, isPathErr := errors.AsType[*fs.PathError](err)
	if !errors.Is(err, fs.ErrNotExist) || !isPathErr || pathErr.Path != "/etc/gone" {
		t.Fatalf("ReadFileLimit(/etc/gone) = %v; want a missing file named within the tree", err)
	}
}

func TestFilesAreTheRegularFilesBelowADirectory(t *testing.T) {
	t.Parallel()

	root := tree(t)

	for _, name := range []string{"/usr/bin/sh", "/usr/lib64/libc.so.6", "/usr/lib64/locked/hidden"} {
		err := os.MkdirAll(path.Dir(root.Host(name)), 0o700)
		if err == nil {
			err = os.WriteFile(root.Host(name), []byte("x"), 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	err := os.Symlink("sh", root.Host("/usr/bin/bash"))
	if err == nil {
		err = os.Chmod(root.Host("/usr/lib64/locked"), 0)
	}

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		err := os.Chmod(root.Host("/usr/lib64/locked"), 0o700) //nolint:gosec // The test removes its directory.
		if err != nil {
			t.Error(err)
		}
	})

	// /bin is a link to usr/bin, which resolves within the tree; /usr follows neither /usr/bin/bash nor what
	// cannot be read.
	found := map[string]int64{}
	for name, info := range root.Files("/bin") {
		found["/bin "+name] = info.Size()
	}

	for name := range root.Files("/usr") {
		found["/usr "+name] = 0
	}

	want := map[string]int64{"/bin sh": 1, "/usr bin/sh": 0, "/usr lib64/libc.so.6": 0}
	if os.Geteuid() == 0 {
		want["/usr lib64/locked/hidden"] = 0
	}

	if !maps.Equal(found, want) {
		t.Errorf("Files = %v; want %v", found, want)
	}

	for range root.Files("/usr") {
		break
	}
}

func TestReadsResolveLinksInsideTheTree(t *testing.T) {
	t.Parallel()

	root := tree(t)

	// /lib64 is the tree's /usr/lib64, whatever the running system's holds.
	err := os.WriteFile(root.Host(usrLib64+"/libtree.so"), []byte("tree"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	entries, err := root.ReadDir("/lib64")
	if err != nil || len(entries) != 1 || entries[0].Name() != "libtree.so" {
		t.Errorf("ReadDir(/lib64) = %v, %v; want the tree's /usr/lib64", entries, err)
	}

	content, err := root.ReadFile("/lib64/libtree.so")
	if err != nil || string(content) != "tree" {
		t.Errorf("ReadFile(/lib64/libtree.so) = %q, %v", content, err)
	}

	info, err := root.Stat("/lib64")
	if err != nil || !info.IsDir() {
		t.Errorf("Stat(/lib64) = %v, %v; want the directory it links to", info, err)
	}

	// A link to a directory that only the running system has leads nowhere in the tree.
	host := t.TempDir()

	err = os.WriteFile(filepath.Join(host, "file"), []byte("host"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Symlink(host, root.Host("/etc/host"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = root.ReadFile("/etc/host/file")
	_, statErr := root.Lstat("/etc/host/file")
	_, dirErr := root.ReadDir("/etc/host")
	_, followErr := root.Stat("/etc/host")

	file, openErr := root.Open("/etc/host/file")
	if openErr == nil {
		_ = file.Close() //nolint:errcheck // Only read.
	}

	for _, got := range []error{err, statErr, dirErr, openErr, followErr} {
		if !errors.Is(got, fs.ErrNotExist) {
			t.Errorf("a read through a link out of the tree = %v; want ErrNotExist", got)
		}
	}
}

func TestNewRejectsAFile(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")

	err := os.WriteFile(file, nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = fsroot.New(file)
	if err == nil {
		t.Fatal("New(file) succeeded")
	}

	root, err := fsroot.New("")
	if err != nil || root.Dir() != "/" || root.Host("x") != "/x" {
		t.Fatalf("New(\"\") = %v, %v", root, err)
	}
}

func TestWithinIsTheDirectoryOrBelowIt(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, dir string
		within    bool
	}{
		{usrBin, usrBin, true},
		{usrBin + "/ls", usrBin, true},
		{usrBin + "/ls", path.Dir(usrBin), true},
		{"/usr/bin2", usrBin, false},
		{path.Dir(usrBin), usrBin, false},
		{usrLib64, "/", true},
		{"/", "/", true},
	} {
		if got := fsroot.Within(test.name, test.dir); got != test.within {
			t.Errorf("Within(%q, %q) = %v; want %v", test.name, test.dir, got, test.within)
		}
	}
}

// FuzzClean checks that Clean, which returns clean paths as they are, spells every path as path.Clean does.
func FuzzClean(f *testing.F) {
	for _, seed := range []string{
		"", "/", "//", "/.", "/..", ".", "..", "a", "/a", "/a/", "/a//b", "/a/./b", "/a/../b", "/a/.", "/a/..",
		"/a/.b", "/a/..b", "/a/b.", "/a/b..", "/.a", "/..a", "a/../b", usrBin, usrLib64 + "/", "/usr/./lib64",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, name string) {
		if got, want := fsroot.Clean(name), path.Clean("/"+name); got != want {
			t.Errorf("Clean(%q) = %q; want %q", name, got, want)
		}
	})
}

func TestInsideIsTheReverseOfHost(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)

	for host, want := range map[string]string{
		dir: "/", dir + motd: motd, motd: "",
		dir + "-other/etc": "",
	} {
		inside, within := root.Inside(host)
		if inside != want || within != (want != "") {
			t.Errorf("Inside(%q) = %q, %t; want %q", host, inside, within, want)
		}
	}

	system := vdbtest.Root(t, "/")
	if inside, within := system.Inside(motd); inside != motd || !within {
		t.Errorf("Inside() on / = %q, %t", inside, within)
	}
}

func TestUpGoesFromThePathToTheTop(t *testing.T) {
	t.Parallel()

	for name, want := range map[string][]string{
		"/usr/lib/foo": {"/usr/lib/foo", "/usr/lib", "/usr", "/"},
		"/":            {"/"},
		"lib/foo":      {"lib/foo", "lib", "."},
	} {
		if got := slices.Collect(fsroot.Up(name)); !slices.Equal(got, want) {
			t.Errorf("Up(%q) = %q; want %q", name, got, want)
		}
	}

	for dir := range fsroot.Up("/usr/lib") {
		if dir != "/usr/lib" {
			t.Errorf("Up() went on after a break, to %q", dir)
		}

		break
	}
}
