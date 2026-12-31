package unitfile_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	packaged    = "/usr/lib/systemd/system/job@.service"
	local       = "/etc/systemd/system/job@"
	serviceUser = "Service.User"
	webUser     = "web"
	binA        = "/bin/a"
)

// The directories of units, that of the packages and that of the system.
const (
	unitsOfPackages = "/usr/lib/systemd/system/"
	unitsOfHost     = "/etc/systemd/system/"
)

func TestReadSettings(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, packaged, "# Comment\n[Unit]\nDescription = A job\n\n[Service]\nExecStart=/bin/a \\\n"+
		"# In between\n  b\nEnvironment=A=1\nEnvironment=B=2\nUser=web\nwrong\n")
	vdbtest.File(t, dir, packaged+".d/10-more.conf", "[Service]\nUser=hidden\n")
	vdbtest.File(t, dir, local+".service.d/10-more.conf", "[Service]\nEnvironment=\nEnvironment=C=3\n")
	vdbtest.File(t, dir, local+"x.service.d/20-own.conf", "[Service]\nUser=root\n")
	vdbtest.File(t, dir, local+"x.service.d/README", "[Service]\nUser=nobody\n")

	root := vdbtest.Root(t, dir)

	unit, found := unitfile.Find(root, "job@x.service")
	if !found {
		t.Fatal("Find() finds no unit")
	}

	got := unitfile.ReadSettings(root, unit)
	want := unitfile.Settings{
		"Unit.Description": {"A job"}, "Service.ExecStart": {"/bin/a  b"}, "Service.Environment": {"C=3"},
		serviceUser: {webUser, "root"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadSettings() = %q; want %q", got, want)
	}

	if user, none := got.Last(serviceUser), got.Last("Service.Group"); user != "root" || none != "" {
		t.Errorf("Last() = %q and %q; want root and nothing", user, none)
	}
}

