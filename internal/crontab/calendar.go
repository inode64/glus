package crontab

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
)

// Zones is the directory of the time zones.
const Zones = "/usr/share/zoneinfo"

var (
	errCalendar = errors.New("is no calendar that glus can follow")
	errYear     = errors.New("runs only in some years")
	errEnd      = errors.New("counts the days from the end of the month")
	errSeconds  = errors.New("runs several times in a minute")
	errZones    = errors.New("has calendars in several time zones, or at several seconds")
	errOverlap  = errors.New("has calendars that share some of their times")
)

var (
	// zoneName matches the name of a time zone, as Europe/Madrid.
	zoneName = regexp.MustCompile(`^[A-Za-z][\w/+-]*$`)
	// calendarPart matches a value, a range as 1..5 or either with a step.
	calendarPart = regexp.MustCompile(`^(\d+)(?:\.\.(\d+))?(?:/(\d+))?$`)
)

// HasZone tells whether the system has the time zone, or it is that of the system, which is empty. systemd refuses any
// other one, and cron takes it for UTC.
func HasZone(root *fsroot.Root, zone string) bool {
	if zone == "" || zone == "UTC" {
		return true
	}

	info, err := root.Stat(path.Join(Zones, zone))
	if err != nil {
		return false
	}

	return info.Mode().IsRegular()
}

// Calendars reads the values of OnCalendar= of a timer, and returns the schedules that together are its times, and the
// second of the minute when they run. No two schedules share a time.
func Calendars(texts []string) ([]Schedule, time.Duration, error) {
	var (
		list   []*Times
		zone   string
		second int
	)

	for index, text := range texts {
		times, itsSecond, itsZone, err := calendar(text)

		switch {
		case err != nil:
			return nil, 0, err
		case index > 0 && (itsZone != zone || itsSecond != second):
			return nil, 0, errZones
		}

		list, zone, second = append(list, times), itsZone, itsSecond
	}

	list = merged(list)
	schedules := make([]Schedule, 0, len(list))

	for index, times := range list {
		if slices.ContainsFunc(list[:index], times.overlaps) {
			return nil, 0, errOverlap
		}

		schedules = append(schedules, Schedule{Times: times, Zone: zone, Every: 0, First: 0, Boot: false})
	}

	return schedules, time.Duration(second) * time.Second, nil
}

// calendar reads an expression of systemd, as Mon..Fri *-*-1..7 08:00/10:00 UTC: its times, the second of the minute
// and its time zone.
func calendar(text string) (*Times, int, string, error) {
	const datePart, clockPart = 2, 3

	words := calendarWords(text)
	times := &Times{
		Minutes: 1, Hours: 1, Days: dayField().all(), Months: monthField().all(), Weekdays: everyWeekday, Either: false,
	}
	second, read, zone := 0, 0, ""

	for index, word := range words {
		set, found := weekdaysOf(word)

		var err error

		// Each part comes after the ones above it.
		switch {
		case found && read == 0:
			times.Weekdays, read = set, 1
		case zoneName.MatchString(word) && index > 0 && index == len(words)-1:
			zone = word
		case strings.Contains(word, ":") && read < clockPart:
			second, err = times.clock(word)
			read = clockPart
		case strings.Contains(word, "-") && read < datePart:
			err = times.date(word)
			read = datePart
		default:
			err = errCalendar
		}

		if err != nil {
			return nil, 0, "", err
		}
	}

	if read == 0 {
		return nil, 0, "", errCalendar
	}

	return times, second, zone, nil
}

// calendarWords are the parts of text, where a word such as daily gives way to the expression that it stands for.
func calendarWords(text string) []string {
	first, zone, _ := strings.Cut(strings.TrimSpace(text), " ")

	expression := calendarWord(first)
	if expression == "" {
		expression = first
	}

	return strings.Fields(expression + " " + zone)
}

