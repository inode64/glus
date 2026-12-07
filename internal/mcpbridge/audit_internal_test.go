package mcpbridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
)

func TestAuditDeadlineAndWriteFailure(t *testing.T) {
	t.Parallel()

	reader, writer := io.Pipe()
	defer reader.Close() //nolint:errcheck // Releases the deliberately blocked writer.
	defer writer.Close() //nolint:errcheck // Releases the test pipe.

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	finished := make(chan error, 1)
	go func() {
		finished <- recordAudit(ctx, writer, "42", "", "start", queryTool, cli.ExitOK)
	}()

	select {
	case err := <-finished:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked audit returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked audit outlived its deadline")
	}

	err := reader.Close()
	if err != nil {
		t.Fatal(err)
	}

	err = recordAudit(t.Context(), writer, "42", "", "finish", queryTool, cli.ExitOK)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("audit write failure was lost: %v", err)
	}
}

func TestAuditRecordsTheDiagnosticOutcome(t *testing.T) {
	t.Parallel()

	for client, want := range map[string]string{
		"":       "uid=42 client=- event=finish tool=query exit=1",
		helpdesk: "uid=42 client=helpdesk event=finish tool=query exit=1",
	} {
		var output bytes.Buffer

		err := recordAudit(t.Context(), &output, "42", client, "finish", queryTool, cli.ExitFound)
		if err != nil || output.String() != want {
			t.Fatalf("audit for %q = %q, %v; want %q", client, &output, err, want)
		}
	}
}
