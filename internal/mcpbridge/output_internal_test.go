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

func TestProseAboutCredentialsIsKept(t *testing.T) {
	t.Parallel()

	// The texts of audit name passwords without giving one.
	for _, input := range []string{
		"every account has a strong password or none that logs in",
		"lock the account with passwd -l NAME",
		"alice: its password is in /etc/passwd",
	} {
		if output := testPolicy().scrub(input); output != input {
			t.Errorf("prose rewritten: %q -> %q", input, output)
		}
	}

	for _, input := range []string{
		"mysqldump --password hidden after", "tool -token 'hidden value' after", "--api-key=hidden after",
	} {
		output := testPolicy().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("option value not redacted: %q -> %q", input, output)
		}
	}
}

func TestNotificationURLsAreRedacted(t *testing.T) {
	t.Parallel()

	// status shows the command line of a run, with the URLs its options give.
	for _, input := range []string{
		"pid 4242, /usr/sbin/glus update --healthchecks https://hc-ping.com/0f1e2d3c-hidden after",
		"glus update --healthchecks=https://hc-ping.com/PINGKEY/hidden-slug after",
		"glus update --healthchecks http://hc.example.org/ping/hidden after",
		"glus update --healthchecks https://monitor.example.org/check/hidden after",
		"glus update --slack-webhook https://hooks.example.org/hidden after",
		"update: https://hc-ping.com/hidden after",
	} {
		output := testPolicy().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("notification URL not redacted: %q -> %q", input, output)
		}
	}
}

func TestStructuredHyphenatedAPIKeyIsRedacted(t *testing.T) {
	t.Parallel()

	data := map[string]any{"API-KEY": "hidden-value", "db_password": "hidden", "message": "available"}

	result := testPolicy().scrubValue(data)
	if data["API-KEY"] != redacted || data["db_password"] != redacted || data["message"] != "available" {
		t.Fatalf("credential or message filtered incorrectly: %v", result)
	}
}

func TestCredentialNamesWithAPrefixAreRedacted(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"DB_PASSWORD=hidden after", "export GITHUB_TOKEN=hidden after", "AWS_SECRET_ACCESS_KEY=hidden after",
		`{"db_password":"hidden"} after`, "'dbpassword' => 'hidden', after", "smtp-password: hidden after",
	} {
		output := testPolicy().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("credential not redacted: %q -> %q", input, output)
		}
	}
}

func TestLiteralRedactionsDoNotRewriteTheirReplacements(t *testing.T) {
	t.Parallel()

	policy := testPolicy()

	policy.Redact = []string{"E", "E", "REDACTED"}
	if output := policy.scrub("E"); output != redacted {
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
