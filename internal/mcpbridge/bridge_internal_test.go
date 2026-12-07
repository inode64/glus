package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
)

const (
	redactedLiteral = "private-value"
	nullJSON        = "null"
)

func testPolicy() Policy {
	return Policy{
		Tools:  []string{doctorTool, securityTool, statusTool, queryTool, historyTool, logsTool, auditTool, planTool},
		Redact: []string{redactedLiteral}, TimeoutSeconds: defaultTimeout, MaxOutputBytes: defaultOutput,
	}
}

func TestRequestsHaveFixedCommands(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		tool string
		args string
		want []string
	}{
		{doctorTool, `{}`, []string{doctorTool, jsonFlag}},
		{auditTool, `{}`, []string{auditTool, jsonFlag}},
		{securityTool, `{}`, []string{securityTool, jsonFlag}},
		{statusTool, `{}`, []string{statusTool}},
		{
			queryTool, `{"question":"uses","target":"sys-apps/portage"}`,
			[]string{queryTool, jsonFlag, "uses", "sys-apps/portage"},
		},
		{
			queryTool, `{"question":"belongs","target":"/usr/bin/file with spaces"}`,
			[]string{queryTool, jsonFlag, "belongs", "/usr/bin/file with spaces"},
		},
		{historyTool, `{}`, []string{historyTool, jsonFlag, "--since", "7d"}},
		{
			logsTool, `{"run":"run-20261207T010203Z-42","step":"standalone"}`,
			[]string{logsTool, "run-20261207T010203Z-42", "standalone"},
		},
		{planTool, `{"scope":"world"}`, []string{updateCommand, "--plan", "--color=false", "--world"}},
	} {
		request, err := ParseArguments(test.tool, json.RawMessage(test.args))
		if err != nil {
			t.Fatal(err)
		}

		got, err := request.Command()
		if err != nil || !slices.Equal(got, test.want) {
			t.Fatalf("%s: %v, %v; want %v", test.tool, got, err, test.want)
		}
	}
}

func TestRequestsRejectExpandedAuthority(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ tool, args string }{
		{updateCommand, `{}`},
		{"clean", `{}`},
		{doctorTool, `{"root":"/tmp"}`},
		{doctorTool, `{"env":{"PATH":"/tmp"}}`},
		{doctorTool, nullJSON},
		{queryTool, `{"question":"uses","target":"--root=/tmp"}`},
		{queryTool, `{"question":"files","target":"x; id"}`},
		{queryTool, `{"question":"belongs","target":"relative"}`},
		{queryTool, `{"question":"uses"}`},
		{queryTool, `{"question":"uses","target":42}`},
		{logsTool, `{"run":"../../etc/shadow"}`},
		{logsTool, `{"run":"--help"}`},
		{logsTool, `{"step":"-1"}`},
		{logsTool, `{"step":"1\n2"}`},
		{planTool, `{"scope":"world","pretend":"false"}`},
		{historyTool, `{"since":"10000d"}`},
		{doctorTool, strings.Repeat(" ", MaxRequest+1)},
	} {
		_, err := ParseArguments(test.tool, json.RawMessage(test.args))
		if err == nil {
			t.Fatalf("accepted %s %s", test.tool, test.args)
		}
	}
}

