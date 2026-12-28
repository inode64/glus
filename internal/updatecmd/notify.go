package updatecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/internal/healthchecks"
)

// errNotSent is the failure of a notification that tells no more.
var errNotSent = errors.New("not sent")

const (
	// slackLines is how much of the summary Slack gets: the result, the duration, the counts and the logs.
	slackLines = 4
	// slackReply is what Slack answers to a message it accepted.
	slackReply = "ok"
	// replyLimit bounds what is read of Slack's answer.
	replyLimit = 1024
)

// slackText is a section of plain text: titles and log paths cannot become mentions or links.
type slackText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type slackBlock struct {
	Text slackText `json:"text"`
	Type string    `json:"type"`
}

type slackMessage struct {
	Blocks []slackBlock `json:"blocks"`
}

// notify sends the summary by email and to Slack, as GLUS_NOTIFY tells, failures naming the first failures for
// Slack. A notification that fails does not change the run's exit status.
func (j *job) notify(ctx context.Context, status int, failures []string) {
	set := j.set
	if j.run.dryRun || set.debug == yes || set.pretend == yes || set.notify == never ||
		set.notify != always && status == 0 {
		return
	}

	summaryFile := filepath.Join(j.run.logs, summary)

	if set.email != "" {
		j.notified("Email", sentOrFailed(j.mail(summaryFile, status)))
	}

	if set.slackWebhook != "" {
		j.notified("Slack", sentOrFailed(j.postSlack(ctx, summaryFile, failures)))
	}
}

// mail hands the summary, addressed to GLUS_EMAIL, to the MTA's sendmail. With -t it takes the recipient from the
// message: an address that starts with a dash cannot become an option.
func (j *job) mail(summaryFile string, status int) bool {
	summaryText, err := os.ReadFile(summaryFile) //nolint:gosec // The summary of this run.
	if err != nil {
		return false
	}

	subject := j.set.title() + " result on " + hostName() + ": exit " + strconv.Itoa(status)

	message, err := mailMessage(j.set.email, subject, summaryText, time.Now())
	if err != nil {
		return false
	}

	limit := time.AfterFunc(j.sys.mailLimit, func() {
		if group := j.run.activeProcess(); group != 0 {
			signalGroup(group, syscall.SIGKILL)
		}
	})
	defer limit.Stop()

	return j.run.exec([]string{j.sys.sendmail, "-i", "-t"}, bytes.NewReader(message), j.run.out, j.run.errOut) == 0
}

// mailMessage is the email of body for sendmail, which adds the sender and the Message-ID, as it did for mailx.
// Quoted-printable keeps the lines of the summary however long they are, and their bytes however they are encoded.
func mailMessage(recipient, subject string, body []byte, date time.Time) ([]byte, error) {
	var text strings.Builder

	encoder := quotedprintable.NewWriter(&text)

	_, err := encoder.Write(body)
	if err == nil {
		err = encoder.Close()
	}

	if err != nil {
		return nil, fmt.Errorf("encode the mail: %w", err)
	}

	headers := []string{
		"To: " + recipient,
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + date.Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
	}

	// The encoder ends its lines with CRLF, as SMTP does; sendmail takes them ended as the system ends them.
	return []byte(strings.Join(headers, "\n") + "\n\n" + strings.ReplaceAll(text.String(), "\r\n", "\n")), nil
}

// postSlack sends the head of the summary, and a line for each of failures, to the Slack webhook, once: without
// retries, a message cannot arrive twice. The webhook never reaches a log, an argument or the environment of a
// command.
func (j *job) postSlack(ctx context.Context, summaryFile string, failures []string) bool {
	content, err := os.ReadFile(summaryFile) //nolint:gosec // The summary of this run.
	if err != nil {
		return false
	}

	lines := strings.SplitAfterN(string(content), "\n", slackLines+1)

	head := []string{strings.TrimRight(strings.Join(lines[:min(len(lines), slackLines)], ""), "\n")}
	for _, failure := range failures {
		head = append(head, "Failed: "+failure)
	}

	var body bytes.Buffer

	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)

	err = encoder.Encode(slackMessage{Blocks: []slackBlock{{
		Text: slackText{Type: "plain_text", Text: strings.Join(head, "\n")}, Type: "section",
	}}})
	if err != nil {
		return false
	}

	err = os.WriteFile(filepath.Join(j.run.logs, "slack.json"), bytes.TrimSuffix(body.Bytes(), []byte("\n")),
		logMode)
	if err != nil {
		return false
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, j.set.slackWebhook, &body)
	if err != nil {
		return false
	}

	request.Header.Set("Content-Type", "application/json")

	response, err := j.sys.client.Do(request)
	if err != nil {
		return false
	}

	reply, err := io.ReadAll(io.LimitReader(response.Body, replyLimit))

	return errors.Join(err, response.Body.Close()) == nil && response.StatusCode < http.StatusBadRequest &&
		strings.TrimRight(string(reply), "\n") == slackReply
}

// startCheck tells the Healthchecks check of the command that the run started. A run that pretends, only
// downloads, or updates only some packages or clients, is not the run that the check watches: it reports nothing,
// and cannot make the check look up to date.
func (j *job) startCheck(ctx context.Context) {
	set := j.set
	if set.healthchecks == "" || set.partial() {
		return
	}

	j.check = healthchecks.New(j.sys.client, set.healthchecks)
	j.notified("Healthchecks start", j.check.Start(ctx))
}

// finishCheck tells the check how the run ended, with its summary as the log of the ping.
func (j *job) finishCheck(ctx context.Context, status int, summaryText string) {
	if j.check != nil {
		j.notified("Healthchecks", j.check.Finish(ctx, status, summaryText))
	}
}

// notified records in notifications.log whether a notification went, and warns with failure when it did not.
func (j *job) notified(channel string, failure error) {
	result := "sent"

	if failure != nil {
		result = stepFailed
		why := ""

		if !errors.Is(failure, errNotSent) {
			why = ": " + failure.Error()
		}

		j.run.warn(channel + " notification failed" + why + "; update exit status is unchanged")
	}

	j.run.appendLog("notifications.log", channel+": "+result+"\n", "notification")
}

func sentOrFailed(sent bool) error {
	if sent {
		return nil
	}

	return errNotSent
}
