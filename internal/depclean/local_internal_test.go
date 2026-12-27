package depclean

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/inode64/glus/fsroot"
)

// A process that ends after its files in /proc are opened makes their reads fail with ESRCH, not with ENOENT.
func TestProcessThatEndsWhileItIsReadIsGone(t *testing.T) {
	t.Parallel()

	root, err := fsroot.New("/")
	if err != nil {
		t.Fatal(err)
	}

	child := exec.CommandContext(t.Context(), "sleep", "60")

	err = child.Start()
	if err != nil {
		t.Fatal(err)
	}

	dir := "/proc/" + strconv.Itoa(child.Process.Pid)
	maps, mapsErr := root.Open(dir + "/maps")
	comm, commErr := root.Open(dir + "/comm")
	killErr := child.Process.Kill()

	// The error of Wait is the signal that ended the process.
	_ = child.Wait() //nolint:errcheck // As above.

	if mapsErr != nil || commErr != nil || killErr != nil {
		t.Fatal(mapsErr, commErr, killErr)
	}

	for _, file := range []*os.File{maps, comm} {
		_, err = io.ReadAll(file)
		if err == nil || !gone(err) {
			t.Errorf("%s of an ended process: %v, want it to tell that the process is gone", file.Name(), err)
		}

		err = file.Close()
		if err != nil {
			t.Error(err)
		}
	}

	_, err = root.ReadFile(dir + "/comm")
	if !gone(err) {
		t.Errorf("a process that is no longer listed: %v", err)
	}

	if gone(os.ErrPermission) {
		t.Error("a process that cannot be read counts as gone")
	}
}
