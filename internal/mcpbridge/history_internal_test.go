package mcpbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/internal/historycmd"
)

func TestHistoryRequestsUseCLIOptionsAndDefaults(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

	for _, test := range []struct {
		raw   string
		flags []string
	}{
		{`{}`, nil},
		{`{"since":"10000d","until":"yesterday"}`, []string{"--since=10000d", "--until=yesterday"}},
		{
			`{"date":"3 days ago","date_end":"today","t":"true"}`,
			[]string{"--date=3 days ago", "--date=today", "--t=true"},
		},
		{
			`{"limit":"20","reverse":"true","packages":"electron-bin =dev-lang/rust-1.90.0"}`,
			[]string{"--limit=20", "--reverse=true", "--", "electron-bin", "=dev-lang/rust-1.90.0"},
		},
		{
			`{"last":"true","autoclean":"true","average":"true"}`,
			[]string{"--last=true", "--autoclean=true", "--average=true"},
		},
		{`{"predict":"true","packages":"*electron*"}`, []string{"--predict=true", "--", "*electron*"}},
		{`{"running":"true","c":"true","t":"true"}`, []string{"--running=true", "--t=true", "--c=true"}},
		{`{"ct":"true"}`, []string{"--ct=true"}},
		{`{"tc":"true"}`, []string{"--tc=true"}},
		{`{"limit":"0","reverse":"false","c":"false"}`, []string{"--limit=0", "--reverse=false", "--c=false"}},
	} {
		request, err := ParseArguments(historyTool, json.RawMessage(test.raw), gentoo)
		if err != nil {
			t.Fatalf("%s: %v", test.raw, err)
		}

		command, err := request.Command(gentoo)

		want := append([]string{historyTool, jsonFlag}, test.flags...)
		if err != nil || !slices.Equal(command, want) {
			t.Fatalf("%s: %q, %v; want %q", test.raw, command, err, want)
		}
	}
}

func TestHistoryRejectsInvalidCombinationsBeforeExecution(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

	for _, raw := range []string{
		`{"date_end":"today"}`, `{"date":"today","since":"7d"}`, `{"date":"today","until":"now"}`,
		`{"date":"2026-12-09","date_end":"2026-12-01"}`, `{"since":"tomorrowish"}`,
		`{"limit":"-1"}`, `{"limit":"1.5"}`, `{"limit":"99999999999999999999"}`, `{"limit":20}`,
		`{"reverse":true}`, `{"reverse":"yes"}`, `{"average":"true","limit":"1"}`,
		`{"running":"true","reverse":"true"}`, `{"c":"true","running":"false"}`,
		`{"ct":"true","tc":"false"}`, `{"average":"true","predict":"true","packages":"gcc"}`,
		`{"predict":"true"}`, `{"predict":"true","packages":"-"}`,
		`{"packages":"gcc:14"}`, `{"packages":"gcc::gentoo"}`, `{"packages":"   "}`,
		`{"packages":"gcc --root=/tmp"}`, `{"packages":"gcc; id"}`, `{"packages":"gcc\nclang"}`,
		`{"root":"/tmp"}`, `{"log":"/etc/shadow"}`, `{"json":"false"}`, `{"env":"HOME=/tmp"}`,
	} {
		var args map[string]string
		if json.Unmarshal([]byte(raw), &args) == nil {
			_, err := (Request{Tool: historyTool, Arguments: args, Client: ""}).Command(gentoo)
			if err == nil {
				t.Errorf("helper accepted %s", raw)
			}
		}

		_, err := ParseArguments(historyTool, json.RawMessage(raw), gentoo)
		if err == nil {
			t.Errorf("MCP accepted %s", raw)
		}
	}
}

func TestHistorySharesCLIValidation(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

	for _, flags := range [][]string{
		{"--date=today", "--since=7d"},
		{"--limit=-1"},
		{"--running=true", "--reverse=true"},
		{"--predict=true"},
		{"--since=2026-12-09", "--until=2026-12-01"},
	} {
		args := map[string]string{}

		for _, flag := range flags {
			name, value, _ := strings.Cut(strings.TrimPrefix(flag, "--"), "=")
			args[name] = value
		}

		_, err := (Request{Tool: historyTool, Arguments: args, Client: ""}).Command(gentoo)

		cliErr := historycmd.Validate(append([]string{"--root=" + gentoo}, flags...))
		if err == nil || cliErr == nil || !strings.HasSuffix(err.Error(), cliErr.Error()) {
			t.Errorf("%q: MCP %v, CLI %v", flags, err, cliErr)
		}
	}
}

func TestHelperExecutesValidatedHistoryArguments(t *testing.T) {
	t.Parallel()

	binary := fakeprogram.Write(t, t.TempDir(), "glus", `printf '%s\n' "$@"`)
	input := `{"tool":"history","arguments":{"date":"3 days ago","limit":"20","reverse":"true",` +
		`"packages":"dev-util/electron-bin dev-lang/rust"}}`

	var stdout, stderr bytes.Buffer

	status := serveHelper(t.Context(), testPolicy(), binary, io.NopCloser(strings.NewReader(input)), &stdout, &stderr)

	var result Result

	err := json.Unmarshal(stdout.Bytes(), &result)

	want := "history\n--json\n--date=3 days ago\n--limit=20\n--reverse=true\n--\n" +
		"dev-util/electron-bin\ndev-lang/rust\n"
	if status != cli.ExitOK || err != nil || result.Text != want || stderr.Len() != 0 {
		t.Fatalf("helper = %d, %+v, %v, %s", status, result, err, stderr.String())
	}
}
