package lostfilescmd

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	// clearing is a name that a user may give a file or a process, and that clears the screen of who reads it.
	clearing = "a\x1b[2J"
	// heldFile is a lost file that holder keeps open.
	heldFile = "/usr/bin/" + clearing
)

// holder makes process 300 of the tree at dir, a program of app-misc/foo without a terminal, write heldFile.
func holder(t *testing.T, dir string) {
	t.Helper()

	for name, target := range map[string]string{
		"/proc/self/ns/mnt": "mnt:[1]", "/proc/300/ns/mnt": "mnt:[1]", "/proc/300/exe": "/usr/share/foo/a b.txt",
		"/proc/300/fd/3": heldFile,
	} {
		vdbtest.Link(t, dir, name, target)
	}

	for name, content := range map[string]string{
		"/proc/300/comm": clearing + "\n", "/proc/300/stat": "300 (" + clearing + ") S 1 1 1 0 -1",
		"/proc/300/fdinfo/3": "pos:\t0\nflags:\t0102001\n",
	} {
		vdbtest.File(t, dir, name, content)
	}
}

func TestExplainQuotesTheNamesThatAUserChose(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, heldFile, "")
	holder(t, dir)

	opts, err := parse([]string{rootFlag, dir})
	if err != nil {
		t.Fatal(err)
	}

	opts.mountInfo = mountinfo

	for accept, want := range map[bool]string{
		false: `path: $'/usr/bin/a\x1b[2J'` + "\n" + `open by: 300 $'a\x1b[2J' (/usr/share/foo/a b.txt) of ` +
			"app-misc/foo-1\nverdict: lost\n",
		true: `path: $'/usr/bin/a\x1b[2J'` + "\n" + `expected: $'held open by app-misc/foo-1 (a\x1b[2J, pid 300)'` +
			"\nverdict: not reported\n",
	} {
		settings := config(vdbtest.Root(t, dir), nil, opts)
		settings.InUse, settings.AcceptOpen = !accept, accept

		scanner, err := lostfiles.New(t.Context(), settings)
		if err != nil {
			t.Fatal(err)
		}

		var stdout bytes.Buffer

		cli.Buffered(&stdout, func(out *bufio.Writer) int {
			return explain(t.Context(), scanner, heldFile, out, io.Discard)
		})

		if stdout.String() != want {
			t.Errorf("explain() with AcceptOpen %t = %q; want %q", accept, stdout.String(), want)
		}
	}
}

func TestScanQuotesTheDirectoriesThatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.Dir(t, dir, heldFile)

	err := os.Chmod(filepath.Join(dir, heldFile), 0)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	status := run(t.Context(), []string{rootFlag, dir, "--expand"}, &stdout, &stderr, mountinfo)
	if want := `/usr/bin/a\x1b[2J: permission denied'` + "\n"; status != cli.ExitIncomplete ||
		!strings.Contains(stderr.String(), want) || strings.Contains(stderr.String(), "\x1b") {
		t.Errorf("lostfiles = %d, stderr %q; want %q", status, stderr.String(), want)
	}
}

// A user keeps a file from its deletion with a process, and chooses the names of both.
func TestListQuotesTheNamesInARefusedDeletion(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, heldFile, "")

	list, root, scanner := scanList(t, dir, mountinfo)
	list.actions = systemActions{scanner: scanner, root: root}

	holder(t, dir)

	list.cursor = slices.Index(paths(list), heldFile)
	press(t, list, "d", "y")

	const reason = `held open by a\x1b[2J (pid 300): "/usr/bin/a\\x1b[2J" (write only)`

	status := `not deleted: $'/usr/bin/a\x1b[2J: in use: ` + reason + `'`
	lines := []string{`$'/usr/bin/a\x1b[2J': in use:`, `  $'` + reason + `'`}

	if list.status != status || list.page == nil || !slices.Equal(list.page.lines, lines) {
		t.Errorf("status %q, page %+v", list.status, list.page)
	}
}

func TestListQuotesTheNameOfAFileThatChangedWhileEdited(t *testing.T) {
	t.Parallel()

	dir, mountinfo := lostfilestest.Tree(t)
	vdbtest.File(t, dir, heldFile, "x")

	list, root, scanner := scanList(t, dir, mountinfo)
	list.actions = systemActions{scanner: scanner, root: root}
	list.cursor = slices.Index(paths(list), heldFile)

	press(t, list, tui.KeyEnter, "y")
	vdbtest.File(t, dir, heldFile, "changed")
	press(t, list, tui.KeySave)

	screen := strings.Join(list.View(rows, columns), "\n")
	if want := `not saved: $'/usr/bin/a\x1b[2J: changed`; !strings.Contains(screen, want) {
		t.Errorf("the screen lacks %q:\n%q", want, screen)
	}

	press(t, list, tui.KeyEscape, "n", tui.KeyEnter)

	if want := `not read: $'read /usr/bin/a\x1b[2J: changed`; !strings.HasPrefix(list.status, want) {
		t.Errorf("status %q; want %q", list.status, want)
	}
}

func TestDeletedSummaryQuotesTheNames(t *testing.T) {
	t.Parallel()

	refused := &lostfiles.UseError{Path: "/tmp/" + clearing, Reasons: []string{idleNote}}
	want := `deleted 1 of 3 paths; not deleted: $'/tmp/a\x1b[2J: in use: ` + idleNote + `' (and 1 more)`

	if got := deletedSummary(1, 0, 3, []error{refused, errRefused}); got != want {
		t.Errorf("deletedSummary() = %q; want %q", got, want)
	}
}
