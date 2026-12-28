package updatecmd

import (
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// readMail is the recipient, the subject and the body of a message for sendmail -t.
func readMail(t *testing.T, message string) (string, string, string) {
	t.Helper()

	parsed, err := mail.ReadMessage(strings.NewReader(message))
	if err != nil {
		t.Fatalf("%v in:\n%s", err, message)
	}

	subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}

	if parsed.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Fatalf("not quoted-printable:\n%s", message)
	}

	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatal(err)
	}

	return parsed.Header.Get("To"), subject, string(body)
}

func TestTheMailKeepsTheSummaryAsItIs(t *testing.T) {
	t.Parallel()

	subject := "GLUS result on café: exit 1"
	summary := "Result: failed\nlog=/var/log/glus/run-1/summary.txt\n" + strings.Repeat("x", 1200) + "\nañadido\n"

	message, err := mailMessage("admin@example.com", subject, []byte(summary), time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(message), "\r") {
		t.Errorf("sendmail takes lines ended as the system ends them:\n%q", message)
	}

	for line := range strings.Lines(string(message)) {
		if len(line) > 78 {
			t.Errorf("line of %d bytes: %q", len(line), line)
		}
	}

	to, gotSubject, body := readMail(t, string(message))
	if to != "admin@example.com" || gotSubject != subject || body != summary {
		t.Errorf("mail to %q, %q:\n%s", to, gotSubject, body)
	}
}

// The sendmail of the system hangs, as one that hands the mail over the network to a server that does not answer: the
// run never ended, with the lock held, and never told Healthchecks how it went.
func TestASendmailThatHangsDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "email: admin@example.org\nnotify: always\n")
	fix.behave(t, sendmailFn, `sleep 60 & echo "$!" >"$FAKES/child.pid"; wait`)

	done := make(chan outcome, 1)

	go func() { done <- fix.run(t, noSync, noSec, colorOff) }()

	select {
	case got := <-done:
		assertStatus(t, got, 0)
		assertContains(t, got.stderr, "Email notification failed")
	case <-time.After(20 * time.Second):
		t.Fatal("the run waits for sendmail")
	}
}
