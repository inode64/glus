package emergelog_test

import (
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/inode64/glus/portage/emergelog"
)

// log has a run that merges foo from its binary package, replacing foo-1, and bar and baz at once, where a first try
// of bar failed; a depclean of qux; and lines that are left out.
const log = `1700000000: Started emerge on: Nov 14, 2023 22:13:20
1700000000:  *** emerge --update world
1700000001:  >>> emerge (1 of 3) app-misc/bar-2 to /
1700000002:  === (1 of 3) Compiling/Merging (app-misc/bar-2::/var/db/repos/gentoo/app-misc/bar/bar-2.ebuild)
1700000003:  *** exiting unsuccessfully with status '1'.
1700000004:  *** terminating.
1700000100: Started emerge on: Nov 14, 2023 22:15:00
1700000100:  *** emerge --update --jobs=2 world
1700000110:  >>> emerge (1 of 3) app-misc/foo-2 to /
1700000111:  === (1 of 3) Merging Binary (app-misc/foo-2::/var/cache/binpkgs/app-misc/foo-2.tbz2)
1700000120:  >>> emerge (2 of 3) app-misc/bar-2 to /
1700000121:  === (2 of 3) Compiling/Merging (app-misc/bar-2::/var/db/repos/gentoo/app-misc/bar/bar-2.ebuild)
1700000122:  === (9 of 9) Merging Binary
1700000130:  >>> emerge (3 of 3) app-misc/baz-1.0-r1 to /
1700000150:  >>> AUTOCLEAN: app-misc/foo:0
1700000150:  === Unmerging... (app-misc/foo-1)
1700000152:  >>> unmerge success: app-misc/foo-1
1700000155:  ::: completed emerge (1 of 3) app-misc/foo-2 to /
1700000160:  ::: completed emerge (3 of 3) app-misc/baz-1.0-r1 to /
1700000170:  ::: completed emerge (2 of 3) app-misc/bar-2 to /
1700000171:  *** exiting successfully.
1700000172:  *** terminating.
1700000200: Started emerge on: Nov 14, 2023 22:16:40
1700000200:  *** emerge --depclean app-misc/qux
1700000201:  >>> depclean
1700000205: === Unmerging... (app-misc/qux-3)
1700000207:  >>> unmerge success: app-misc/qux-3
1700000207:  ::: completed emerge (9 of 9) app-misc/never-1 to /
1700000207:  >>> unmerge success: app-misc/never-1
1700000208:  >>> emerge (1 of 1) not-a-cpv to /
1700000208:  >>> emerge (1 of 1)
1700000208: === Unmerging... (not-a-cpv)
1700000208: === Unmerging... (app-misc/open-1
no time in this line
x:  >>> emerge (1 of 1) app-misc/bad-1 to /
1700000300:  >>> emerge (1 of 1) app-misc/clock-1 to /
1700000250:  ::: completed emerge (1 of 1) app-misc/clock-1 to /
`

func describe(actions []emergelog.Action) []string {
	described := make([]string, 0, len(actions))
	for _, action := range actions {
		line := strconv.FormatInt(action.Started.Unix(), 10) + " " + string(action.Kind) + " " +
			action.CPV.String() + " " + action.Elapsed.String() + " run " + strconv.FormatInt(action.Run.Unix(), 10)
		if action.Binary {
			line += " binary"
		}

		described = append(described, line)
	}

	return described
}

