package historycmd

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
)

const (
	dateNow  = "now"
	dateFlag = "--date"
	maxDates = 2
)

var (
	errWhen      = errors.New("expected a date such as 2026-12-01 or 2026-12-01T21:00, or a time ago such as 3d")
	errDates     = errors.New("use one or two nonempty --date values, without --since or --until")
	errDateOrder = errors.New("the end date must be after the start date")
	ago          = regexp.MustCompile(`^(\d+)([smhdw])$`)
	wordsAgo     = regexp.MustCompile(`^(\d+) (second|minute|hour|day|week)s? ago$`)
)

// An empty string stands for an omitted option, never an explicit argument.
func dateOption(dest *string) func(string) error {
	return func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errWhen
		}

		*dest = value

		return nil
	}
}

func setDates(opts *options, since, until string, dates []string, now time.Time) error {
	sinceFlag, untilFlag := "--since", "--until"

	if len(dates) > 0 {
		if len(dates) > maxDates || since != "" || until != "" || strings.TrimSpace(dates[0]) == "" {
			return errDates
		}

		since, until = dates[0], dateNow
		sinceFlag, untilFlag = dateFlag, dateFlag

		if len(dates) == maxDates {
			if strings.TrimSpace(dates[1]) == "" {
				return errDates
			}

			until = dates[1]
		}
	}

	var err error

	opts.since, err = when(since, now)
	if err != nil {
		return fmt.Errorf("%s %s: %w", sinceFlag, since, err)
	}

	opts.until, err = when(until, now)
	if err != nil {
		return fmt.Errorf("%s %s: %w", untilFlag, until, err)
	}

	// The zero time is a valid exclusive end, distinct from an open range.
	opts.hasUntil = until != ""
	if since != "" && opts.hasUntil && !opts.until.After(opts.since) {
		return errDateOrder
	}

	return nil
}

// when reads a date or a time ago before now; empty is the zero time.
func when(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	switch text {
	case "":
		return time.Time{}, nil
	case dateNow:
		return now, nil
	case "today", "yesterday":
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		if text == "yesterday" {
			midnight = midnight.AddDate(0, 0, -1)
		}

		return midnight, nil
	}

	if parts := wordsAgo.FindStringSubmatch(text); parts != nil {
		text = parts[1] + parts[2][:1]
	}

	if parts := ago.FindStringSubmatch(text); parts != nil {
		unit := map[string]time.Duration{
			"s": time.Second, "m": time.Minute, "h": time.Hour, "d": day, "w": week,
		}[parts[2]]

		// A duration holds some 292 years: a longer one would wrap around to a time ahead.
		count, err := strconv.Atoi(parts[1])
		if err != nil || count > int(math.MaxInt64/unit) {
			return time.Time{}, errWhen
		}

		return now.Add(-time.Duration(count) * unit), nil
	}

	for _, layout := range []string{
		time.DateOnly, "2006-01-02T15:04", dateLayout, cli.DateForm, time.DateTime, time.RFC3339, time.ANSIC,
	} {
		parsed, err := time.ParseInLocation(layout, text, now.Location())
		if err == nil {
			return parsed, nil
		}
	}

	return time.Time{}, errWhen
}
