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
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	redactedLiteral = "private-value"
	nullJSON        = "null"
	helpdesk        = "helpdesk"
)

func testPolicy() Policy {
	return Policy{
		Clients: nil, Redact: []string{redactedLiteral}, Access: LevelAdmin, TimeoutSeconds: defaultTimeout,
		MaxOutputBytes: defaultOutput,
	}
}

// clientPolicy offers nothing without a client, and the client helpdesk the level read.
func clientPolicy() Policy {
	read, none := LevelRead, LevelNone
	policy := testPolicy()
	policy.Access = LevelNone
	policy.Clients = map[string]Client{helpdesk: {Access: &read}, "nobody": {Access: &none}}

	return policy
}

// gentooTree is a system that Portage keeps, whose atoms and options the requests are checked for.
func gentooTree(tb testing.TB) string {
	tb.Helper()

	dir := tb.TempDir()
	vdbtest.Dir(tb, dir, "/var/db/pkg")

	return dir
}

// debianTree is a system that dpkg keeps.
func debianTree(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")

	return dir
}

// planWith is the command of the plan tool with the options of scope.
func planWith(scope ...string) []string {
	return append([]string{updateCommand, "--plan", "--color=false"}, scope...)
}

func TestRequestsHaveFixedCommands(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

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
			[]string{queryTool, jsonFlag, "uses", "--", "sys-apps/portage"},
		},
		{
			queryTool, `{"question":"belongs","target":"/usr/bin/file with spaces"}`,
			[]string{queryTool, jsonFlag, "belongs", "--", "/usr/bin/file with spaces"},
		},
		{historyTool, `{}`, []string{historyTool, jsonFlag}},
		{
			logsTool, `{"run":"run-20261207T010203Z-42","step":"standalone"}`,
			[]string{logsTool, "run-20261207T010203Z-42", "standalone"},
		},
		{planTool, `{"scope":"world"}`, planWith("--world")},
		{planTool, `{}`, planWith("--security")},
	} {
		request, err := ParseArguments(test.tool, json.RawMessage(test.args), gentoo)
		if err != nil {
			t.Fatal(err)
		}

		got, err := request.Command(gentoo)
		if err != nil || !slices.Equal(got, test.want) {
			t.Fatalf("%s: %v, %v; want %v", test.tool, got, err, test.want)
		}
	}
}

func TestRequestsFollowDebian(t *testing.T) {
	t.Parallel()

	debian := debianTree(t)

	for _, test := range []struct {
		tool, args string
		want       []string
	}{
		{planTool, `{}`, planWith()},
		{
			queryTool, `{"question":"depends","packages":"postgresql-16 libc6:i386 lib*"}`,
			[]string{queryTool, jsonFlag, "depends", "--", "postgresql-16", "libc6:i386", "lib*"},
		},
		{
			historyTool, `{"last":"true","packages":"gcc-14"}`,
			[]string{historyTool, jsonFlag, "--last=true", "--", "gcc-14"},
		},
		{planTool, `{"scope":"world"}`, nil},
		{queryTool, `{"question":"uses","target":"libc6"}`, nil},
		{historyTool, `{"predict":"true","packages":"gcc-14"}`, nil},
		{historyTool, `{"average":"true"}`, nil},
		{historyTool, `{"running":"true"}`, nil},
		{historyTool, `{"autoclean":"true"}`, nil},
	} {
		request, err := ParseArguments(test.tool, json.RawMessage(test.args), debian)
		if test.want == nil {
			if err == nil {
				t.Errorf("%s %s: accepted on Debian", test.tool, test.args)
			}

			continue
		}

		got, commandErr := request.Command(debian)
		if err != nil || commandErr != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s %s: %q, %v, %v; want %q", test.tool, test.args, got, err, commandErr, test.want)
		}
	}
}

func TestPolicyFollowsTheDistribution(t *testing.T) {
	t.Parallel()

	for root, want := range map[string]string{
		gentooTree(t): "/etc/portage/glus-mcp.json",
		debianTree(t): "/etc/glus/glus-mcp.json",
	} {
		if got := policyPath(root); got != want {
			t.Errorf("policy of %s = %s; want %s", root, got, want)
		}
	}
}

func TestRequestsRejectExpandedAuthority(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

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
		{historyTool, `{"since":"999999999999999999999d"}`},
		{doctorTool, strings.Repeat(" ", MaxRequest+1)},
		{historyTool, `{"since":"7d"} {}`},
		{historyTool, `["7d"]`},
		{historyTool, `{"since":"7d","since":"1d"}`},
	} {
		_, err := ParseArguments(test.tool, json.RawMessage(test.args), gentoo)
		if err == nil {
			t.Fatalf("accepted %s %s", test.tool, test.args)
		}
	}
}

