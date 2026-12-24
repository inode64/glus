package initsys_test

import (
	"testing"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestSystemdRunsTheSystemWithItsDirectoryInRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if initsys.Systemd(vdbtest.Root(t, dir)) {
		t.Error("Systemd() = true for a tree that does not run")
	}

	vdbtest.Dir(t, dir, initsys.SystemdBooted)

	if !initsys.Systemd(vdbtest.Root(t, dir)) {
		t.Error("Systemd() = false with " + initsys.SystemdBooted)
	}
}

func TestStartsUnits(t *testing.T) {
	t.Parallel()

	for dir, want := range map[string]bool{
		"multi-user.target.wants": true, "sysinit.target.requires": true, "a.service.upholds": true,
		"sshd.service.d": false, "wants": false, "getty.target": false,
	} {
		if got := initsys.StartsUnits(dir); got != want {
			t.Errorf("StartsUnits(%q) = %v; want %v", dir, got, want)
		}
	}
}
