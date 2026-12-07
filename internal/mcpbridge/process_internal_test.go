package mcpbridge

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/internal/fakeprogram"
)

func TestProcessStopsChildrenAfterTheirParentExits(t *testing.T) {
	t.Parallel()

	for _, status := range []int{0, 1} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()
			binary := fakeprogram.Write(t, t.TempDir(), "diagnostic",
				fmt.Sprintf("sleep 30 &\nprintf '%%s\\n' \"$!\"\nexit %d", status))

			_, output, _, runErr := process(t.Context(), binary, nil, nil, defaultOutput, syscall.SIGKILL)
			if runErr != nil && !errors.Is(runErr, exec.ErrWaitDelay) {
				t.Fatal(runErr)
			}

			pid, err := strconv.Atoi(strings.TrimSpace(output.buffer.String()))
			if err != nil || pid <= 0 {
				t.Fatalf("child pid = %q: %v", output.buffer.String(), err)
			}

			t.Cleanup(func() {
				_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // Already gone when cleanup succeeded.
			})

			assertChildStopped(t, pid)
		})
	}
}

func assertChildStopped(t *testing.T, pid int) {
	t.Helper()

	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		// A process that ends between the open and the read of its status makes the read fail with ESRCH.
		content, readErr := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		if errors.Is(readErr, fs.ErrNotExist) || errors.Is(readErr, syscall.ESRCH) ||
			strings.Contains(string(content), "\nState:\tZ") {
			return
		}

		if readErr != nil {
			t.Fatal(readErr)
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatal("diagnostic child survived its parent's exit and the output drain deadline")
}