func TestPolicyDefaultsAndFailures(t *testing.T) {
	t.Parallel()
	name := filepath.Join(t.TempDir(), "policy.json")

	policy, err := loadPolicy(name, false)
	if err != nil || !policy.Allows("", doctorTool) || policy.Allows("", logsTool) || policy.Allows("", planTool) ||
		policy.Allows("", auditTool) {
		t.Fatalf("defaults = %+v, %v", policy, err)
	}

	_, err = loadPolicy(name, true)
	if err == nil {
		t.Fatal("elevation accepted a missing policy")
	}

	for _, content := range []string{
		`{"tools":["doctor"]}`, `{"access":"root"}`, `{"access":1}`, `{"access":null}`, `{"timeout_seconds":0}`,
		`{"max_output_bytes":99999999}`, `{"redact":[""]}`, `{"unknown":true}`, `{} {}`, nullJSON,
		`{"clients":{"helpdesk":{}}}`, `{"clients":{"helpdesk":{"access":null}}}`,
		`{"access":"none","access":"admin"}`, `{"Access":"admin"}`,
		`{"clients":{"helpdesk":{"access":"none"},"helpdesk":{"access":"admin"}}}`,
		`{"clients":{"Help Desk":{"access":"read"}}}`, `{"clients":{"helpdesk":{"access":"read","tools":[]}}}`,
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

	err = os.WriteFile(name, []byte(`{"access":"backup","timeout_seconds":5}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = loadPolicy(name, true)
	if err == nil {
		t.Fatal("elevation trusted a policy below a writable temporary directory")
	}
}

func TestPolicyLevelsAndClients(t *testing.T) {
	t.Parallel()
	name := filepath.Join(t.TempDir(), "policy.json")

	err := os.WriteFile(name, []byte(`{"access":"backup","timeout_seconds":5,
		"clients":{"helpdesk":{"access":"read"},"nobody":{"access":"none"},"root":{"access":"admin"}}}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	policy, err := loadPolicy(name, false)
	if err != nil || !policy.Names("nobody") || policy.Names("unknown") {
		t.Fatalf("custom policy = %+v, %v", policy, err)
	}

	for _, test := range []struct {
		client, tool string
		want         bool
	}{
		{"", logsTool, true},
		{"", updateCommand, false},
		{helpdesk, doctorTool, true},
		{helpdesk, logsTool, false},
		{"nobody", doctorTool, false},
		{"root", planTool, true},
		{"unknown", doctorTool, false},
	} {
		if policy.Allows(test.client, test.tool) != test.want {
			t.Errorf("client %q, tool %s: allowed %t", test.client, test.tool, !test.want)
		}
	}
}

func TestHelperRejectsBeforeExecuting(t *testing.T) {
	t.Parallel()

	policy := clientPolicy()

	for _, content := range []string{
		`{"tool":"doctor","arguments":{}}`, `{"tool":"doctor","arguments":{},"client":"nobody"}`,
		`{"tool":"doctor","arguments":{},"client":"unknown"}`, `{"tool":"logs","arguments":{},"client":"helpdesk"}`,
		`{"tool":"` + updateCommand + `","arguments":{},"client":"helpdesk"}`,
		`{"tool":"doctor","arguments":{"env":"anything"},"client":"helpdesk"}`,
		`{"tool":"doctor","command":"id","client":"helpdesk"}`, `{"tool":"doctor","client":42}`,
		`{"tool":"doctor","client":"helpdesk"} {"tool":"doctor"}`, strings.Repeat("x", MaxRequest+1),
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

	result, err := Call(t.Context(), Request{Tool: statusTool, Arguments: nil, Client: ""}, testPolicy(), binary, false)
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

	status := serveHelper(t.Context(), clientPolicy(), binary,
		io.NopCloser(strings.NewReader(`{"tool":"doctor","arguments":{},"client":"helpdesk"}`)), &stdout, &stderr)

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
	f.Add(queryTool, `{"question":"list","packages":"*electron* dev-lang/rust"}`)
	f.Add(planTool, `{"scope":"world"}`)
	f.Add(logsTool, `{"run":"../../etc/shadow"}`)
	f.Add(historyTool, `{"date":"yesterday","limit":"20","reverse":"true","packages":"electron-bin"}`)
	f.Add(historyTool, `{"date_end":"now","c":"true","packages":"--root=/tmp"}`)

	gentoo := gentooTree(f)

	f.Fuzz(func(t *testing.T, tool, args string) {
		request, err := ParseArguments(tool, json.RawMessage(args), gentoo)
		if err != nil {
			return
		}

		command, err := request.Command(gentoo)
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
		output := policy.scrubber().scrub(input)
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

	_, err := Call(ctx, Request{Tool: statusTool, Arguments: nil, Client: ""}, testPolicy(), binary, false)
	if err == nil {
		t.Fatal("cancelled call succeeded")
	}

	content, err := os.ReadFile(marker) //nolint:gosec // Test-owned path below t.TempDir.
	if err != nil || string(content) != "cleaned" {
		t.Fatalf("helper was killed before cleanup: %q, %v", content, err)
	}
}

func TestLoadPolicyRefusesDanglingSymlinkWhenUnprivileged(t *testing.T) {
	t.Parallel()

	link := filepath.Join(t.TempDir(), "glus-mcp.json")

	err := os.Symlink("/nonexistent/glus-mcp.json", link)
	if err != nil {
		t.Fatal(err)
	}

	_, err = loadPolicy(link, false)
	if err == nil {
		t.Fatal("loadPolicy accepted a dangling symlink as absent policy")
	}
}