// calendarWord is the expression that a word such as daily stands for, or empty.
func calendarWord(word string) string {
	switch strings.ToLower(word) {
	case "minutely":
		return "*-*-* *:*"
	case "hourly":
		return "*-*-* *:0"
	case "daily":
		return "*-*-* 0:0"
	case "weekly":
		return "Mon *-*-* 0:0"
	case "monthly":
		return "*-*-1 0:0"
	case "quarterly":
		return "*-1,4,7,10-1 0:0"
	case "semiannually", "semi-annually", "biannually", "bi-annually":
		return "*-1,7-1 0:0"
	case "yearly", "annually", "anually":
		return "*-1-1 0:0"
	default:
		return ""
	}
}

// weekdaysOf reads a list of days of the week, as Mon..Fri,Sun.
func weekdaysOf(word string) (uint64, bool) {
	var set uint64

	for part := range strings.SplitSeq(strings.ToLower(word), ",") {
		first, last, ranged := strings.Cut(strings.Replace(part, "-", "..", 1), "..")
		if !ranged {
			last = first
		}

		low, high := weekdayOf(first), weekdayOf(last)
		if low < 0 || high < low {
			return 0, false
		}

		set |= span(low, high, 1)
	}

	// Sunday, the last day for systemd, is the first one here.
	return (set | set>>weekdays) & everyWeekday, true
}

// weekdayOf is the number of a day of the week from Monday, which is 1, to Sunday, or -1.
func weekdayOf(name string) int {
	const short = 3

	return slices.IndexFunc([]string{
		"", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
	}, func(day string) bool { return day != "" && (name == day || name == day[:short]) })
}

// date reads the year, the month and the day of the month, or only the last two.
func (t *Times) date(text string) error {
	// yearAndMonth are the parts before the day.
	const yearAndMonth = 2

	if strings.Contains(text, "~") {
		return errEnd
	}

	parts := strings.Split(text, "-")
	if len(parts) == yearAndMonth {
		parts = append([]string{"*"}, parts...)
	}

	if len(parts) != yearAndMonth+1 {
		return errCalendar
	}

	if parts[0] != "*" {
		return errYear
	}

	var err error

	t.Months, err = monthField().component(parts[1])
	if err != nil {
		return err
	}

	t.Days, err = dayField().component(parts[yearAndMonth])

	return err
}

// clock reads the hour, the minute and the second, which it returns and may be missing.
func (t *Times) clock(text string) (int, error) {
	// hourAndMinute are the parts before the second.
	const hourAndMinute = 2

	parts := strings.Split(text, ":")
	if len(parts) == hourAndMinute {
		parts = append(parts, "0")
	}

	if len(parts) != hourAndMinute+1 {
		return 0, errCalendar
	}

	var err error

	t.Hours, err = hourField().component(parts[0])
	if err != nil {
		return 0, err
	}

	t.Minutes, err = minuteField().component(parts[1])
	if err != nil {
		return 0, err
	}

	// The seconds go from 0 to 59, as the minutes.
	seconds, err := minuteField().component(parts[hourAndMinute])
	if err != nil {
		return 0, err
	}

	if values := valuesOf(seconds); len(values) == 1 {
		return values[0], nil
	}

	return 0, errSeconds
}

// component reads a list of values, of ranges as 1..5, and of steps as 0/10, which go on up to the end. systemd
// refuses a step that goes past the end at once, as 16/11 of the hours, and never starts a timer with it.
func (f field) component(text string) (uint64, error) {
	if text == "*" {
		return f.all(), nil
	}

	var set uint64

	for part := range strings.SplitSeq(text, ",") {
		match := calendarPart.FindStringSubmatch(part)
		if match == nil {
			return 0, errCalendar
		}

		low := bounded(match[1], 0)
		high, step := low, 1

		if match[3] != "" {
			high, step = f.high, bounded(match[3], 0)
		}

		past := match[2] == "" && match[3] != "" && low+step > f.high
		high = bounded(match[2], high)

		if low < f.low || high < low || high > f.high || step == 0 || past {
			return 0, errCalendar
		}

		set |= span(low, high, step)
	}

	return set, nil
}

// bounded is the number of text, or missing when it is empty. One too long is above the values of any field.
func bounded(text string, missing int) int {
	if text == "" {
		return missing
	}

	number, err := strconv.Atoi(text)
	if err != nil {
		return longestStep
	}

	return min(number, longestStep)
}

