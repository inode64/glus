package atomicfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/internal/atomicfile"
)

func TestReplaceKeepsTheMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	name := filepath.Join(dir, "conf")

	err := atomicfile.Replace(name, []byte("one\n"))
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(name)
	if err != nil || info.Mode() != atomicfile.DefaultMode {
		t.Fatalf("new file %v, %v; want mode 0644", info, err)
	}

	err = os.Chmod(name, 0o600|fs.ModeSetgid) //nolint:gosec // The test checks that the setgid bit stays.
	if err != nil {
		t.Fatal(err)
	}

	err = atomicfile.Replace(name, []byte("two\n"))
	if err != nil {
		t.Fatal(err)
	}

	info, err = os.Stat(name)
	if err != nil || info.Mode() != 0o600|fs.ModeSetgid {
		t.Errorf("replaced file %v, %v; want the mode kept", info, err)
	}

	content, err := os.ReadFile(name) //nolint:gosec // A file of the test's own directory.
	if err != nil || string(content) != "two\n" {
		t.Errorf("content %q, %v", content, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("directory holds %v, %v; want the file alone", entries, err)
	}
}

// A link to /dev/null, as systemd masks a unit with, gives way to a file that only its owner writes.
func TestReplaceTakesNoModeOfADevice(t *testing.T) {
	t.Parallel()

	name := filepath.Join(t.TempDir(), "conf")

	err := os.Symlink(os.DevNull, name)
	if err != nil {
		t.Fatal(err)
	}

	err = atomicfile.Replace(name, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Lstat(name)
	if err != nil || info.Mode() != atomicfile.DefaultMode {
		t.Errorf("file %v, %v; want mode 0644", info, err)
	}
}

func TestWriteTakesTheModeOfAModel(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	model := filepath.Join(dir, "model")

	err := os.WriteFile(model, nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	like, err := os.Stat(model)
	if err != nil {
		t.Fatal(err)
	}

	name := filepath.Join(dir, "conf")

	err = atomicfile.Write(name, []byte("x"), like)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(name)
	if err != nil || info.Mode() != 0o600 {
		t.Errorf("file %v, %v; want mode 0600", info, err)
	}

	// A directory that does not exist.
	err = atomicfile.Write(filepath.Join(dir, "missing", "conf"), nil, nil)
	if err == nil {
		t.Error("Write() into a missing directory succeeded")
	}
}

// Trigger: a file without an access control list in a directory with a default one, as "setfacl -d -m u:4242:rw" gives
// it: the new file took that list, which let the other account read and write what the file before did not.
func TestReplaceTakesNoListFromTheDirectory(t *testing.T) {
	t.Parallel()

	// The owner reads and writes, the user 4242 too, and the group and the others do nothing.
	const list = "\x02\x00\x00\x00" +
		"\x01\x00\x06\x00\xff\xff\xff\xff" +
		"\x02\x00\x06\x00\x92\x10\x00\x00" +
		"\x04\x00\x00\x00\xff\xff\xff\xff" +
		"\x10\x00\x06\x00\xff\xff\xff\xff" +
		"\x20\x00\x00\x00\xff\xff\xff\xff"

	dir := t.TempDir()
	name := filepath.Join(dir, "conf")

	err := os.WriteFile(name, []byte("one\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = unix.Setxattr(dir, "system.posix_acl_default", []byte(list), 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("the file system of the test takes no access control lists")
	}

	if err != nil {
		t.Fatal(err)
	}

	err = atomicfile.Replace(name, []byte("two\n"))
	if err != nil {
		t.Fatal(err)
	}

	got, err := atomicfile.AccessList(name)
	if err != nil || got != "" {
		t.Errorf("the file has the list %q, %v; want none, as before", got, err)
	}
}
