package unitfile_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	packaged = "/usr/lib/systemd/system/job@.service"
	local    = "/etc/systemd/system/job@"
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
		"Service.User": {"web", "root"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadSettings() = %q; want %q", got, want)
	}

	if user, none := got.Last("Service.User"), got.Last("Service.Group"); user != "root" || none != "" {
		t.Errorf("Last() = %q and %q; want root and nothing", user, none)
	}
}

func TestCommands(t *testing.T) {
	t.Parallel()

	for text, want := range map[string][][]string{
		"":                               {nil},
		"/bin/a  b\tc":                   {{"/bin/a", "b", "c"}},
		`/bin/sh -c "a 'b' \"c\" \x41"`:  {{"/bin/sh", "-c", `a 'b' "c" A`}},
		`'a "b' c\sd e"f g"h ''`:         {{`a "b`, "c d", "ef gh", ""}},
		"/bin/a b ; /bin/c":              {{"/bin/a", "b"}, {"/bin/c"}},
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
