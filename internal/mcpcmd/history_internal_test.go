package mcpcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/mcpbridge"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	historyTool   = "history"
	trueArgument  = "true"
	packagesParam = "packages"
	firstPackage  = "first"
)

const historyLog = `1700000100: Started emerge on: Nov 14, 2023 22:15:00
1700000110:  >>> emerge (1 of 2) app-misc/first-1 to /
1700000120:  ::: completed emerge (1 of 2) app-misc/first-1 to /
1700000130:  >>> emerge (2 of 2) app-misc/second-2 to /
1700000140:  ::: completed emerge (2 of 2) app-misc/second-2 to /
1700000141:  *** terminating.
`

func historyCaller(t *testing.T, dir string) caller {
	t.Helper()

	return func(ctx context.Context, request mcpbridge.Request) (mcpbridge.Result, error) {
		command, err := request.Command(dir)
		if err != nil {
			return mcpbridge.Result{}, err
		}

		var stdout, stderr bytes.Buffer

		status := historycmd.Run(ctx, append([]string{rootFlag, dir}, command[1:]...), &stdout, &stderr)

		var data any

		err = json.Unmarshal(stdout.Bytes(), &data)
		if err != nil {
			return mcpbridge.Result{}, fmt.Errorf("decode history JSON: %w", err)
		}

		return mcpbridge.Result{
			ExitCode: status, Data: data, Text: "", Diagnostics: stderr.String(), Truncated: false,
		}, nil
	}
}

func TestMCPHistoryMatchesCLIResults(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	tree.File("/var/log/emerge.log", historyLog)
	client := connect(t, "2026-07-28", helpdesk, historyCaller(t, tree.Dir))

	for _, test := range []struct {
		args  map[string]string
		flags []string
	}{
		{map[string]string{}, nil},
		{map[string]string{"limit": "1", "reverse": trueArgument}, []string{"--limit", "1", "--reverse"}},
		{
			map[string]string{packagesParam: "first second", "date": "2023-11-14", "date_end": "2023-11-15"},
			[]string{"--date", "2023-11-14", "--date", "2023-11-15", firstPackage, "second"},
		},
		{map[string]string{"average": trueArgument, packagesParam: firstPackage}, []string{"--average", firstPackage}},
		{map[string]string{"predict": trueArgument, packagesParam: firstPackage}, []string{"--predict", firstPackage}},
		{map[string]string{"c": trueArgument, "t": trueArgument}, []string{"-c", "-t"}},
	} {
		assertHistoryResult(t, tree.Dir, client, test.args, test.flags)
	}
}

func assertHistoryResult(t *testing.T, dir string, client *mcp.ClientSession, args map[string]string, flags []string) {
	t.Helper()

	result, err := client.CallTool(t.Context(), &mcp.CallToolParams{ //nolint:exhaustruct_v5 // No optional metadata.
		Name: historyTool, Arguments: args,
	})
	if err != nil || result.IsError {
		t.Fatalf("MCP history %v: %+v, %v", args, result, err)
	}

	var stdout, stderr bytes.Buffer

	status := historycmd.Run(t.Context(), append([]string{rootFlag, dir, "--json"}, flags...), &stdout, &stderr)

	var expected any

	err = json.Unmarshal(stdout.Bytes(), &expected)
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}

	var actual mcpbridge.Result

	err = json.Unmarshal(encoded, &actual)
	if err != nil || actual.ExitCode != status || !reflect.DeepEqual(actual.Data, expected) {
		t.Fatalf("MCP/CLI mismatch: %+v, CLI %s, %v", actual, stdout.String(), err)
	}
}

func TestMCPHistoryRejectsInvalidOptionsWithoutCallingTheHelper(t *testing.T) {
	t.Parallel()

	client := connect(t, "2026-07-28", helpdesk, func(context.Context, mcpbridge.Request) (mcpbridge.Result, error) {
		t.Error("invalid history request reached the helper")

		return mcpbridge.Result{}, nil
	})
	for _, args := range []map[string]string{
		{"limit": "-1"},
		{"c": trueArgument, "reverse": trueArgument},
		{"date_end": "today"},
		{"root": "/tmp"},
		{"log": "/etc/shadow"},
		{packagesParam: "--root=/tmp"},
	} {
		result, err := client.CallTool(
			t.Context(),
			&mcp.CallToolParams{ //nolint:exhaustruct_v5 // No optional metadata.
				Name: historyTool, Arguments: args,
			},
		)
		if err == nil && !result.IsError {
			t.Errorf("accepted %v", args)
		}
	}
}