func TestRead(t *testing.T) {
	t.Parallel()

	read, err := emergelog.Read(strings.NewReader(log), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"1700000150 autoclean app-misc/foo-1 2s run 1700000100",
		"1700000110 merge app-misc/foo-2 45s run 1700000100 binary",
		"1700000130 merge app-misc/baz-1.0-r1 30s run 1700000100",
		"1700000120 merge app-misc/bar-2 50s run 1700000100",
		"1700000205 unmerge app-misc/qux-3 2s run 1700000200",
	}

	got := describe(read.Actions)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("Read() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The first try of bar failed, and its run ended.
	if len(read.Unfinished) != 0 {
		t.Fatalf("Read() left unfinished\n%s", strings.Join(describe(read.Unfinished), "\n"))
	}

	for index, action := range read.Actions {
		step, total, previous := 0, 0, ""

		switch index {
		case 1:
			step, total, previous = 1, 3, "1"
		case 2:
			step, total = 3, 3
		case 3:
			step, total = 2, 3
		}

		if action.Step != step || action.Total != total || action.Previous != previous {
			t.Errorf("action %d = %+v; want batch %d/%d and previous %q", index, action, step, total, previous)
		}
	}
}

func TestReadReplacements(t *testing.T) {
	t.Parallel()

	const success = "success"

	for _, test := range []struct {
		name, before, during, unmerge, success, old, next, want string
	}{
		{name: "upgrade", before: "", during: "", old: "1", next: "2", unmerge: "  ", success: success, want: "1"},
		{name: "reinstall", before: "", during: "", old: "2", next: "2", unmerge: "  ", success: success, want: "2"},
		{name: "revision", before: "", during: "", old: "2-r1", next: "2-r2", unmerge: "  ", success: success, want: "2-r1"},
		{name: "downgrade", before: "", during: "", old: "2", next: "1", unmerge: "  ", success: success, want: "2"},
		{name: "explicit removal", before: "", during: "", old: "1", next: "2", unmerge: " ", success: success, want: ""},
		{name: "failed removal", before: "", during: "", old: "1", next: "2", unmerge: "  ", success: "FAILURE", want: ""},
		{
			name: "concurrent slots are ambiguous", before: "", old: "1", next: "2", unmerge: "  ", success: success, want: "",
			during: "1700000011:  >>> emerge (2 of 2) app-misc/foo-3 to /\n",
		},
		{
			name: "a completed merge is not a previous version", during: "", old: "1", next: "2", unmerge: " ",
			success: success, want: "",
			before: "1700000001:  >>> emerge (1 of 1) app-misc/foo-9 to /\n" +
				"1700000002:  ::: completed emerge (1 of 1) app-misc/foo-9 to /\n",
		},
		{
			name: "a terminated build is not ambiguous", during: "", old: "1", next: "2", unmerge: "  ",
			success: success, want: "1",
			before: "1700000001:  >>> emerge (1 of 1) app-misc/foo-9 to /\n" +
				"1700000002:  *** terminating.\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			text := test.before + "1700000010:  >>> emerge (1 of 2) app-misc/foo-" + test.next + " to /\n" +
				test.during + "1700000020:" + test.unmerge + "=== Unmerging... (app-misc/foo-" + test.old + ")\n" +
				"1700000021:  >>> unmerge " + test.success + ": app-misc/foo-" + test.old + "\n" +
				"1700000030:  ::: completed emerge (1 of 2) app-misc/foo-" + test.next + " to /\n"

			read, err := emergelog.Read(strings.NewReader(text), time.Time{})
			if err != nil || len(read.Actions) == 0 {
				t.Fatalf("Read() = %+v, %v", read, err)
			}

			last := read.Actions[len(read.Actions)-1]
			if last.Previous != test.want || last.Step != 1 || last.Total != 2 {
				t.Fatalf("last merge = %+v; want previous %q and batch 1/2", last, test.want)
			}
		})
	}
}

