// Package healthchecks reports a run to a check of Healthchecks (https://healthchecks.io): that it started, and how
// it ended, with a summary that the check keeps as the log of the ping.
package healthchecks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// attempts is how many times a ping is sent. A lost end would leave the check started, and down at the end of
	// its grace time as if the run had hung; a ping that arrives twice changes nothing.
	attempts     = 3
	retryDelay   = 5 * time.Second
	connectLimit = 10 * time.Second
	totalLimit   = 20 * time.Second
	// maxStatus is the highest exit status that Healthchecks takes as /STATUS.
	maxStatus = 255
	// maxAnswer bounds what is read of an answer, "OK" with a few words at most.
	maxAnswer = 64
)

var (
	errInvalidURL = errors.New("invalid Healthchecks ping URL")
	errRefused    = errors.New("the Healthchecks server answered")
)

// Valid tells whether raw can be the ping URL of a check, such as https://hc-ping.com/UUID: an http or https URL
// with a host and without a query or a fragment, since the pings add /start or /STATUS to its path.
func Valid(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return false
	}

	return (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" &&
		parsed.User == nil && parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == "" &&
		!strings.ContainsAny(raw, " \t\r\n")
}

// Client is an HTTP client for the pings and the other notifications: through the proxy of the environment, with
// timeouts, and without redirects, which would turn the POST of a summary into a GET without it, or repeat it
// somewhere else.
func Client() *http.Client {
	dialer := new(net.Dialer)
	dialer.Timeout = connectLimit

	transport := new(http.Transport)
	transport.Proxy, transport.DialContext = http.ProxyFromEnvironment, dialer.DialContext

	client := new(http.Client)
	client.Transport, client.Timeout = transport, totalLimit
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return client
}

// Check is the check that a run reports to.
type Check struct {
	client *http.Client
	url    string
	// delay is the wait between attempts; the tests do not wait.
	delay time.Duration
}

// New is the check with the ping URL pingURL, which Valid accepts, reached with client.
func New(client *http.Client, pingURL string) *Check {
	return &Check{client: client, url: pingURL, delay: retryDelay}
}

// Start tells the check that the run started: Healthchecks measures the run from here, and alerts when it does
// not end within the grace time of the check.
func (c *Check) Start(ctx context.Context) error {
	return c.ping(ctx, "start", "")
}

// Finish tells the check how the run ended: exit status 0 is a success and any other a failure, which Healthchecks
// shows with the status. summary becomes the log of the ping.
func (c *Check) Finish(ctx context.Context, status int, summary string) error {
	if status < 0 || status > maxStatus {
		status = 1
	}

	return c.ping(ctx, strconv.Itoa(status), summary)
}

// ping posts body to the ping URL with path added, retrying when the network or Healthchecks fails. Its errors do
// not hold the URL, which is a secret: whoever knows it can report to the check.
func (c *Check) ping(ctx context.Context, path, body string) error {
	// path is "start" or a status, which escaping leaves as they are: it stays one element of the URL.
	target, err := url.JoinPath(c.url, url.PathEscape(path))
	if err != nil {
		// The error of url names the URL.
		return errInvalidURL
	}

	var last error

	for attempt := range attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("%w (%w)", last, ctx.Err())
			case <-time.After(c.delay):
			}
		}

		retry, err := c.send(ctx, target, body)
		if err == nil {
			return nil
		}

		last = err

		if !retry {
			break
		}
	}

	return last
}

// send posts body once, and tells whether a failure is worth another attempt: one of the network, or of the server.
func (c *Check) send(ctx context.Context, target, body string) (bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		return false, errInvalidURL
	}

	request.Header.Set("Content-Type", "text/plain; charset=utf-8")

	response, err := c.client.Do(request)
	if err != nil {
		// A url.Error names the URL: keep only its cause.
		failed, ok := errors.AsType[*url.Error](err)
		if ok {
			err = failed.Err
		}

		return true, fmt.Errorf("%w", err)
	}

	content, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	err = errors.Join(err, response.Body.Close())

	code, answer := response.StatusCode, strings.TrimSpace(string(content))

	switch {
	case code >= http.StatusInternalServerError:
		return true, fmt.Errorf("%w %d %s", errRefused, code, http.StatusText(code))
	case code >= http.StatusMultipleChoices:
		return false, fmt.Errorf("%w %d %s", errRefused, code, http.StatusText(code))
	case err != nil:
		return false, fmt.Errorf("%w", err)
	// hc-ping.com ignores the pings of a check that it lacks, and those over its limit, but answers them with 200.
	case answer == "OK (not found)" || answer == "OK (rate limited)":
		return false, fmt.Errorf("%w %s", errRefused, answer)
	default:
		return false, nil
	}
}
