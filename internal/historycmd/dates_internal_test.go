package historycmd

import (
	"testing"
	"time"
)

func TestWhen(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		text, want string
	}{
		{text: dateNow, want: "2023-11-18T22:13:20Z"},
		{text: todayDate, want: "2023-11-18T00:00:00Z"},
		{text: "yesterday", want: "2023-11-17T00:00:00Z"},
		{text: "3 days ago", want: "2023-11-15T22:13:20Z"},
		{text: "1 hour ago", want: "2023-11-18T21:13:20Z"},
		{text: "2 weeks ago", want: "2023-11-04T22:13:20Z"},
		{text: "10 minutes ago", want: "2023-11-18T22:03:20Z"},
		{text: "30 seconds ago", want: "2023-11-18T22:12:50Z"},
		{text: "10m", want: "2023-11-18T22:03:20Z"},
		{text: "2023-11-17 01:02:03", want: "2023-11-17T01:02:03Z"},
		{text: "2023-11-17 01:02", want: "2023-11-17T01:02:00Z"},
		{text: "2023-11-17T01:02:03+01:00", want: "2023-11-17T00:02:03Z"},
		{text: "Fri Nov 17 01:02:03 2023", want: "2023-11-17T01:02:03Z"},
	} {
		got, err := when(test.text, now())
		if err != nil || got.UTC().Format(time.RFC3339) != test.want {
			t.Errorf("when(%q) = %v, %v; want %s", test.text, got, err, test.want)
		}
	}
}

func TestYesterdayAcrossDaylightSaving(t *testing.T) {
	t.Parallel()

	location, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}

	// The preceding day lasted 23 hours: subtracting 24h from today's midnight would give the wrong date.
	today := time.Date(2026, time.March, 30, 12, 0, 0, 0, location)

	got, err := when("yesterday", today)
	if err != nil || got.Format(time.RFC3339) != "2026-03-29T00:00:00+01:00" {
		t.Fatalf("yesterday = %v, %v", got, err)
	}
}