// merged joins the times that a single line of cron can tell.
func merged(list []*Times) []*Times {
	for index := range list {
		for other := range list[:index] {
			joined := list[index].join(list[other])
			if joined != nil {
				rest := slices.Delete(slices.Clone(list), index, index+1)
				rest[other] = joined

				return merged(rest)
			}
		}
	}

	return list
}

// join is a set with the times of both, or nil when no line of cron tells them.
func (t *Times) join(other *Times) *Times {
	if t.Either || other.Either {
		return nil
	}

	// The two that Calendars writes for a job on some days of the month and on some days of the week.
	allDays := dayField().all()
	if t.Minutes == other.Minutes && t.Hours == other.Hours && t.Months == other.Months {
		if t.Days == allDays && other.Weekdays == everyWeekday || other.Days == allDays && t.Weekdays == everyWeekday {
			both := *t
			both.Days, both.Weekdays = t.Days&other.Days, t.Weekdays&other.Weekdays
			both.either()

			return &both
		}
	}

	joined := *t
	differ := 0

	for _, pair := range []struct {
		into *uint64
		from uint64
	}{
		{&joined.Minutes, other.Minutes},
		{&joined.Hours, other.Hours},
		{&joined.Days, other.Days},
		{&joined.Months, other.Months},
		{&joined.Weekdays, other.Weekdays},
	} {
		if *pair.into != pair.from {
			differ++
		}

		*pair.into |= pair.from
	}

	if differ > 1 {
		return nil
	}

	return &joined
}

// overlaps tells whether both may run at the same time.
func (t *Times) overlaps(other *Times) bool {
	days := t.Days&other.Days != 0 && t.Weekdays&other.Weekdays != 0

	return t.Minutes&other.Minutes != 0 && t.Hours&other.Hours != 0 && t.Months&other.Months != 0 &&
		(days || t.Either || other.Either)
}

// Limited tells whether the job runs only on the days that are among those of the month and also among those of the
// week.
func (t *Times) Limited() bool {
	return !t.Either && t.Days != dayField().all() && t.Weekdays != everyWeekday
}

// Every are times at the same distance, as the jobs that run every so often have, or nil when it divides no hour, day
// or week.
func Every(distance time.Duration) *Times {
	const (
		day  = 24 * time.Hour
		week = weekdays * day
	)

	times := &Times{
		Minutes: 1, Hours: 1, Days: dayField().all(), Months: monthField().all(), Weekdays: everyWeekday, Either: false,
	}

	switch {
	case distance == week:
		times.Weekdays = 1
	case distance >= time.Hour && day%distance == 0 && distance%time.Hour == 0:
		times.Hours = span(0, lastHour, int(distance/time.Hour))
	case distance >= time.Minute && time.Hour%distance == 0 && distance%time.Minute == 0:
		times.Hours = hourField().all()
		times.Minutes = span(0, lastMinute, int(distance/time.Minute))
	default:
		return nil
	}

	return times
}

// Fields writes the times as the five fields of a line, in a way that every cron reads alike.
func (t *Times) Fields() string {
	return strings.Join([]string{
		numbers(t.Minutes, minuteField()), numbers(t.Hours, hourField()), numbers(t.Days, dayField()),
		numbers(t.Months, monthField()), numbers(t.Weekdays, weekdayField()),
	}, " ")
}

// numbers writes the values of a field. Only the minutes and the hours get steps, as */10: the crons count the days in
// different ways, and some look at the "*".
func numbers(set uint64, item field) string {
	if set == item.all() || item.what == weekdayField().what && set == everyWeekday {
		return "*"
	}

	values := valuesOf(set)
	if item.high > weekdays && item.low == 0 && len(values) > 1 {
		step := values[1] - values[0]
		if values[0] == 0 && step > 1 && set == span(0, item.high, step) {
			return "*/" + strconv.Itoa(step)
		}
	}

	return ranges(values, "-", strconv.Itoa)
}