func TestReadTellsWhatAMergeReplacesAfterAnOldFailure(t *testing.T) {
	t.Parallel()

	// The first run was killed, so that no run settles, and the build of b-2 failed long ago.
	log, err := emergelog.Read(strings.NewReader(`1600000000:  *** emerge app-misc/a
1600000001:  >>> emerge (1 of 1) app-misc/a-1 to /
1650000000:  *** emerge app-misc/b
1650000001:  >>> emerge (1 of 1) app-misc/b-2 to /
1650000005:  *** terminating.
1700000000:  *** emerge --update world
1700000001:  >>> emerge (1 of 3) app-misc/b-3 to /
1700000050:  === (1 of 3) Merging (app-misc/b-3::/usr/portage/app-misc/b/b-3.ebuild)
1700000060:  === Unmerging... (app-misc/b-1)
1700000061:  >>> unmerge success: app-misc/b-1
1700000062:  ::: completed emerge (1 of 3) app-misc/b-3 to /
1700000070:  >>> emerge (2 of 3) app-misc/b-4 to /
1700000071:  === (2 of 3) Merging Binary (app-misc/b-4::/var/cache/binpkgs/app-misc/b-4.gpkg.tar)
1700000072:  === Unmerging... (app-misc/b-3)
1700000073:  >>> unmerge success: app-misc/b-3
1700000074:  ::: completed emerge (2 of 3) app-misc/b-4 to /
`), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	var replaced []string

	for _, action := range log.Actions {
		if action.Kind == emergelog.Merge {
			replaced = append(replaced, action.Previous+" -> "+action.CPV.Version)
		}
	}

	if want := []string{"1 -> 3", "3 -> 4"}; !slices.Equal(replaced, want) {
		t.Errorf("replaced %q; want %q", replaced, want)
	}
}

func TestReadTellsWhatAMergeReplacesAfterOneThatWasKilled(t *testing.T) {
	t.Parallel()

	// The first run was killed while it copied the files of b-2: it never ends, and the next keeps no run settled.
	log, err := emergelog.Read(strings.NewReader(`1600000000:  *** emerge app-misc/b
1600000001:  >>> emerge (1 of 1) app-misc/b-2 to /
1600000050:  === (1 of 1) Merging (app-misc/b-2::/usr/portage/app-misc/b/b-2.ebuild)
1700000000:  *** emerge --update world
1700000001:  >>> emerge (1 of 3) app-misc/b-3 to /
1700000050:  === (1 of 3) Merging (app-misc/b-3::/usr/portage/app-misc/b/b-3.ebuild)
1700000060:  === Unmerging... (app-misc/b-1)
1700000061:  >>> unmerge success: app-misc/b-1
1700000062:  ::: completed emerge (1 of 3) app-misc/b-3 to /
`), time.Time{})
	if err != nil || len(log.Actions) != 2 || log.Actions[1].Previous != "1" {
		t.Errorf("Read() = %+v, %v; want b-3 to replace b-1", log.Actions, err)
	}
}

func TestReadSettlesWhenEveryRunEnded(t *testing.T) {
	t.Parallel()

	// Two runs at once: the first fails to merge foo and ends, while the second merges bar; then it ends too.
	lines := []string{
		"1700000000:  *** emerge --oneshot app-misc/foo",
		"1700000001:  >>> emerge (1 of 1) app-misc/foo-1 to /",
		"1700000002:  *** emerge --oneshot app-misc/bar",
		"1700000003:  >>> emerge (1 of 1) app-misc/bar-1 to /",
		"1700000004:  *** exiting unsuccessfully with status '1'.",
		"1700000004:  *** terminating.",
		"1700000005:  *** terminating.",
		"1700000006:  >>> emerge (1 of 1) app-misc/baz-1 to /",
	}

	for _, test := range []struct {
		want  string
		lines int
	}{
		{lines: 4, want: "app-misc/foo-1 app-misc/bar-1"},
		{lines: 6, want: "app-misc/foo-1 app-misc/bar-1"},
		{lines: 7, want: ""},
		// The log begins within a run: its first end ends it.
		{lines: 8, want: "app-misc/baz-1"},
	} {
		text := strings.Join(lines[:test.lines], "\n")
		if test.lines == len(lines) {
			text = strings.Join(lines[5:], "\n")
		}

		read, err := emergelog.Read(strings.NewReader(text), time.Time{})
		if err != nil {
			t.Fatal(err)
		}

		names := make([]string, 0, len(read.Unfinished))
		for _, action := range read.Unfinished {
			names = append(names, action.CPV.String())
		}

		if strings.Join(names, " ") != test.want {
			t.Errorf("Read() of %d lines left unfinished %q; want %q", test.lines, names, test.want)
		}
	}
}

func TestReadTellsABinaryPackageThatIsFetched(t *testing.T) {
	t.Parallel()

	// emerge --getbinpkg fetches the package before it merges it, and the log tells it.
	read, err := emergelog.Read(strings.NewReader(`1700000000:  *** emerge --getbinpkg www-client/chromium
1700000010:  >>> emerge (1 of 1) www-client/chromium-140.0 to /
1700000010:  --- (1 of 1) Fetching Binary (www-client/chromium-140.0::/var/cache/binpkgs/chromium-140.0.gpkg.tar)
`), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(describe(read.Unfinished), "\n")
	if got != "1700000010 merge www-client/chromium-140.0 0s run 1700000000 binary" {
		t.Errorf("Read() left unfinished %q", got)
	}
}

func TestReadTellsUnfinishedInTheirOrder(t *testing.T) {
	t.Parallel()

	// Log order survives both a tie between parallel jobs and the clock going back.
	read, err := emergelog.Read(strings.NewReader(`1700000000:  *** emerge --jobs=3 world
1700000001:  >>> emerge (1 of 3) app-misc/foo-1 to /
1700000001:  >>> emerge (2 of 3) app-misc/bar-1 to /
1700000001:  === (2 of 3) Merging Binary (app-misc/bar-1::/var/cache/binpkgs/app-misc/bar-1.tbz2)
1700000002: === Unmerging... (app-misc/qux-1)
1700000003:  >>> emerge (3 of 3) app-misc/baz-1 to /
1700000001: === Unmerging... (app-misc/old-1)
`), time.Time{})
	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(describe(read.Unfinished), "\n")
	if got != `1700000001 merge app-misc/foo-1 0s run 1700000000
1700000001 merge app-misc/bar-1 0s run 1700000000 binary
1700000002 unmerge app-misc/qux-1 0s run 1700000000
1700000003 merge app-misc/baz-1 0s run 1700000000
1700000001 unmerge app-misc/old-1 0s run 1700000000` {
		t.Fatalf("Read() left unfinished\n%s", got)
	}
}

func TestReadLongLines(t *testing.T) {
	t.Parallel()

	// The arguments of an emerge run can be long; a line beyond 16 MiB is not a log.
	long := "1700000000:  *** emerge " + strings.Repeat("app-misc/foo ", 1<<16) + "\n" +
		"1700000001:  >>> emerge (1 of 1) app-misc/foo-1 to /\n" +
		"1700000002:  ::: completed emerge (1 of 1) app-misc/foo-1 to /\n"

	read, err := emergelog.Read(strings.NewReader(long), time.Time{})
	if err != nil || len(read.Actions) != 1 {
		t.Fatalf("Read() of a long line = %v, %v", describe(read.Actions), err)
	}

	_, err = emergelog.Read(strings.NewReader("1:"+strings.Repeat("x", 16<<20+1)), time.Time{})
	if err == nil {
		t.Fatal("Read() of a line beyond 16 MiB succeeded")
	}

	_, err = emergelog.Read(iotest.ErrReader(io.ErrUnexpectedEOF), time.Time{})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Read() error = %v; want %v", err, io.ErrUnexpectedEOF)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(log)

	f.Fuzz(func(t *testing.T, text string) {
		read, err := emergelog.Read(strings.NewReader(text), time.Time{})
		if err != nil {
			return
		}

		for _, action := range append(read.Actions, read.Unfinished...) {
			if action.Elapsed < 0 || action.CPV.Name == "" || action.Binary && action.Kind != emergelog.Merge {
				t.Fatalf("Read(%q) = %+v", text, action)
			}
		}

		for _, action := range read.Unfinished {
			if action.Elapsed != 0 {
				t.Fatalf("Read(%q) left unfinished %+v", text, action)
			}
		}
	})
}

// BenchmarkRead reads a log of 20000 runs like those of log, as one of years of updates.
func BenchmarkRead(b *testing.B) {
	text := strings.Repeat(log, 20000)

	b.SetBytes(int64(len(text)))

	for b.Loop() {
		_, err := emergelog.Read(strings.NewReader(text), time.Time{})
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestReadTellsTheLastUpdateOfTheSystem(t *testing.T) {
	t.Parallel()

	const (
		world   = "  *** emerge --newuse --update --deep --exclude=dev-lang/php python --verbose @world\n"
		success = "  *** exiting successfully.\n"
		failure = "  *** exiting unsuccessfully with status '1'.\n"
		end     = "  *** terminating.\n"
	)

	for name, test := range map[string]struct {
		log  string
		want int64
	}{
		"world":  {log: "1700000100:" + world + "1700000200:" + success + "1700000201:" + end, want: 1700000100},
		"system": {log: "1700000100:  *** emerge --update --oneshot system\n1700000200:" + success, want: 1700000100},
		"one that fails after": {
			log: "1700000100:" + world + "1700000200:" + success + "1700000201:" + end +
				"1700000300:" + world + "1700000400:" + failure + "1700000401:" + end,
			want: 1700000100,
		},
		"none that ends":    {log: "1700000100:" + world, want: 0},
		"another action":    {log: "1700000100:  *** emerge --deep --depclean @world\n1700000200:" + success, want: 0},
		"some packages":     {log: "1700000100:  *** emerge --update app-misc/world\n1700000200:" + success, want: 0},
		"only downloads":    {log: "1700000100:  *** emerge --update --fetchonly world\n1700000200:" + success, want: 0},
		"only builds":       {log: "1700000100:  *** emerge --update --buildpkgonly world\n1700000200:" + success, want: 0},
		"only dependencies": {log: "1700000100:  *** emerge --update --onlydeps world\n1700000200:" + success, want: 0},
		"the end of another": {
			// The log does not tell whose end it is.
			log: "1700000100:" + world + "1700000110:  *** emerge app-misc/foo\n1700000120:" + success +
				"1700000121:" + end + "1700000200:" + failure + "1700000201:" + end,
			want: 0,
		},
		"after a killed run": {
			log: "1600000000:  *** emerge app-misc/foo\n1650000000:  *** emerge app-misc/bar\n1650000001:" + end +
				"1700000100:" + world + "1700000200:" + success,
			want: 1700000100,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			read, err := emergelog.Read(strings.NewReader(test.log), time.Time{})
			if err != nil {
				t.Fatal(err)
			}

			if test.want == 0 && !read.Updated.IsZero() || test.want != 0 && read.Updated.Unix() != test.want {
				t.Errorf("Updated = %v; want %d", read.Updated, test.want)
			}
		})
	}
}
