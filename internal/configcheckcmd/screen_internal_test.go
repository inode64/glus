package configcheckcmd

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/tui/tuitest"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	rows     = 8
	columns  = 160
	accepted = "/etc/portage/package.accept_keywords"
	// left is package.accept_keywords of system once d deleted the line of its finding.
	left = "app-misc/foo\n"
	// foundLine is the line of the finding of system.
	foundLine = accepted + ":2: =app-misc/foo-1: not needed: each version it matches is accepted without it: 1"
)

// optionsOf are the options of a review of tree on console, or without one when it is nil.
func optionsOf(tree *portagetest.Tree, console *tuitest.Console) options {
	opts := options{
		console: nil, root: tree.Dir, asJSON: false, uninstalled: false, noInteractive: false, ebuilds: nil,
		diff: false, fix: false, keepRedundant: false,
	}

	if console != nil {
		opts.console = console.Opener()
	}

	return opts
}

// screenOf is the full-screen list of the findings of tree.
func screenOf(t *testing.T, tree *portagetest.Tree) *screen {
	t.Helper()

	opts := optionsOf(tree, nil)

	found, status, err := review(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}

	list, err := newScreen(t.Context(), opts, found, status)
	if err != nil {
		t.Fatal(err)
	}

	return list
}

func press(t *testing.T, list *screen, keys ...string) {
	t.Helper()

	for _, key := range keys {
		if list.Handle(t.Context(), key, rows, func() {}) {
			t.Fatalf("%q closed the list", key)
		}
	}
}

// plain is a line of the screen without its escape sequences.
func plain(line string) string {
	for _, sequence := range []string{tui.Reverse, tui.Bold, tui.Plain} {
		line = strings.ReplaceAll(line, sequence, "")
	}

	return strings.TrimRight(line, " ")
}

// content is what package.accept_keywords of tree holds.
func content(t *testing.T, tree *portagetest.Tree) string {
	t.Helper()

	data, err := tree.Root().ReadFile(accepted)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestListDeletesTheLine(t *testing.T) {
	t.Parallel()

	tree := system(t)
	list := screenOf(t, tree)
	screen := list.View(rows, columns)

	if len(screen) != rows || plain(screen[0]) != "glus config-check  1 line to review, of 2 lines  root "+tree.Dir ||
		plain(screen[1]) != foundLine || !strings.HasPrefix(screen[1], tui.Reverse) {
		t.Fatalf("screen %q", screen)
	}

	press(t, list, "d")
	screen = list.View(rows, columns)

	deleted := "deleted " + accepted + ":2: =app-misc/foo-1"
	if content(t, tree) != left || len(list.review.Findings) != 0 ||
		plain(screen[0]) != "glus config-check  0 lines to review, of 1 line  root "+tree.Dir+"  1 change" ||
		plain(screen[rows-2]) != deleted {
		t.Fatalf("after d: %q, file %q", screen, content(t, tree))
	}

	// With nothing left, d does nothing.
	press(t, list, "d")

	if len(list.changes) != 1 || list.changes[0] != deleted {
		t.Fatalf("changes = %q", list.changes)
	}
}

func TestDeleteTakesAHashWithinAWordForTheEntry(t *testing.T) {
	t.Parallel()

	// Portage reads a # within a word as part of it, and so does the review.
	tree := system(t)
	tree.File(accepted, "app-misc/foo\n=app-misc/foo-1#old # a comment\n")
	list := screenOf(t, tree)

	press(t, list, "d")

	if content(t, tree) != left || len(list.changes) != 1 {
		t.Fatalf("status %q, file %q", list.status, content(t, tree))
	}
}

func TestDeleteLeavesALineThatChanged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	list := screenOf(t, tree)

	// Another hand adds a line above the finding after the review.
	tree.File(accepted, "# keywords\napp-misc/foo\n=app-misc/foo-1\n")
	press(t, list, "d")

	if content(t, tree) != "# keywords\napp-misc/foo\n=app-misc/foo-1\n" ||
		list.status != accepted+":2 changed since the review: reviewed again" ||
		len(list.review.Findings) != 1 || list.review.Findings[0].Line != 3 {
		t.Fatalf("status %q, findings %+v", list.status, list.review.Findings)
	}

	press(t, list, "d")

	if content(t, tree) != "# keywords\napp-misc/foo\n" || len(list.review.Findings) != 0 {
		t.Fatalf("second d: %q", content(t, tree))
	}
}

func TestEditOpensTheFileAtTheLine(t *testing.T) {
	t.Parallel()

	tree := system(t)
	list := screenOf(t, tree)

	press(t, list, tui.KeyEnter)

	if !strings.Contains(plain(list.View(rows, columns)[0]), accepted) {
		t.Fatalf("Enter did not open the editor: %q", list.View(rows, columns))
	}

	press(t, list, "#", tui.KeySave)

	if content(t, tree) != "app-misc/foo\n#=app-misc/foo-1\n" || len(list.review.Findings) != 0 {
		t.Fatalf("saved %q, findings %+v", content(t, tree), list.review.Findings)
	}

	press(t, list, tui.KeyEscape)

	screen := list.View(rows, columns)
	if !strings.HasPrefix(plain(screen[0]), "glus config-check  0 lines to review") ||
		plain(screen[rows-2]) != "saved "+accepted || list.changes[0] != "saved "+accepted {
		t.Fatalf("after Esc: %q", screen)
	}
}

