package mcpbridge

import (
	"bytes"
	"encoding/json"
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
		output := testPolicy().scrubber().scrub(input)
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
		if output := testPolicy().scrubber().scrub(input); output != input {
			t.Errorf("prose rewritten: %q -> %q", input, output)
		}
	}

	for _, input := range []string{
		"mysqldump --password hidden after", "tool -token 'hidden value' after", "--api-key=hidden after",
	} {
		output := testPolicy().scrubber().scrub(input)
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
		output := testPolicy().scrubber().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("notification URL not redacted: %q -> %q", input, output)
		}
	}
}

func TestStructuredHyphenatedAPIKeyIsRedacted(t *testing.T) {
	t.Parallel()

	data := map[string]any{"API-KEY": "hidden-value", "db_password": "hidden", "message": "available"}

	result := testPolicy().scrubber().scrubValue(data)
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
		output := testPolicy().scrubber().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("credential not redacted: %q -> %q", input, output)
		}
	}
}

func TestLiteralRedactionsDoNotRewriteTheirReplacements(t *testing.T) {
	t.Parallel()

	policy := testPolicy()

	policy.Redact = []string{"E", "E", "REDACTED"}
	if output := policy.scrubber().scrub("E"); output != redacted {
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

		output := policy.scrubber().scrub("private-value and private")
		if output != "[REDACTED] and [REDACTED]" {
			t.Errorf("overlapping literals %v left part of a value: %q", values, output)
		}

		if strings.Join(policy.Redact, "\n") != originalOrder {
			t.Fatal("redaction changed the policy")
		}
	}
}

// A log line gives a credential in a usual form that the filter did not know: a URL that is not of HTTP, a token in
// place of the user of a URL, the key block of GnuPG, a JSON object quoted inside another, ":=", a passphrase and the
// variable of the MySQL clients.
func TestUsualCredentialsAreRedacted(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		"fetch ftp://mirror:hidden@example.org/distfiles after",
		"rsync rsync://mirror:hidden@example.org/portage after",
		"connect postgresql://app:hidden@192.0.2.1/app after",
		"connect redis://:hidden@192.0.2.1:6379 after",
		"clone https://hidden@example.org/repository.git after",
		"-----BEGIN PGP PRIVATE KEY BLOCK-----\nhidden\n-----END PGP PRIVATE KEY BLOCK----- after",
		`{"log":"{\"password\":\"hidden value\",\"user\":\"after\"}"}`,
		"password := hidden after",
		"passphrase: hidden after",
		"MYSQL_PWD=hidden after",
	} {
		output := testPolicy().scrubber().scrub(input)
		if strings.Contains(output, "hidden") || !strings.Contains(output, "after") {
			t.Errorf("credential not redacted: %q -> %q", input, output)
		}
	}

	// Without a credential, a URL stays as it is.
	for _, input := range []string{
		"clone ssh://git@example.org/repository.git", "see https://example.org/?mail=someone@example.org",
	} {
		if output := testPolicy().scrubber().scrub(input); output != input {
			t.Errorf("address rewritten: %q -> %q", input, output)
		}
	}
}

// Debian names an installed package as NAME=VERSION, and Portage a dependency as NAME:SLOT, which read as the
// assignment of a credential when the name of the package holds a word such as passwd or secret.
func TestPackagesNamedAsCredentialsAreKept(t *testing.T) {
	t.Parallel()

	stdout := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}
	stderr := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}

	// What query answers about dependencies, on Gentoo, and about packages, on Debian.
	const output = `{"dependencies":[{"atom":"app-crypt/libsecret:=","matches":["app-crypt/libsecret-0.21.7"]}],` +
		`"packages":[{"package":"passwd=1:4.17.4-2"}]}`

	_, err := stdout.Write([]byte(output))
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := json.Marshal(testPolicy().result(0, stdout, stderr).Data)
	if err != nil || string(encoded) != output {
		t.Errorf("got %s, %v; want %s", encoded, err, output)
	}
}

// On Debian, query depends gives the packages that a dependency names as NAME=VERSION too, in a list: the version of
// passwd was hidden there, as if it were a password, and not in the field package next to it.
func TestTheMatchesOfADependencyAreKept(t *testing.T) {
	t.Parallel()

	stdout := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}
	stderr := &limitedBuffer{buffer: bytes.Buffer{}, limit: defaultOutput, exceeded: false}

	const output = `{"dependents":[{"dependencies":[{"any_of":false,"atom":"passwd",` +
		`"matches":["passwd=1:4.17.4-2"],"variable":"Depends"}],"package":"adduser=3.152"}]}`

	_, err := stdout.Write([]byte(output))
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := json.Marshal(testPolicy().result(0, stdout, stderr).Data)
	if err != nil || string(encoded) != output {
		t.Errorf("got %s, %v; want %s", encoded, err, output)
	}
}
