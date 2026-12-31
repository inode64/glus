package crontab

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	errField = errors.New("cannot be read as a list of numbers, ranges and steps")
	errRange = errors.New("is out of range")
)

// field is a field of a line of cron: what it counts, its lowest and highest values, and their names.
type field struct {
	what      string
	names     []string
	low, high int
}

const (
	weekdays = 7
	// longestStep is above the highest value of any field.
	longestStep = 64
	// The highest values of the other fields.
	lastMinute = 59
	lastHour   = 23
	lastDay    = 31
	lastMonth  = 12
	// The places of the fields in a line, after the minute and the hour, and how many there are.
	dayIndex     = 2
	monthIndex   = 3
	weekdayIndex = 4
	fieldCount   = 5
)

func minuteField() field { return field{what: "minute", names: nil, low: 0, high: lastMinute} }

func hourField() field { return field{what: "hour", names: nil, low: 0, high: lastHour} }

func dayField() field { return field{what: "day of the month", names: nil, low: 1, high: lastDay} }

func monthField() field {
	return field{
		what: "month", low: 1, high: lastMonth,
		names: []string{"", "jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"},
	}
}

// weekdayField takes Sunday as 0 and as 7.
func weekdayField() field {
	return field{
		what: "day of the week", low: 0, high: weekdays,
		names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
	}
}

// all are the values of the field, each a bit.
func (f field) all() uint64 { return span(f.low, f.high, 1) }

// span are the bits from low to high, every step.
func span(low, high, step int) uint64 {
	var set uint64

	for value := low; value <= high; value += step {
		set |= 1 << value
	}

	return set
}

// Times are the minutes at which a job runs. Each set holds a bit for each value that matches, and Sunday is the bit 0
// of Weekdays.
type Times struct {
	Minutes, Hours, Days, Months, Weekdays uint64
	// Either tells that the job runs on the days of the month and also on those of the week, and not only on the days
	// that are both.
	Either bool
}

// Schedule tells when a job runs. First is the delay from the start of a matching minute at Times,
// from system start at Boot, or before the first run of a job that repeats after Every.
type Schedule struct {
	Times *Times
	// Zone is the time zone of Times, or empty for that of the system.
	Zone         string
	Every, First time.Duration
	Boot         bool
}

// Equal compares the times themselves, which the timer and the table parse separately.
func (s Schedule) Equal(other Schedule) bool {
	if s.Times == nil || other.Times == nil {
		return s == other
	}

	return *s.Times == *other.Times && s.Zone == other.Zone && s.Every == other.Every &&
		s.First == other.First && s.Boot == other.Boot
}

// everyWeekday are the days of the week, with Sunday only as 0.
const everyWeekday uint64 = 1<<weekdays - 1

// shortcut is the schedule that a word such as @daily stands for.
func shortcut(word string) (Schedule, bool) {
	times := &Times{
		Minutes: 1, Hours: 1, Days: 1 << 1, Months: 1 << 1, Weekdays: everyWeekday, Either: false,
	}
	allDays, allMonths := dayField().all(), monthField().all()

	switch word {
	case "@reboot":
		return Schedule{Times: nil, Zone: "", Every: 0, First: 0, Boot: true}, true
	case "@yearly", "@annually":
	case "@monthly":
		times.Months = allMonths
	case "@weekly":
		times.Months, times.Days, times.Weekdays = allMonths, allDays, 1
	case "@daily", "@midnight":
		times.Months, times.Days = allMonths, allDays
	case "@hourly":
		times.Months, times.Days, times.Hours = allMonths, allDays, hourField().all()
	default:
		return Schedule{Times: nil, Zone: "", Every: 0, First: 0, Boot: false}, false
	}

	return Schedule{Times: times, Zone: "", Every: 0, First: 0, Boot: false}, true
}

// parseTimes reads the five fields that begin a line of cron: the minute, the hour, the day of the month, the month
// and the day of the week. A cron that is not strict takes a range that goes past the end, as 22-3, and values taken
// out, as 1-5~3; it counts the days of the month from 0, which is no day, so that its */2 are the even ones.
func parseTimes(words []string, strict bool) (*Times, error) {
	fields := []field{minuteField(), hourField(), dayField(), monthField(), weekdayField()}
	sets := make([]uint64, 0, len(fields))

	if !strict {
		fields[dayIndex].low = 0
	}

	for index, item := range fields {
		set, err := item.parse(words[index], strict)
		if err != nil {
			return nil, fmt.Errorf("the %s %s %w", item.what, words[index], err)
		}

		sets = append(sets, set)
	}

	days, weekday := sets[dayIndex]&dayField().all(), sets[weekdayIndex]
	if days == 0 {
		return nil, fmt.Errorf("the %s %s %w", dayField().what, words[dayIndex], errRange)
	}

	return &Times{
		Minutes: sets[0], Hours: sets[1], Days: days, Months: sets[monthIndex],
		// Sunday is only the 0 from here on.
		Weekdays: (weekday | weekday>>weekdays) & everyWeekday, Either: false,
	}, nil
}

