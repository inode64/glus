package mcpbridge

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"github.com/inode64/glus/internal/cli"
)

// Result preserves diagnostic exit codes: 1 is a finding, while 2 and 3 mean the query failed or was incomplete.
type Result struct {
	Data        any    `json:"data,omitempty"`
	Text        string `json:"text,omitempty"`
	Diagnostics string `json:"diagnostics,omitempty"`
	ExitCode    int    `json:"exit_code"`
	Truncated   bool   `json:"truncated"`
}

var (
	credentials = regexp.MustCompile(
		`(?i)["']?\b(password|passwd|token|secret|api[_-]?key|authorization)["']?([ \t]*[:=][ \t]*|[ \t]+)` +
			`("(?:\\[^\r\n]|[^"\\\r\n])*"|'(?:\\[^\r\n]|[^'\\\r\n])*'|[^\s,;]+)`,
	)
	authorization  = regexp.MustCompile(`(?i)\bauthorization[ \t]*[:=][ \t]*[^\r\n]*`)
	urlCredentials = regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`)
	privateKey     = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?(-----END [^-]*PRIVATE KEY-----|$)`)
	credentialURLs = regexp.MustCompile(`https://(hooks\.slack\.com/services/|[^/\s]+/ping/)[^\s"'<>]+`)
)

func (p Policy) scrub(text string) string {
	text = privateKey.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = authorization.ReplaceAllString(text, "authorization=[REDACTED]")
	text = credentials.ReplaceAllString(text, "$1=[REDACTED]")
	text = urlCredentials.ReplaceAllString(text, "${1}[REDACTED]@")

	text = credentialURLs.ReplaceAllString(text, "[REDACTED URL]")
	for _, value := range p.Redact {
		text = strings.ReplaceAll(text, value, "[REDACTED]")
	}

	return strings.Map(func(char rune) rune {
		if unicode.IsControl(char) && char != '\n' && char != '\t' {
			return -1
		}

		return char
	}, text)
}

func (p Policy) scrubValue(value any) any {
	switch item := value.(type) {
	case string:
		return p.scrub(item)
	case []any:
		for index := range item {
			item[index] = p.scrubValue(item[index])
		}
	case map[string]any:
		delete(item, "host")

		for key, field := range item {
			switch strings.ToLower(key) {
			case "password", "passwd", "token", "secret", "api_key", "api-key", "apikey", "authorization":
				item[key] = "[REDACTED]"
			default:
				item[key] = p.scrubValue(field)
			}
		}
	}

	return value
}

// limitedBuffer discards oversized output whole: a truncated credential could evade redaction.
type limitedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(content []byte) (int, error) {
	if len(content) > b.limit-b.buffer.Len() {
		b.exceeded = true
	}

	if !b.exceeded {
		_, _ = b.buffer.Write(content) //nolint:errcheck // bytes.Buffer.Write always succeeds.
	}

	return len(content), nil
}

func (p Policy) result(status int, stdout, stderr *limitedBuffer) Result {
	result := Result{ExitCode: status, Data: nil, Text: "", Diagnostics: "", Truncated: false}
	if stdout.exceeded || stderr.exceeded {
		result.ExitCode, result.Truncated = cli.ExitIncomplete, true
		result.Diagnostics = "Output exceeded the configured limit; narrow the query."

		return result
	}

	decoder := json.NewDecoder(bytes.NewReader(stdout.buffer.Bytes()))
	decoder.UseNumber()

	var data any
	if json.Valid(stdout.buffer.Bytes()) && decoder.Decode(&data) == nil {
		result.Data = p.scrubValue(data)
	} else {
		result.Text = p.scrub(stdout.buffer.String())
	}

	result.Diagnostics = p.scrub(stderr.buffer.String())

	return result
}
