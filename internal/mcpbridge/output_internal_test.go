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