func TestPolicyDefaultsAndFailures(t *testing.T) {
	t.Parallel()
	name := filepath.Join(t.TempDir(), "policy.json")

	policy, err := loadPolicy(name, false)
	if err != nil || !policy.Allows(doctorTool) || policy.Allows(logsTool) || policy.Allows(planTool) ||
		policy.Allows(auditTool) {
		t.Fatalf("defaults = %+v, %v", policy, err)
	}

	_, err = loadPolicy(name, true)
	if err == nil {
		t.Fatal("elevation accepted a missing policy")
	}

	for _, content := range []string{
		`{"tools":["` + updateCommand + `"]}`, `{"tools":["doctor","doctor"]}`, `{"timeout_seconds":0}`,
		`{"max_output_bytes":99999999}`, `{"redact":[""]}`, `{"unknown":true}`, `{} {}`, nullJSON,
	} {
		err = os.WriteFile(name, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		_, err = loadPolicy(name, false)
		if err == nil {
			t.Fatalf("accepted policy %s", content)
		}
	}

	err = os.WriteFile(name, []byte(`{"tools":["logs"],"timeout_seconds":5}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	policy, err = loadPolicy(name, false)
	if err != nil || !policy.Allows(logsTool) || policy.Allows(doctorTool) {
		t.Fatalf("custom policy = %+v, %v", policy, err)
	}

	_, err = loadPolicy(name, true)
	if err == nil {
		t.Fatal("elevation trusted a policy below a writable temporary directory")
	}
}

func TestHelperRejectsBeforeExecuting(t *testing.T) {
	t.Parallel()

	policy := testPolicy()
	policy.Tools = []string{doctorTool}

	for _, content := range []string{
		`{"tool":"logs","arguments":{}}`, `{"tool":"` + updateCommand + `","arguments":{}}`,
		`{"tool":"doctor","arguments":{"env":"anything"}}`, `{"tool":"doctor","command":"id"}`,
		`{"tool":"doctor"} {"tool":"doctor"}`, strings.Repeat("x", MaxRequest+1),
	} {
		var stdout, stderr bytes.Buffer

		status := serveHelper(
			t.Context(),
			policy,
			"/must-not-execute",
			io.NopCloser(strings.NewReader(content)),
			&stdout,
			&stderr,
		)
		if status != cli.ExitUsage || stdout.Len() != 0 {
			t.Fatalf("request %q: status %d, stdout %q, stderr %q", content, status, &stdout, &stderr)
		}
	}
}

func TestOutputFiltersSecretsAndDropsOversizedResponses(t *testing.T) {
	t.Parallel()

	policy := testPolicy()
	stdout := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}
	stderr := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}
	content := `{"host":"private-host","password":"hidden-json-value","items":["token=hidden-token",` +
		`"private-value","https://user:pass@example.org/"]}`

	_, err := io.WriteString(stdout, content)
	if err != nil {
		t.Fatal(err)
	}

	result := policy.result(cli.ExitFound, stdout, stderr)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	for _, secret := range []string{"private-host", "hidden-json-value", "hidden-token", redactedLiteral, "user:pass"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("disclosed %s in %s", secret, encoded)
		}
	}

	if result.ExitCode != cli.ExitFound || result.Data == nil {
		t.Fatalf("lost structured finding: %+v", result)
	}

	_, err = io.WriteString(stdout, strings.Repeat("x", defaultOutput))
	if err != nil {
		t.Fatal(err)
	}

	result = policy.result(0, stdout, stderr)
	if !result.Truncated || result.ExitCode != cli.ExitIncomplete || result.Data != nil || result.Text != "" {
		t.Fatalf("oversized result = %+v", result)
	}
}

func TestDiagnosticEnvironmentAndCancellation(t *testing.T) {
	t.Setenv("BASH_ENV", "/must-not-read")
	t.Setenv("GLUS_BEFORE_SYNC", "must-not-run")
	t.Setenv("ETCDIR", "/must-not-use")

	status, out, _, err := process(
		t.Context(),
		"/bin/sh",
		[]string{"-c", "env; exit 1"},
		nil,
		defaultOutput,
		syscall.SIGKILL,
	)
	if err != nil || status != cli.ExitFound || strings.Contains(out.buffer.String(), "must-not") {
		t.Fatalf("environment: status %d, error %v, output %s", status, err, out.buffer.String())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()

	started := time.Now()

	status, _, _, err = process(ctx, "/bin/sh", []string{"-c", "sleep 30 & wait"}, nil, defaultOutput, syscall.SIGKILL)
	if !errors.Is(err, context.DeadlineExceeded) || status != cli.ExitIncomplete ||
		time.Since(started) > 5*time.Second {
		t.Fatalf("cancellation: status %d, error %v, duration %s", status, err, time.Since(started))
	}
}

func TestCallOnlyStartsTheHelper(t *testing.T) {
	t.Parallel()
	binary := fakeprogram.Write(t, t.TempDir(), "glus", `[ "$#" = 1 ] && [ "$1" = mcp-helper ] || exit 2
read -r request
case "$request" in *'"tool":"status"'*) ;; *) exit 2 ;; esac
printf '%s\n' '{"exit_code":1,"text":"running","truncated":false}'`)

	result, err := Call(t.Context(), Request{Tool: statusTool, Arguments: nil}, testPolicy(), binary, false)
	if err != nil || result.ExitCode != cli.ExitFound || result.Text != "running" {
		t.Fatalf("helper = %+v, %v", result, err)
	}
}

func TestHelperReturnsFilteredFindings(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("the privileged helper requires the real policy, lock and syslog; tested here without elevation")
	}

	binary := fakeprogram.Write(
		t,
		t.TempDir(),
		"glus",
		`[ "$#" = 2 ] && [ "$1" = doctor ] && [ "$2" = --json ] || exit 2
printf '%s\n' '{"host":"private-host","attention":1,"message":"private-value"}'
exit 1`,
	)

	var stdout, stderr bytes.Buffer

	status := serveHelper(t.Context(), testPolicy(), binary,
		io.NopCloser(strings.NewReader(`{"tool":"doctor","arguments":{}}`)), &stdout, &stderr)

	var result Result

	err := json.Unmarshal(stdout.Bytes(), &result)
	if status != cli.ExitOK || err != nil || result.ExitCode != cli.ExitFound {
		t.Fatalf("helper = %d, %v, %s; %s", status, err, &stdout, &stderr)
	}

	if strings.Contains(stdout.String(), "private-") {
		t.Fatalf("unfiltered output: %s", &stdout)
	}
}

func TestHelperStopsReadingAnAbandonedRequest(t *testing.T) {
	t.Parallel()

	input, output := io.Pipe()
	defer output.Close() //nolint:errcheck // Only closes the test pipe.

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var stdout, stderr bytes.Buffer

	status := serveHelper(ctx, testPolicy(), "/must-not-execute", input, &stdout, &stderr)
	if status != cli.ExitIncomplete || stdout.Len() != 0 {
		t.Fatalf("cancelled input = %d, %s; %s", status, &stdout, &stderr)
	}
}

func FuzzRequestCommand(f *testing.F) {
	f.Add(queryTool, `{"question":"uses","target":"sys-apps/portage"}`)
	f.Add(planTool, `{"scope":"world"}`)
	f.Add(logsTool, `{"run":"../../etc/shadow"}`)
	f.Fuzz(func(t *testing.T, tool, args string) {
		request, err := ParseArguments(tool, json.RawMessage(args))
		if err != nil {
			return
		}

		command, err := request.Command()
		if err != nil || len(command) == 0 {
			t.Fatalf("validated request did not produce a command: %v", err)
		}

		if command[0] == updateCommand && !slices.Contains(command, "--plan") {
			t.Fatalf("request can execute maintenance: %v", command)
		}

		if slices.Contains(command, "--root") || slices.Contains(command, "--log-dir") {
			t.Fatalf("request changes the inspected system: %v", command)
		}
	})
}

func TestTextCredentialsIncludeWholeValues(t *testing.T) {
	t.Parallel()

	policy := testPolicy()
	for _, input := range []string{
		"Authorization: Bearer hidden value", "authorization=Basic hidden-value",
		`password="hidden value"`, "secret='hidden value'", "token=hidden-value",
	} {
		output := policy.scrub(input)
		if strings.Contains(output, "hidden") || strings.Contains(output, "value") {
			t.Errorf("incomplete redaction: %q -> %q", input, output)
		}
	}
}

func TestCallLetsTheHelperCleanUpOnCancellation(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	marker := filepath.Join(directory, "cleanup")
	binary := fakeprogram.Write(t, directory, "glus", `trap 'printf cleaned > "`+marker+`"; exit 0' TERM
while :; do sleep 1; done`)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	_, err := Call(ctx, Request{Tool: statusTool, Arguments: nil}, testPolicy(), binary, false)
	if err == nil {
		t.Fatal("cancelled call succeeded")
	}

	content, err := os.ReadFile(marker) //nolint:gosec // Test-owned path below t.TempDir.
	if err != nil || string(content) != "cleaned" {
		t.Fatalf("helper was killed before cleanup: %q, %v", content, err)
	}
}
