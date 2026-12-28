package vdb_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

func TestParseContentsLine(t *testing.T) {
	t.Parallel()

	tests := map[string]pkgdb.Entry{
		"dir /usr/share/doc": {Path: "/usr/share/doc", Target: "", MD5: "", MTime: 0, Type: pkgdb.Dir},
		"dev /dev/null":      {Path: "/dev/null", Target: "", MD5: "", MTime: 0, Type: pkgdb.Dev},
		"fif /run/initctl":   {Path: "/run/initctl", Target: "", MD5: "", MTime: 0, Type: pkgdb.Fif},
		"obj /usr/share/My File.txt d41d8cd98f00b204e9800998ecf8427e 1700000000": {
			Path: "/usr/share/My File.txt", Target: "", MD5: "d41d8cd98f00b204e9800998ecf8427e", MTime: 1700000000,
			Type: pkgdb.Obj,
		},
		"sym /usr/bin/a -> b -> ../lib/c d 1700000001": {
			Path: "/usr/bin/a -> b", Target: "../lib/c d", MD5: "", MTime: 1700000001, Type: pkgdb.Sym,
		},
		"sym /lib/libz.so -> libz.so.1 (33188, 1L, 2L, 1, 0, 0, 7L, 1, 1100000000, 1)": {
			Path: "/lib/libz.so", Target: "libz.so.1", MD5: "", MTime: 1100000000, Type: pkgdb.Sym,
		},
		"obj /usr/lib/\xff.so 0 1": {Path: "/usr/lib/\xff.so", Target: "", MD5: "0", MTime: 1, Type: pkgdb.Obj},
	}

	for line, want := range tests {
		got, err := vdb.ParseContentsLine(line)
		if err != nil || got != want {
			t.Fatalf("ParseContentsLine(%q) = %+v, %v; want %+v", line, got, err, want)
		}
	}
}

func TestParseContentsLineRejectsMalformedLines(t *testing.T) {
	t.Parallel()

	malformed := []string{
		"", "dir", "dir relative", "obj /a 1", "obj /a md5 x", "obj /a md5 -1", "sym /a b 1", "sym /a ->  1",
		"sym /a -> b c", "sym /a -> b (1, 2)", "pipe /a", "obj  md5 1",
	}
	for _, line := range malformed {
		got, err := vdb.ParseContentsLine(line)
		if !errors.Is(err, vdb.ErrMalformed) {
			t.Fatalf("ParseContentsLine(%q) = %+v, %v; want ErrMalformed", line, got, err)
		}
	}
}

func TestReadContentsSkipsMalformedLines(t *testing.T) {
	t.Parallel()

	input := "dir /etc\n\nnonsense\nobj /etc/motd 0 1\n"

	var paths []string

	skipped, err := vdb.ReadContents(strings.NewReader(input), func(entry pkgdb.Entry) error {
		paths = append(paths, entry.Type.String()+" "+entry.Path)

		return nil
	})
	if err != nil || skipped != 1 || strings.Join(paths, ",") != "dir /etc,obj /etc/motd" {
		t.Fatalf("ReadContents() = %d, %v, %q", skipped, err, paths)
	}
}

var errStop = errors.New("stop")

func TestReadContentsStopsOnErrors(t *testing.T) {
	t.Parallel()

	_, err := vdb.ReadContents(strings.NewReader("dir /a\ndir /b\n"), func(pkgdb.Entry) error { return errStop })
	if !errors.Is(err, errStop) {
		t.Fatalf("ReadContents() error = %v; want the callback error", err)
	}

	_, err = vdb.ReadContents(strings.NewReader("dir /"+strings.Repeat("x", 1<<20)), func(pkgdb.Entry) error {
		return nil
	})
	if err == nil {
		t.Fatal("ReadContents() accepted a line longer than 1 MiB")
	}

	if pkgdb.EntryType(0).String() != "unknown" {
		t.Fatal("EntryType(0) has a keyword")
	}
}

func FuzzParseContentsLine(f *testing.F) {
	seeds := []string{
		"dir /usr", "obj /a b c d41d8cd98f00b204e9800998ecf8427e 17", "sym /a -> b 1", "fif /p", "dev /d",
		"sym /lib/libz.so -> libz.so.1 (33188, 1L, 2L, 1, 0, 0, 7L, 1, 1100000000, 1)",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, line string) {
		entry, err := vdb.ParseContentsLine(line)
		if err != nil {
			return
		}

		written := string(vdb.AppendContentsLine(nil, entry))

		again, err := vdb.ParseContentsLine(written)
		if err != nil || again != entry {
			t.Fatalf("%q parsed as %+v, written as %q, parsed again as %+v, %v", line, entry, written, again, err)
		}
	})
}

func FuzzReadContents(f *testing.F) {
	f.Add("dir /etc\nobj /etc/motd 0 1\n\nsym /a -> b 2\n")

	f.Fuzz(func(t *testing.T, input string) {
		entries := 0

		skipped, err := vdb.ReadContents(strings.NewReader(input), func(pkgdb.Entry) error {
			entries++

			return nil
		})
		if err == nil && entries+skipped > strings.Count(input, "\n")+1 {
			t.Fatalf("%d entries and %d skipped lines from %d lines", entries, skipped, strings.Count(input, "\n")+1)
		}
	})
}

// Trigger: a crash or a full disk cuts CONTENTS in the middle of its last line, and what is left of that line still
// has the form of one: "dir /srv/sha", or an obj whose time lost its last digits. Portage ends every line with a
// newline. The other lines are gone, and nothing told that the record is damaged. A line with NUL bytes, which some
// file systems leave where a write did not end, is corrupt for Portage too, whatever its form.
func TestReadContentsTellsACutRecord(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		input, want string
		skipped     int
	}{
		{input: "dir /srv\nobj /srv/a d41d8cd98f00b204e9800998ecf8427e 1700000000\n", want: "/srv /srv/a", skipped: 0},
		{input: "dir /srv\nobj /srv/a d41d8cd98f00b204e9800998ecf8427e 1700", want: "/srv", skipped: 1},
		{input: "dir /srv\ndir /srv/sha", want: "/srv", skipped: 1},
		{input: "dir /srv\ndir /srv/sha\x00\x00\x00re\ndir /srv/b\n", want: "/srv /srv/b", skipped: 1},
		{input: "", want: "", skipped: 0},
		{input: "\n", want: "", skipped: 0},
	} {
		var paths []string

		skipped, err := vdb.ReadContents(strings.NewReader(test.input), func(entry pkgdb.Entry) error {
			paths = append(paths, entry.Path)

			return nil
		})
		if err != nil || skipped != test.skipped || strings.Join(paths, " ") != test.want {
			t.Errorf("ReadContents(%q) = %q, %d skipped, %v; want %q, %d", test.input, paths, skipped, err, test.want,
				test.skipped)
		}
	}
}
