package crontab_test

import (
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/internal/crontab"
)

func TestCalendarsAsFields(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ calendars, want string }{
		{"daily", "0 0 * * *"},
		{"minutely", always},
		{"Hourly", "0 * * * *"},
		{"weekly UTC", "0 0 * * 1 UTC"},
		{"monthly", "0 0 1 * *"},
		{"quarterly", "0 0 1 1,4,7,10 *"},
		{"semi-annually", "0 0 1 1,7 *"},
		{"annually", "0 0 1 1 *"},
		{"*-*-* 02:10:00", nightly},
		{"02:10", nightly},
		{"*:0/10", frequently},
		{"*:5/10", "5,15,25,35,45,55 * * * *"},
		{"8..18/2:30", "30 8,10,12,14,16,18 * * *"},
		{"Mon-Fri 9:00", "0 9 * * 1-5"},
		{"Mon..Fri,sunday", "0 0 * * 0-5"},
		{"Sat,Sun 1:00 Europe/Madrid", "0 1 * * 0,6 Europe/Madrid"},
		{"*-02-29", "0 0 29 2 *"},
		{"02-29 1:00", "0 1 29 2 *"},
		{"*-*-02/2 0:0:30", "0 0 2,4,6,8,10,12,14,16,18,20,22,24,26,28,30 * * +30s"},
		// Several calendars become a line when it tells the times of them all, and as many lines otherwise.
		{"9:00 | 21:00", "0 9,21 * * *"},
		{"Mon 9:00 | Tue 9:00 | daily", "0 9 * * 1,2 | 0 0 * * *"},
		{"Mon *-*-* 4:00 | *-*-1 4:00", "0 4 1 * 1"},
		{"Mon 4:00 | *-*-* 4:00", "0 4 * * *"},
	} {
		schedules, second, err := crontab.Calendars(strings.Split(test.calendars, " | "))
		if err != nil {
			t.Errorf("Calendars(%q) = %v", test.calendars, err)

			continue
		}

		lines := make([]string, 0, len(schedules))
		for _, schedule := range schedules {
			lines = append(lines, strings.TrimSpace(schedule.Times.Fields()+" "+schedule.Zone))
		}

		got := strings.Join(lines, " | ")
		if second > 0 {
			got += " +" + second.String()
		}

		if got != test.want {
			t.Errorf("Calendars(%q) = %q; want %q", test.calendars, got, test.want)
		}
	}
}

func TestCalendarsThatCronCannotFollow(t *testing.T) {
	t.Parallel()

	for calendars, want := range map[string]string{
		"2027-*-* 0:0":            "runs only in some years",
		"*-*~1 0:0":               "counts the days from the end of the month",
		"*:*:0/20":                "runs several times in a minute",
		"9:00 UTC | 9:00":         "has calendars in several time zones, or at several seconds",
		"9:00 | 9:00:30":          "has calendars in several time zones, or at several seconds",
		"Mon 9:00 | *-*-1 *:0":    "has calendars that share some of their times",
		"":                        noCalendar,
		"never":                   noCalendar,
		"25:00":                   noCalendar,
		"1:2:3:4":                 noCalendar,
		"*-13-1":                  noCalendar,
		"1-2-3-4":                 noCalendar,
		"*-*-0":                   noCalendar,
		"5..2:00":                 noCalendar,
		"*:0/0":                   noCalendar,
		"*/2:00":                  noCalendar,
		"16/11:00":                noCalendar,
		"*-*-20/12 0:0":           noCalendar,
		"Sun..Mon 9:00":           noCalendar,
		"9:00 *-*-*":              noCalendar,
		"9:00:0.5":                noCalendar,
		"99999999999999999999:00": noCalendar,
	} {
		_, _, err := crontab.Calendars(strings.Split(calendars, " | "))
		if err == nil || err.Error() != want {
			t.Errorf("Calendars(%q) = %v; want %q", calendars, err, want)
		}
	}
}

func TestEvery(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want     string
		distance time.Duration
	}{
		{always, time.Minute},
		{frequently, 10 * time.Minute},
		{"*/30 * * * *", 30 * time.Minute},
		{"0 * * * *", time.Hour},
		{"0 */6 * * *", 6 * time.Hour},
		{"0 0 * * *", 24 * time.Hour},
		{"0 0 * * 0", 7 * 24 * time.Hour},
		{"", 7 * time.Minute},
		{"", 90 * time.Minute},
		{"", 5 * time.Hour},
		{"", 48 * time.Hour},
		{"", 30 * time.Second},
		{"", 90 * time.Second},
		{"", 30 * 24 * time.Hour},
	} {
		times := crontab.Every(test.distance)

		got := ""
		if times != nil {
			got = times.Fields()
		}

		if got != test.want {
			t.Errorf("Every(%s) = %q; want %q", test.distance, got, test.want)
		}
	}
}

// FuzzCalendars reads what Calendars writes for any times, and then the fields as each cron does: they stay the same.
func FuzzCalendars(f *testing.F) {
	f.Add(uint64(1), uint64(1), uint64(2), uint64(2), uint64(1), false)
	f.Add(uint64(1<<60-1), uint64(1<<24-1), uint64(0xaaaaaaa), uint64(1<<13-2), uint64(3), true)

	f.Fuzz(func(t *testing.T, minutes, hours, days, months, weekdays uint64, either bool) {
		times := crontab.Times{
			Minutes: minutes & (1<<60 - 1), Hours: hours & (1<<24 - 1), Days: days & (1<<32 - 2),
			Months: months & (1<<13 - 2), Weekdays: weekdays & (1<<7 - 1), Either: false,
		}
		if times.Minutes == 0 || times.Hours == 0 || times.Days == 0 || times.Months == 0 || times.Weekdays == 0 {
			t.Skip()
		}

		times.Either = either && times.Limited()

		schedules, _, err := crontab.Calendars(times.Calendars())
		if err != nil || len(schedules) != 1 || *schedules[0].Times != times {
			t.Errorf("Calendars(%q) = %+v, %v; want %+v", times.Calendars(), schedules, err, times)
		}

		checkFields(t, times)
	})
}

// checkFields has each cron read the fields of times.
func checkFields(t *testing.T, times crontab.Times) {
	t.Helper()

	lines := map[string]string{crontab.Fcron: times.Fields() + " " + command}
	if times.Either {
		lines[crontab.Fcron] = "&dayor " + lines[crontab.Fcron]
	}

	// The crons that come from that of Vixie take any of the two days.
	if !times.Limited() {
		lines[crontab.Cronie] = times.Fields() + " root " + command
	}

	for cron, line := range lines {
		got := *one(t, cron, line).Schedule.Times
		if got != times {
			t.Errorf("%s reads %q as %+v; want %+v", cron, line, got, times)
		}
	}
}
