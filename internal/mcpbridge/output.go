package mcpbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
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

// reply bounds the wire representation too: redaction and JSON escaping can enlarge a captured stream.
func (r *Result) reply() ([]byte, error) {
	encoded, err := json.Marshal(r)
	if err == nil && len(encoded) >= helperResponseLimit {
		*r = Result{
			Data: nil, Text: "", Diagnostics: "Encoded output exceeded the transport limit; narrow the query.",
			ExitCode: cli.ExitIncomplete, Truncated: true,
		}
		encoded, err = json.Marshal(r)
	}

	if err != nil {
		return nil, fmt.Errorf("encode diagnostic result: %w", err)
	}

	return append(encoded, '\n'), nil
}

const (
	replacementPairSize = 2
	redacted            = "[REDACTED]"
	// assignedValue is a quoted value, with its escapes, or a bare word.
	assignedValue = `("(?:\\[^\r\n]|[^"\\\r\n])*"|'(?:\\[^\r\n]|[^'\\\r\n])*'|[^\s,;]+)`
)

var (
	// An assignment names its value with ":", "=" or PHP's "=>"; after a blank, the next word of prose would be
	// taken for one. The name may add to the word, as DB_PASSWORD, GITHUB_TOKEN or dbpassword do.
	credentials = regexp.MustCompile(
		`(?i)["']?\b([a-z0-9_-]*?(?:password|passwd|token|secret|api[_-]?key|authorization)[a-z0-9_-]*)["']?` +
			`[ \t]*(?:=>|[:=])[ \t]*` + assignedValue,
	)
	// A command-line option, such as --password, gives its value as the next word too.
	credentialOptions = regexp.MustCompile(
		`(?i)(^|[\s"'])(--?[a-z0-9_-]*?(?:password|passwd|token|secret|api[_-]?key)[a-z0-9_-]*)[ \t]+` +
			assignedValue,
	)
	authorization  = regexp.MustCompile(`(?i)\bauthorization[ \t]*[:=][ \t]*[^\r\n]*`)
	urlCredentials = regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`)
	privateKey     = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?(-----END [^-]*PRIVATE KEY-----|$)`)
	// The ping URLs of Healthchecks, hosted or not, and Slack webhooks; any URL is a secret where glus takes one.
	credentialURLs = regexp.MustCompile(
		`https?://(hooks\.slack\.com/services/|hc-ping\.com/|[^/\s]+/ping/)[^\s"'<>]+`,
	)
	notificationOptions = regexp.MustCompile(`(--(?:healthchecks|slack-webhook)(?:[ \t]+|=))[^\s"'<>]+`)
)

func (p Policy) scrub(text string) string {
	text = privateKey.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = authorization.ReplaceAllString(text, "authorization=[REDACTED]")
	text = credentialOptions.ReplaceAllString(text, "${1}${2} [REDACTED]")
	text = credentials.ReplaceAllString(text, "$1=[REDACTED]")
	text = urlCredentials.ReplaceAllString(text, "${1}[REDACTED]@")

	text = notificationOptions.ReplaceAllString(text, "${1}[REDACTED URL]")
	text = credentialURLs.ReplaceAllString(text, "[REDACTED URL]")
	// Prefer complete values over their prefixes, and never scan a replacement marker again.
	values := slices.Clone(p.Redact)
	slices.SortFunc(values, func(left, right string) int { return len(right) - len(left) })

	replacements := make([]string, 0, replacementPairSize*len(values))
	for _, value := range values {
		replacements = append(replacements, value, redacted)
	}

	text = strings.NewReplacer(replacements...).Replace(text)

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
			if credentialKey(key) {
				item[key] = redacted
			} else {
				item[key] = p.scrubValue(field)
			}
		}
	}

	return value
}

// credentialKey tells whether a field names a credential, as password, db_password or SMTP-Token do.
func credentialKey(key string) bool {
	key = strings.ToLower(key)

	return slices.ContainsFunc([]string{
		"password", "passwd", "token", "secret", "apikey", "api_key", "api-key",
		"authorization",
	}, func(word string) bool { return strings.Contains(key, word) })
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
