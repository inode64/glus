package mcpbridge

import (
	"strings"
	"testing"
)

func TestTextCredentialsInJSONLogsAndEscapedQuotes(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		`INFO {"password":"hidden value"} after`,
		`INFO {"api-key":"hidden-value"} after`,
		`password="before \"hidden value" after`,
		`secret='before \'hidden value' after`,
	} {
		output := testPolicy().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("incomplete credential redaction: %q -> %q", input, output)
		}
	}
}

func TestStructuredHyphenatedAPIKeyIsRedacted(t *testing.T) {
	t.Parallel()

	data := map[string]any{"API-KEY": "hidden-value", "message": "available"}

	result := testPolicy().scrubValue(data)
	if data["API-KEY"] != "[REDACTED]" || data["message"] != "available" {
		t.Fatalf("credential or message filtered incorrectly: %v", result)
	}
}

func TestLiteralRedactionsDoNotRewriteTheirReplacements(t *testing.T) {
	t.Parallel()

	policy := testPolicy()

	policy.Redact = []string{"E", "E", "REDACTED"}
	if output := policy.scrub("E"); output != "[REDACTED]" {
		t.Fatalf("replacement was filtered again: %q", output)
	}
}

func TestLiteralRedactionsPreferTheCompleteValue(t *testing.T) {
	t.Parallel()

	for _, values := range [][]string{
		{"private", redactedLiteral}, {redactedLiteral, "private"},
	} {
		policy := testPolicy()
		policy.Redact = values
		originalOrder := strings.Join(values, "\n")

		output := policy.scrub("private-value and private")
		if output != "[REDACTED] and [REDACTED]" {
			t.Errorf("overlapping literals %v left part of a value: %q", values, output)
		}

		if strings.Join(policy.Redact, "\n") != originalOrder {
			t.Fatal("redaction changed the policy")
		}
	}
}
