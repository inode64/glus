package mcpcmd

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/mcpbridge"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	statusTool = "status"
	rootFlag   = "--root"
	helpdesk   = "helpdesk"
	maintainer = "maintainer"
)

// readTools are the tools of the level read.
func readTools() []string { return []string{"doctor", "history", "query", "security", statusTool} }

// connect serves a policy that offers nothing without a client, the client helpdesk the level read and maintainer the
// level backup, and checks the requests for a system that Portage keeps.
func connect(t *testing.T, version, name string, call caller) *mcp.ClientSession {
	t.Helper()

	gentoo := t.TempDir()
	vdbtest.Dir(t, gentoo, "/var/db/pkg")

	read, backup := mcpbridge.LevelRead, mcpbridge.LevelBackup
	policy := mcpbridge.Policy{
		Clients:        map[string]mcpbridge.Client{helpdesk: {Access: &read}, maintainer: {Access: &backup}},
		Redact:         nil,
		Access:         mcpbridge.LevelNone,
		TimeoutSeconds: 1,
		MaxOutputBytes: 1024,
	}
	server := newServer(policy, name, gentoo, call)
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

	client := connect(t, "2026-07-28", helpdesk, func(_ context.Context, request mcpbridge.Request) (
		mcpbridge.Result, error,
	) {
		calls.Add(1)

		if request.Tool != statusTool || request.Client != helpdesk {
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

	names := make([]string, 0, len(listed.Tools))

	for _, tool := range listed.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("missing read-only annotation: %+v", tool)
		}

		names = append(names, tool.Name)
	}

	if !slices.Equal(names, readTools()) {
		t.Fatalf("tools of the level read = %v", names)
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
	handle := handler(statusTool, "", t.TempDir(), busy, func(ctx context.Context, _ mcpbridge.Request) (
		mcpbridge.Result, error,
	) {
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

	client := connect(t, "2025-11-25", helpdesk, func(context.Context, mcpbridge.Request) (mcpbridge.Result, error) {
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

func TestMCPTellsTheLevelOfEachTool(t *testing.T) {
	t.Parallel()

	client := connect(t, "2026-07-28", maintainer, func(context.Context, mcpbridge.Request) (mcpbridge.Result, error) {
		return mcpbridge.Result{}, nil
	})

	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	tools := map[any][]string{}
	for _, tool := range listed.Tools {
		tools[tool.Meta[accessMetaKey]] = append(tools[tool.Meta[accessMetaKey]], tool.Name)
	}

	want := map[any][]string{"read": readTools(), "backup": {"audit", "logs", "plan"}}
	if !maps.EqualFunc(tools, want, slices.Equal) {
		t.Errorf("tools by their level = %v; want %v", tools, want)
	}
}

func TestMCPOffersNothingBelowTheToolLevels(t *testing.T) {
	t.Parallel()

	client := connect(t, "2026-07-28", "", func(context.Context, mcpbridge.Request) (mcpbridge.Result, error) {
		t.Error("a tool ran without access")

		return mcpbridge.Result{}, nil
	})

	listed, err := client.ListTools(t.Context(), nil)
	if err != nil || len(listed.Tools) != 0 {
		t.Fatalf("tools without access = %+v, %v", listed, err)
	}
}