// parse reads the text of the field, a list with commas.
func (f field) parse(text string, strict bool) (uint64, error) {
	var set, without uint64

	for part := range strings.SplitSeq(text, ",") {
		if !strict {
			taken := strings.Split(part, "~")
			part = taken[0]

			for _, word := range taken[1:] {
				value, err := f.value(word)
				if err != nil {
					return 0, err
				}

				without |= 1 << value
			}
		}

		values, err := f.values(part, strict)
		if err != nil {
			return 0, err
		}

		set |= values
	}

	if f.high == weekdays && without&(1|1<<weekdays) != 0 {
		without |= 1 | 1<<weekdays
	}

	if set&^without == 0 {
		return 0, errField
	}

	return set &^ without, nil
}

// values reads a value, or a range or "*" with its step.
func (f field) values(part string, strict bool) (uint64, error) {
	bounds, stepText, stepped := strings.Cut(part, "/")
	step := 1

	if stepped {
		number, err := strconv.Atoi(stepText)
		if err != nil || number < 1 {
			return 0, errField
		}

		// A step beyond the last value takes the first one alone, however long it is.
		step = min(number, longestStep)
	}

	if bounds == "*" {
		return span(f.low, f.high, step), nil
	}

	first, last, ranged := strings.Cut(bounds, "-")

	low, err := f.value(first)
	if err != nil {
		return 0, err
	}

	if !ranged {
		// Without a range there is nothing to step over.
		if stepped {
			return 0, errField
		}

		return 1 << low, nil
	}

	high, err := f.value(last)

	switch {
	case err != nil:
		return 0, err
	case low <= high:
		return span(low, high, step), nil
	case strict:
		return 0, errRange
	default:
		set := span(low, f.high, step)
		next := low + (f.high-low)/step*step + step

		return set | span(f.low+next-f.high-1, high, step), nil
	}
}

// value reads a number or a name of the field.
func (f field) value(word string) (int, error) {
	named := slices.Index(f.names, strings.ToLower(word))
	if named >= 0 && word != "" {
		return named, nil
	}

	number, err := strconv.Atoi(word)
	if err != nil || strings.ContainsAny(word, "+-") {
		return 0, errField
	}

	if number < f.low || number > f.high {
		return 0, errRange
	}

	return number, nil
}

// Calendars are the times as OnCalendar= of systemd takes them. A timer with several runs its job at the times of any
// of them.
func (t *Times) Calendars() []string {
	clock := " " + list(t.Hours, hourField()) + ":" + list(t.Minutes, minuteField()) + ":00"
	months := "*-" + list(t.Months, monthField()) + "-"
	days := months + list(t.Days, dayField()) + clock

	switch {
	case t.Either:
		return []string{weekdayList(t.Weekdays) + " " + months + "*" + clock, days}
	case t.Weekdays != everyWeekday:
		return []string{weekdayList(t.Weekdays) + " " + days}
	default:
		return []string{days}
	}
}

// either makes the job run on the days of the month and on those of the week.
func (t *Times) either() {
	if t.Days == dayField().all() || t.Weekdays == everyWeekday {
		t.Days, t.Weekdays = dayField().all(), everyWeekday

		return
	}

	t.Either = true
}

// list writes the values of a field as systemd takes them: "*" for all of them, first/step for those at the same
// distance up to the end, and ranges and values otherwise.
func list(set uint64, item field) string {
	// fewest are the values that a step is worth for.
	const fewest = 3

	if set == item.all() {
		return "*"
	}

	values := valuesOf(set)
	number := func(value int) string { return fmt.Sprintf("%02d", value) }

	if len(values) >= fewest {
		step := values[1] - values[0]
		if step > 1 && set == span(values[0], item.high, step) {
			return number(values[0]) + "/" + strconv.Itoa(step)
		}
	}

	return ranges(values, "..", number)
}

// valuesOf are the values of set, in order.
func valuesOf(set uint64) []int {
	values := make([]int, 0, bits.OnesCount64(set))
	for ; set != 0; set &= set - 1 {
		values = append(values, bits.TrailingZeros64(set))
	}

	return values
}

// ranges writes values, in order, with three or more in a row as a range, whose ends between separates.
func ranges(values []int, between string, word func(int) string) string {
	var parts []string

	for start := 0; start < len(values); {
		end := start
		for end+1 < len(values) && values[end+1] == values[end]+1 {
			end++
		}

		if end-start > 1 {
			parts = append(parts, word(values[start])+between+word(values[end]))
		} else {
			for _, value := range values[start : end+1] {
				parts = append(parts, word(value))
			}
		}

		start = end + 1
	}

	return strings.Join(parts, ",")
}

// weekdayList writes the days of the week as systemd takes them, from Monday to Sunday.
func weekdayList(set uint64) string {
	names := []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

	return ranges(valuesOf(set>>1|set&1<<(weekdays-1)), "..", func(value int) string { return names[value] })
}
