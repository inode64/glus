package healthchecks

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const checkPath = "the-check-of-the-updates"

// server answers the pings with the statuses of answers, the last one when they run out, and keeps what it got.
type server struct {
	answers []int
	got     []string
	mu      sync.Mutex
}

func (s *server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		writer.WriteHeader(http.StatusBadRequest)

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.got = append(s.got, request.Method+" "+request.URL.Path+" "+request.Header.Get("Content-Type")+"\n"+
		string(body))

	status := s.answers[min(len(s.got), len(s.answers))-1]
	writer.WriteHeader(status)
}

func (s *server) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.got...)
}

func newCheck(t *testing.T, answers ...int) (*Check, *server) {
	t.Helper()

	fake := &server{answers: answers, got: nil, mu: sync.Mutex{}}

	return checkAt(t, fake), fake
}

// checkAt is a check whose pings handler answers, over a network in memory: in a bubble of synctest, nothing waits.
func checkAt(t *testing.T, handler http.Handler) *Check {
	t.Helper()

	listener := httptest.NewTestServer(t, handler)
	client := Client()
	client.Transport = listener.Client().Transport

	return New(client, listener.URL+"/ping/"+checkPath)
}

func TestValid(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]bool{
		"https://hc-ping.com/" + checkPath:               true,
		"http://healthchecks.lan:8000/ping/" + checkPath: true,
		"https://hc-ping.com/ping-key/glus-update":       true,
		"":                               false,
		"hc-ping.com/" + checkPath:       false,
		"ftp://hc-ping.com/" + checkPath: false,
		"https:///" + checkPath:          false,
		"https://user:pass@hc-ping.com/" + checkPath:       false,
		"https://hc-ping.com/" + checkPath + "?create=1":   false,
		"https://hc-ping.com/" + checkPath + "?":           false,
		"https://hc-ping.com/" + checkPath + "#start":      false,
		"https://hc-ping.com/" + checkPath + " ":           false,
		"https://hc-ping.com/" + checkPath + "\nX-Evil: 1": false,
	} {
		if got := Valid(raw); got != want {
			t.Errorf("Valid(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestStartAndFinish(t *testing.T) {
	t.Parallel()

	check, fake := newCheck(t, http.StatusOK)
	ctx := t.Context()

	err := errors.Join(check.Start(ctx), check.Finish(ctx, 0, "all done\n"), check.Finish(ctx, 130, "stopped\n"),
		check.Finish(ctx, 300, "out of range\n"))
	if err != nil {
		t.Fatal(err)
	}

	text := "text/plain; charset=utf-8"
	want := []string{
		"POST /ping/" + checkPath + "/start " + text + "\n",
		"POST /ping/" + checkPath + "/0 " + text + "\nall done\n",
		"POST /ping/" + checkPath + "/130 " + text + "\nstopped\n",
		"POST /ping/" + checkPath + "/1 " + text + "\nout of range\n",
	}

	if got := fake.received(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRetriesWhatTheServerOrTheNetworkFailed(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		check, fake := newCheck(t, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusOK)
		start := time.Now()

		err := check.Finish(t.Context(), 0, "")
		if err != nil {
			t.Fatal(err)
		}

		if got := len(fake.received()); got != attempts {
			t.Errorf("%d attempts, want %d", got, attempts)
		}

		if waited := time.Since(start); waited != (attempts-1)*retryDelay {
			t.Errorf("waited %s between the attempts, want %s each time", waited, retryDelay)
		}

		check, fake = newCheck(t, http.StatusInternalServerError)

		err = check.Start(t.Context())
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("error %v, want the status", err)
		}

		if got := len(fake.received()); got != attempts {
			t.Errorf("%d attempts, want %d", got, attempts)
		}
	})
}

func TestDoesNotRetryWhatHealthchecksRefused(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusNotFound, http.StatusFound} {
		check, fake := newCheck(t, status)

		err := check.Start(t.Context())
		if err == nil {
			t.Errorf("%d: no error", status)
		}

		if got := len(fake.received()); got != 1 {
			t.Errorf("%d: %d attempts, want 1", status, got)
		}
	}
}

// hc-ping.com answers 200 to the pings that it ignores, and tells it in the answer.
func TestAnIgnoredPingIsAnError(t *testing.T) {
	t.Parallel()

	for answer, ignored := range map[string]bool{
		"OK": false, "": false, "OK (not found)": true, "OK (rate limited)\n": true,
	} {
		pings := 0
		check := checkAt(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			pings++

			_, err := io.WriteString(writer, answer)
			if err != nil {
				t.Error(err)
			}
		}))

		err := check.Start(t.Context())

		told := err != nil && strings.HasSuffix(err.Error(), strings.TrimSpace(answer))
		if told != ignored || !ignored && err != nil {
			t.Errorf("%q: error %v", answer, err)
		}

		if pings != 1 {
			t.Errorf("%q: %d attempts, want 1", answer, pings)
		}
	}
}

func TestErrorsDoNotNameTheURL(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		err := New(Client(), "http://127.0.0.1:1/ping/"+checkPath).Start(t.Context())
		if err == nil || strings.Contains(err.Error(), checkPath) {
			t.Errorf("error %v", err)
		}
	})
}

func TestStopsRetryingWhenTheRunIsCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	pings := 0

	// The run is cancelled while Healthchecks fails the first attempt.
	check := checkAt(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		pings++

		cancel()
		writer.WriteHeader(http.StatusBadGateway)
	}))

	err := check.Start(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want the cancellation", err)
	}

	if pings != 1 {
		t.Errorf("%d attempts, want 1", pings)
	}
}
