package mcpcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/mcpbridge"
	"github.com/inode64/glus/internal/querycmd"
	"github.com/inode64/glus/portage/portagetest"
)

func TestMCPQueryListsAndFiltersInstalledPackages(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.Installed("app-misc/selected-1", "0", nil)
	tree.Installed("app-misc/other-2", "1", nil)

	client := connect(t, "2026-07-28", helpdesk, func(ctx context.Context, request mcpbridge.Request) (
		mcpbridge.Result, error,
	) {
		command, err := request.Command(tree.Dir)
		if err != nil {
			return mcpbridge.Result{}, err
		}

		var stdout, stderr bytes.Buffer

		status := querycmd.Run(ctx, append([]string{rootFlag, tree.Dir}, command[1:]...), &stdout, &stderr)

		var data any

		err = json.Unmarshal(stdout.Bytes(), &data)
		if err != nil {
			return mcpbridge.Result{}, fmt.Errorf("decode query JSON: %w", err)
		}

		return mcpbridge.Result{
			ExitCode:    status,
			Data:        data,
			Text:        "",
			Diagnostics: stderr.String(),
			Truncated:   false,
		}, nil
	})

	for _, packages := range []string{"", "selected"} {
		args := map[string]string{"question": "list"}
		if packages != "" {
			args[packagesParam] = packages
		}

		result, err := client.CallTool(
			t.Context(),
			&mcp.CallToolParams{ //nolint:exhaustruct_v5 // No optional metadata.
				Name: "query", Arguments: args,
			},
		)
		if err != nil || result.IsError {
			t.Fatalf("MCP query list: %+v, %v", result, err)
		}

		assertQueryPackages(t, result.StructuredContent, packages == "")
	}
}

func assertQueryPackages(t *testing.T, data any, all bool) {
	t.Helper()

	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}

	var result mcpbridge.Result

	err = json.Unmarshal(encoded, &result)
	if err != nil || result.ExitCode != cli.ExitOK || !strings.Contains(string(encoded), "app-misc/selected-1") ||
		strings.Contains(string(encoded), "app-misc/other-2") != all {
		t.Fatalf("query list, all %v: %s, %v", all, encoded, err)
	}
}
