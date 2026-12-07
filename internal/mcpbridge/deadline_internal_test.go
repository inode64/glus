package mcpbridge

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
)

func TestHelperDeadlineIncludesBlockedInputAndOutput(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("the privileged helper uses the host lock and syslog")
	}

	binary := fakeprogram.Write(t, t.TempDir(), "glus", `printf '%s\n' '{"ready":true}'`)
	for _, stream := range []string{"input", "output"} {
		t.Run(stream, func(t *testing.T) {
			t.Parallel()

			reader, writer := io.Pipe()
			defer reader.Close() //nolint:errcheck // Releases the deliberately blocked test stream.
			defer writer.Close() //nolint:errcheck // Releases the deliberately blocked test stream.

			input := io.NopCloser(strings.NewReader(`{"tool":"doctor"}`))

			output := io.Discard

			if stream == "input" {
				// Closing a blocking inherited descriptor does not interrupt an in-flight Linux read.
				input = io.NopCloser(reader)
			} else {
				output = writer
			}

			policy := testPolicy()
			policy.TimeoutSeconds = 1

			finished := make(chan int, 1)
			go func() {
				finished <- serveHelper(t.Context(), policy, binary, input, output, io.Discard)
			}()

			select {
			case status := <-finished:
				if status != cli.ExitIncomplete {
					t.Fatalf("blocked %s returned %d, want incomplete", stream, status)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("blocked %s outlived the helper deadline", stream)
			}
		})
	}
}

func TestHelperCancelledBeforeReading(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	status := serveHelper(ctx, testPolicy(), "/must-not-execute",
		io.NopCloser(strings.NewReader(`{"tool":"doctor"}`)), io.Discard, io.Discard)
	if status != cli.ExitIncomplete {
		t.Fatalf("cancelled helper returned %d", status)
	}
}
