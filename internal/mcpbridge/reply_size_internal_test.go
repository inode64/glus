package mcpbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
)

func TestHelperBoundsEncodedReplies(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("the privileged helper uses the host lock and syslog")
	}

	for _, value := range []string{"<", "x"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			payload := strings.Repeat(value, maximumOutput)
			binary := fakeprogram.Write(t, t.TempDir(), "glus",
				"printf '%s' '"+payload+"'\nprintf '%s' '"+payload+"' >&2")
			policy := testPolicy()
			policy.MaxOutputBytes = maximumOutput
			policy.Redact = []string{"x"}

			var stdout, stderr bytes.Buffer

			status := serveHelper(t.Context(), policy, binary,
				io.NopCloser(strings.NewReader(`{"tool":"status"}`)), &stdout, &stderr)
			if status != cli.ExitOK || stdout.Len() > helperResponseLimit {
				t.Fatalf("helper status %d, encoded bytes %d exceed limit %d; %s", status,
					stdout.Len(), helperResponseLimit, &stderr)
			}

			var result Result

			err := json.Unmarshal(stdout.Bytes(), &result)
			if err != nil || result.ExitCode != cli.ExitIncomplete || !result.Truncated ||
				result.Data != nil || result.Text != "" {
				t.Fatalf("oversized reply was not replaced with an incomplete result: %+v, %v", result, err)
			}
		})
	}
}
