package portagelock_test

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/inode64/glus/internal/portagelock"
)

func TestPortageLocksConflictAcrossProcessesAndDescriptors(t *testing.T) {
	t.Parallel()

	name := filepath.Join(t.TempDir(), "world")
	held, err := portagelock.Lock(name)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { held.Close() }) //nolint:errcheck,gosec // May already be closed by the release check.

	other, err := portagelock.Lock(name)
	if other != nil || !errors.Is(err, portagelock.ErrBusy) {
		t.Fatalf("second lock: %v, %v", other, err)
	}

	_, err = exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable for lockf interoperability check")
	}

	const probe = `import errno,fcntl,sys
with open(sys.argv[1], 'a') as f:
    try:
        fcntl.lockf(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError as e:
        if e.errno not in (errno.EAGAIN,errno.EACCES): raise
        sys.exit(0 if sys.argv[2] == 'locked' else 1)
    sys.exit(0 if sys.argv[2] == 'free' else 1)
`

	lockName := filepath.Join(filepath.Dir(name), ".world.portage_lockfile")

	for _, state := range []string{"locked", "free"} {
		if state == "free" {
			err = held.Close()
			if err != nil {
				t.Fatal(err)
			}
		}

		args := []string{"-I", "-c", probe, lockName, state}
		cmd := exec.CommandContext(t.Context(), "python3", args...) //nolint:gosec // Fixed lock probe.

		output, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("lockf %s: %v: %s", state, runErr, output)
		}
	}
}
