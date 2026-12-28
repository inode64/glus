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
