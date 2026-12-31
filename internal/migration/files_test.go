package migration_test

import (
	"testing"

	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestRelinkTakesOverWhatACutRunLeft(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Link(t, dir, "/etc/name.glus-new", "stale")

	root := vdbtest.Root(t, dir)

	err := migration.Relink(root, "/etc/name", "target")
	if err != nil {
		t.Fatal(err)
	}

	got, err := root.Readlink("/etc/name")
	if err != nil || got != "target" {
		t.Errorf("Readlink() = %q, %v; want target", got, err)
	}
}

func TestMakeDirRejectsRegularFileAndStaysInsideRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/plain", "data\n")
	vdbtest.Dir(t, dir, "/var/conf/systemd")
	vdbtest.Link(t, dir, "/etc/systemd", "/var/conf/systemd")

	root := vdbtest.Root(t, dir)

	err := migration.MakeDir(root, "/etc/plain")
	if err == nil {
		t.Fatal("MakeDir succeeded on an existing regular file")
	}

	err = migration.MakeDir(root, "/etc/systemd/system")
	if err != nil {
		t.Fatalf("MakeDir through root-relative absolute symlink failed: %v", err)
	}

	err = migration.WriteFile(root, "/etc/systemd/system/test.service", "[Unit]\n", "")
	if err != nil {
		t.Fatalf("WriteFile through root-relative absolute symlink failed: %v", err)
	}

	data, err := root.ReadFile("/var/conf/systemd/system/test.service")
	if err != nil || string(data) != "[Unit]\n" {
		t.Fatalf("WriteFile escaped root: %q, %v", data, err)
	}
}