func TestReadonlyFilesAreNotChanged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/glus.yml", "config_readonly:\n  - /etc/portage/package.accept_*\n")

	list := screenOf(t, tree)

	for _, key := range []string{"d", tui.KeyEnter} {
		press(t, list, key)

		want := "not changed: " + accepted + " matches config_readonly /etc/portage/package.accept_* of glus.yml"
		if list.editor != nil || list.status != want ||
			content(t, tree) != "app-misc/foo\n=app-misc/foo-1\n" {
			t.Fatalf("%q: status %q", key, list.status)
		}
	}

	// A glus.yml that cannot be read leaves every file as it is.
	tree.File("/etc/portage/glus.yml", "config_readonly: [\n")
	list = screenOf(t, tree)
	press(t, list, "d")

	if !strings.HasPrefix(list.status, "not changed: ") || len(list.review.Findings) != 1 {
		t.Fatalf("status %q", list.status)
	}
}

func TestLinksAreNotChanged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File("/etc/portage/keywords", "app-misc/foo\n=app-misc/foo-1\n")

	name := filepath.Join(tree.Dir, accepted)

	err := os.Remove(name)
	if err == nil {
		err = os.Symlink("keywords", name)
	}

	if err != nil {
		t.Fatal(err)
	}

	list := screenOf(t, tree)
	press(t, list, "d")

	if list.status != "not deleted: "+accepted+" is a link: edit the file it leads to" {
		t.Fatalf("status %q", list.status)
	}
}

func TestDeleteWritesWithinTheTree(t *testing.T) {
	t.Parallel()

	// The directory of the file leads, by an absolute link, to another of the tree, not of the running system.
	tree := system(t)
	tree.File("/etc/keywords/global", "app-misc/foo\n=app-misc/foo-1\n")

	name := filepath.Join(tree.Dir, accepted)

	err := os.Remove(name)
	if err == nil {
		err = os.Symlink("/etc/keywords", name)
	}

	if err != nil {
		t.Fatal(err)
	}

	list := screenOf(t, tree)
	press(t, list, "d")

	written, err := tree.Root().ReadFile("/etc/keywords/global")
	if err != nil || string(written) != left || len(list.review.Findings) != 0 {
		t.Fatalf("status %q, file %q, %v", list.status, written, err)
	}
}

func TestInteractiveTellsWhatChanged(t *testing.T) {
	t.Parallel()

	tree := system(t)
	console := tuitest.New(rows, columns, "d", "q")

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), optionsOf(tree, console), &stdout, &stderr)

	want := "glus config-check: deleted " + accepted + ":2: =app-misc/foo-1\n" +
		"glus config-check: 0 lines to review, of 1 line\n"
	if status != cli.ExitOK || stdout.String() != "" || stderr.String() != want || !console.Started ||
		!console.Closed {
		t.Fatalf("status %d, stdout %q, stderr %q", status, stdout.String(), stderr.String())
	}

	// What is left to review keeps the status of the findings.
	tree = system(t)
	console = tuitest.New(rows, columns, "q")

	stderr.Reset()

	if status = execute(t.Context(), optionsOf(tree, console), &stdout, &stderr); status != cli.ExitFound ||
		stderr.String() != oneLine {
		t.Fatalf("status %d, stderr %q", status, stderr.String())
	}
}

func TestInteractiveWithoutFindingsTakesNoTerminal(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.File(accepted, left)

	console := tuitest.New(rows, columns)

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), optionsOf(tree, console), &stdout, &stderr)
	if status != cli.ExitOK || console.Started ||
		stderr.String() != "glus config-check: 0 lines to review, of 1 line\n" {
		t.Fatalf("status %d, started %v, stderr %q", status, console.Started, stderr.String())
	}
}

func TestInteractiveWithoutATerminalWritesTheFindings(t *testing.T) {
	t.Parallel()

	tree := system(t)
	opts := optionsOf(tree, nil)
	opts.console = tuitest.NoTerminal()

	var stdout, stderr bytes.Buffer

	status := execute(t.Context(), opts, &stdout, &stderr)
	if status != cli.ExitFound || stdout.String() != foundLine+"\n" {
		t.Fatalf("status %d, stdout %q", status, stdout.String())
	}
}

func TestInteractiveCheckAgainMarksIncompleteOnFailure(t *testing.T) {
	t.Parallel()

	tree := system(t)
	list := screenOf(t, tree)
	list.recheck = func() (config.Review, int, error) {
		return config.Review{Findings: nil, Problems: nil, Lines: 0}, cli.ExitUsage, fs.ErrInvalid
	}

	list.checkAgain("saved " + accepted)

	if !list.incomplete || !slices.Contains(list.review.Problems, fs.ErrInvalid.Error()) {
		t.Fatalf("after failed recheck: incomplete=%v, problems=%v; want true with error",
			list.incomplete, list.review.Problems)
	}
}

func TestDeleteStaleFlagFindingReviewsAgain(t *testing.T) {
	t.Parallel()

	tree := system(t)
	tree.Ebuild(portagetest.Main, "app-misc/baz-1", map[string]string{keywords: stable, iuse: defaultSSL})
	tree.File(useFile, "app-misc/baz ssl\n")

	list := screenOf(t, tree)
	list.cursor = slices.IndexFunc(list.review.Findings, func(found config.Finding) bool {
		return found.Entry == "app-misc/baz ssl"
	})

	// External edit removes the line before the user presses d.
	tree.File(useFile, "")
	press(t, list, "d")

	if !strings.Contains(list.status, "changed since the review") {
		t.Fatalf("stale flagFinding status = %q; want re-review notice", list.status)
	}
}
