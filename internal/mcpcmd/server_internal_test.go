package mcpcmd

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/mcpbridge"
)

const statusTool = "status"

func connect(t *testing.T, version string, call caller) *mcp.ClientSession {
	t.Helper()

	policy := mcpbridge.Policy{
		Tools:          []string{statusTool, "query"},
		Redact:         nil,
		TimeoutSeconds: 1,
		MaxOutputBytes: 1024,
	}
	server := newServer(policy, call)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	session, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		closeErr := session.Close()
		if closeErr != nil {
			t.Error(closeErr)
		}
	})

	client := mcp.NewClient(
		&mcp.Implementation{Name: "test", Version: "1"}, //nolint:exhaustruct_v5 // No presentation fields.
		nil,
	)

	connected, err := client.Connect(t.Context(), clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		err := connected.Close()
		if err != nil {
			t.Error(err)
		}
	})

	return connected
}

func TestMCPDiscoveryAndFindings(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	client := connect(t, "2026-07-28", func(_ context.Context, request mcpbridge.Request) (mcpbridge.Result, error) {
		calls.Add(1)

		if request.Tool != statusTool {
			t.Errorf("unexpected request %+v", request)
		}

		return mcpbridge.Result{
			ExitCode:    cli.ExitFound,
			Data:        nil,
			Text:        "run in progress",
			Diagnostics: "",
			Truncated:   false,
		}, nil
	})

	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(listed.Tools) != 2 {
		t.Fatalf("tools = %+v", listed.Tools)
	}

	for _, tool := range listed.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("missing read-only annotation: %+v", tool)
		}
	}

	result, err := client.CallTool(
		t.Context(),
		&mcp.CallToolParams{ //nolint:exhaustruct_v5 // No optional metadata.
			Name:      statusTool,
			Arguments: map[string]any{},
		},
	)
	if err != nil || result.IsError || result.StructuredContent == nil || calls.Load() != 1 {
		t.Fatalf("call = %+v, %v; calls %d", result, err, calls.Load())
	}
}

func TestHandlerBoundsConcurrencyAndPropagatesCancellation(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	finished := make(chan struct{})
	busy := make(chan struct{}, 1)
	handle := handler(statusTool, busy, func(ctx context.Context, _ mcpbridge.Request) (mcpbridge.Result, error) {
		close(started)
		<-ctx.Done()

		return mcpbridge.Result{}, ctx.Err()
	})
	request := &mcp.CallToolRequest{ //nolint:exhaustruct_v5 // No transport session needed by the handler.
		Params: &mcp.CallToolParamsRaw{ //nolint:exhaustruct_v5 // Only arguments are read.
			Arguments: json.RawMessage(`{}`),
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		defer close(finished)

		_, err := handle(ctx, request)
		if err != nil {
			t.Error(err)
		}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostic did not start")
	}

	result, err := handle(t.Context(), request)
	if err != nil || !result.IsError {
		t.Fatalf("concurrent call = %+v, %v", result, err)
	}

	cancel()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("diagnostic did not cancel")
	}
}

func TestMCPRejectsDisabledToolsAndUnknownArguments(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	client := connect(t, "2025-11-25", func(context.Context, mcpbridge.Request) (mcpbridge.Result, error) {
		calls.Add(1)

		return mcpbridge.Result{}, nil
	})

	var (
		result *mcp.CallToolResult
		err    error
	)
	for _, args := range []map[string]any{{"env": "PATH=/tmp"}, {"root": "/tmp"}} {
		result, err = client.CallTool(
			t.Context(),
			&mcp.CallToolParams{Name: statusTool, Arguments: args}, //nolint:exhaustruct_v5 // No optional metadata.
		)
		if err == nil && !result.IsError || calls.Load() != 0 {
			t.Fatalf("accepted expanded authority: %+v, %v", result, err)
		}
	}

	_, err = client.CallTool(
		t.Context(),
		&mcp.CallToolParams{Name: "plan", Arguments: map[string]any{}}, //nolint:exhaustruct_v5 // No optional metadata.
	)
	if err == nil || calls.Load() != 0 {
		t.Fatalf("disabled tool ran: %v", err)
	}
}