func TestCommands(t *testing.T) {
	t.Parallel()

	for text, want := range map[string][][]string{
		"":                               {nil},
		"/bin/a  b\tc":                   {{binA, "b", "c"}},
		`/bin/sh -c "a 'b' \"c\" \x41"`:  {{"/bin/sh", "-c", `a 'b' "c" A`}},
		`'a "b' c\sd e"f g"h ''`:         {{`a "b`, "c d", "ef gh", ""}},
		"/bin/a b ; /bin/c":              {{binA, "b"}, {"/bin/c"}},
		`find / -exec ls {} \; -print`:   {{"find", "/", "-exec", "ls", "{}", ";", "-print"}},
		`sh -c "a\nb\tc" $A ${B} $$ %% `: {{"sh", "-c", "a\nb\tc", "$A", "${B}", "$$", "%%"}},
	} {
		got, err := unitfile.Commands(text)
		if err != nil || len(got) != len(want) {
			t.Errorf("Commands(%q) = %q, %v; want %q", text, got, err, want)

			continue
		}

		for index := range want {
			if strings.Join(got[index], "|") != strings.Join(want[index], "|") {
				t.Errorf("Commands(%q) = %q; want %q", text, got, want)
			}
		}
	}

	for _, text := range []string{`"a`, `'a`, `a\`, `\q`, `\x4`, `\xzz`} {
		got, err := unitfile.Commands(text)
		if err == nil {
			t.Errorf("Commands(%q) = %q; want an error", text, got)
		}
	}
}

func TestCommandsHandlesTabAfterSemicolonAndTrailingSemicolon(t *testing.T) {
	t.Parallel()

	got, err := unitfile.Commands("/bin/a ;\t/bin/b ;")
	want := [][]string{{binA}, {"/bin/b"}}

	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Commands with tab/trailing semicolon = %q, %v; want %q", got, err, want)
	}

	got, err = unitfile.Commands("find / -exec ls {} \\;\t-print")
	want = [][]string{{"find", "/", "-exec", "ls", "{}", ";", "-print"}}

	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Commands with escaped semicolon+tab = %q, %v; want %q", got, err, want)
	}
}

func TestTemplatePrefixDropInKeepsAtSign(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, unitsOfPackages+"foo-bar@.service", "[Service]\nUser=web\n")
	vdbtest.File(t, dir, unitsOfHost+"foo-@.service.d/10-prefix.conf", "[Service]\nNice=5\n")
	vdbtest.File(t, dir, unitsOfHost+"foo-.service.d/20-wrong.conf", "[Service]\nUser=wrong\n")
	vdbtest.File(t, dir, unitsOfHost+"foo-@inst.service.d/30-wrong.conf", "[Service]\nGroup=wrong\n")

	root := vdbtest.Root(t, dir)

	unit, found := unitfile.Find(root, "foo-bar@inst.service")
	if !found {
		t.Fatal("Find() finds no template unit")
	}

	got := unitfile.ReadSettings(root, unit)
	want := unitfile.Settings{serviceUser: {webUser}, "Service.Nice": {"5"}}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadSettings(foo-bar@inst.service) = %q; want %q", got, want)
	}
}

// FuzzCommands reads the command line that CommandLine writes for any words.
func FuzzCommands(f *testing.F) {
	f.Add("/bin/sh", `a "b" 'c' \d $e %f`)
	f.Add(";", "a\nb\tc\rd")

	f.Fuzz(func(t *testing.T, first, second string) {
		if strings.ContainsAny(first+second, "\x00") {
			t.Skip()
		}

		got, err := unitfile.Commands(unitfile.CommandLine([]string{first, second}))
		if err != nil || len(got) != 1 || len(got[0]) != 2 {
			t.Fatalf("Commands() of %q and %q = %q, %v", first, second, got, err)
		}

		for index, word := range []string{first, second} {
			read := strings.NewReplacer("$$", "$", "%%", "%").Replace(got[0][index])
			if read != word {
				t.Errorf("Commands() reads %q as %q", word, read)
			}
		}
	})
}

// A drop-in can be a link, one to /dev/null hides that of a package, and a directory serves several units.
func TestDropInsOfSystemd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, unitsOfPackages+"job-a.service", "[Service]\nUser=web\n")
	vdbtest.File(t, dir, unitsOfPackages+"job-a.service.d/10-user.conf", "[Service]\nUser=hidden\n")
	vdbtest.Link(t, dir, unitsOfHost+"job-a.service.d/10-user.conf", "/dev/null")
	vdbtest.File(t, dir, "/srv/conf/nice.conf", "[Service]\nNice=5\n")
	vdbtest.Link(t, dir, unitsOfHost+"job-a.service.d/20-nice.conf", "/srv/conf/nice.conf")
	vdbtest.File(t, dir, unitsOfHost+"job-a.service.d/old/30-user.conf", "[Service]\nUser=old\n")
	vdbtest.File(t, dir, unitsOfHost+"job-.service.d/40-umask.conf", "[Service]\nUMask=077\n")
	vdbtest.File(t, dir, unitsOfHost+"service.d/50-group.conf", "[Service]\nGroup=all\n")

	root := vdbtest.Root(t, dir)

	unit, found := unitfile.Find(root, "job-a.service")
	if !found {
		t.Fatal("Find() finds no unit")
	}

	got := unitfile.ReadSettings(root, unit)
	want := unitfile.Settings{
		serviceUser: {webUser}, "Service.Nice": {"5"}, "Service.UMask": {"077"}, "Service.Group": {"all"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadSettings() = %q; want %q", got, want)
	}
}

// An empty time drops all of the times of a timer, and an empty condition all of the conditions.
func TestAnEmptyValueDropsItsList(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, unitsOfPackages+"job.timer", "[Unit]\nConditionPathExists=/a\nConditionHost=b\nAssertHost=c\n"+
		"[Timer]\nOnBootSec=15min\nOnUnitActiveSec=1d\nOnClockChange=yes\n")
	vdbtest.File(t, dir, unitsOfHost+"job.timer.d/override.conf",
		"[Unit]\nConditionPathExists=\n[Timer]\nOnCalendar=\nOnCalendar=weekly\n")

	root := vdbtest.Root(t, dir)
	unit, _ := unitfile.Find(root, "job.timer")

	got := unitfile.ReadSettings(root, unit)
	want := unitfile.Settings{
		"Unit.AssertHost": {"c"}, "Timer.OnCalendar": {"weekly"}, "Timer.OnClockChange": {"yes"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadSettings() = %q; want %q", got, want)
	}
}

// A unit whose last line ends in a backslash still has the setting of that line for systemd.
func TestTheLastLineEndsInABackslash(t *testing.T) {
	t.Parallel()

	for _, end := range []string{"", "\n"} {
		dir := t.TempDir()
		unit := unitfile.Unit{Name: "a.timer", File: "/etc/systemd/system/a.timer"}
		vdbtest.File(t, dir, unit.File, "[Timer]\nOnCalendar=daily \\"+end)

		got := unitfile.ReadSettings(vdbtest.Root(t, dir), unit)
		if want := []string{"daily"}; !slices.Equal(got["Timer.OnCalendar"], want) {
			t.Errorf("ReadSettings() of a unit that ends in %q = %q; want OnCalendar %q", end, got, want)
		}
	}
}
