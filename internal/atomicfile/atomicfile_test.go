package atomicfile_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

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
