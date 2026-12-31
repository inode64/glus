package configcheckcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
)

const (
	// headerLines are the title; footerLines the status and the keys.
	headerLines = 1
	footerLines = 2
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: edit the file at the line  d: delete the line  q: quit"
)

var (
	errLink       = errors.New("is a link: edit the file it leads to")
	errNotRegular = errors.New("is not a regular file")
	errNotText    = errors.New("is not a text file")
)

// screen is the full-screen list of the findings, and the editor of the file of one of them.
type screen struct {
	root *fsroot.Root
	// recheck reviews the package files again after a change.
	recheck func() (config.Review, int, error)
	editor  *tui.Editor
	// readonly are the shell patterns of config_readonly in glus.yml: the files that the list does not change.
	// readonlyErr tells that glus.yml could not be read, which leaves every file unchanged.
	readonly    []string
	readonlyErr error
	rootDir     string
	status      string
	// changes tell what the list did, for the summary: the lines it deleted and the files it saved.
	changes []string
	review  config.Review
	cursor  int
	offset  int
	// incomplete tells that the last review could not judge every entry.
	incomplete bool
}

// browse shows the findings on the full-screen list, then tells what it changed and what is left to review. Without
// a terminal to show them on, it writes them, as it does by default elsewhere.
func browse(ctx context.Context, opts options, found config.Review, status int, stdout, stderr io.Writer) int {
	list, err := newScreen(ctx, opts, found, status)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	term, err := opts.console()
	if err != nil {
		return cli.Report(stdout, stderr, describe(found), summary(found), status)
	}

	err = tui.Session(ctx, list, term)

	status = cli.CheckStatus(list.incomplete, len(list.review.Findings) > 0)
	if err != nil {
		status = cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	notes := cli.Notes(command, list.changes)

	return cli.Write(stderr, strings.Join(notes, "")+summary(list.review), status)
}

// newScreen is the list of found, the review of opts, which ended in status.
func newScreen(ctx context.Context, opts options, found config.Review, status int) (*screen, error) {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return nil, err
	}

	readonly, readonlyErr := configReadonly(root)

	list := &screen{
		root:     root,
		recheck:  func() (config.Review, int, error) { return review(ctx, opts) },
		editor:   nil,
		readonly: readonly, readonlyErr: readonlyErr, rootDir: opts.root, status: "", review: found, changes: nil,
		incomplete: status == cli.ExitIncomplete, cursor: 0, offset: 0,
	}

	if len(found.Problems) > 0 {
		list.status = "incomplete: " + strings.Join(found.Problems, "; ")
	}

	return list, nil
}

// Handle acts on a key. It reports whether the list closes: with q or Ctrl-C on the list. The editor, when it is
// open, takes the keys first.
func (s *screen) Handle(ctx context.Context, key string, rows int, redraw func()) bool {
	if s.editor != nil {
		if s.editor.Handle(ctx, key, rows, redraw) {
			s.editor = nil
		}

		return false
	}

	switch key {
	case "q", tui.KeyEscape, tui.KeyInterrupt:
		return true
	case tui.KeyEnter, tui.KeyRight, "l":
		s.edit()
	case "d", tui.KeyDelete:
		s.deleteLine()
	default:
		s.cursor, _ = tui.Move(key, s.cursor, len(s.review.Findings), bodyRows(rows))
	}

	return false
}

// View draws the list, or the editor in its place, rows lines of at most columns characters.
func (s *screen) View(rows, columns int) []string {
	if s.editor != nil {
		return s.editor.View(rows, columns)
	}

	body := bodyRows(rows)
	findings := s.review.Findings
	s.offset = tui.Follow(s.cursor, s.offset, body, len(findings))

	header := fmt.Sprintf("glus config-check  %s to review, of %s  root %s",
		cli.Plural(len(findings), "line", "lines"), cli.Plural(s.review.Lines, "line", "lines"), s.rootDir)
	if len(s.changes) > 0 {
		header += "  " + cli.Plural(len(s.changes), "change", "changes")
	}

	lines := []string{tui.Header(header, columns)}

	for row := range body {
		index := s.offset + row

		switch {
		case index >= len(findings):
			lines = append(lines, "")
		case index == s.cursor:
			lines = append(lines, tui.Highlight("", findingLine(findings[index]), columns))
		default:
			lines = append(lines, tui.Fit(findingLine(findings[index]), columns))
		}
	}

	if len(findings) == 0 && s.status == "" {
		s.status = "nothing left to review"
	}

	return append(lines, tui.Fit(s.status, columns), tui.Fit(listKeys, columns))
}

// selected is the finding under the cursor, unless there is none.
func (s *screen) selected() (config.Finding, bool) {
	if len(s.review.Findings) == 0 {
		return config.Finding{File: "", Kind: "", Entry: "", Reason: "", Line: 0}, false
	}

	return s.review.Findings[s.cursor], true
}

// changeable is the finding under the cursor, when its file may be changed: glus.yml was read, and no pattern of
// its config_readonly matches the file. Otherwise the status tells why not.
func (s *screen) changeable() (config.Finding, bool) {
	found, ok := s.selected()
	if !ok {
		return found, false
	}

	if s.readonlyErr != nil {
		s.status = "not changed: " + s.readonlyErr.Error()

		return found, false
	}

	if reason := readonlyReason(s.root, s.readonly, found.File); reason != "" {
		s.status = "not changed: " + cli.Quote(found.File) + " " + reason

		return found, false
	}

	return found, true
}

// edit opens the file of the selected finding in the editor, at its line. Each save reviews the files again.
func (s *screen) edit() {
	found, ok := s.changeable()
	if !ok {
		return
	}

	content, _, host, err := readFile(s.root, found.File)
	if err != nil {
		s.status = "not read: " + err.Error()

		return
	}

	name := cli.Quote(found.File)
	save := func(text string) error {
		// Each save puts another file there, so what the first read of it tells is not that of the next ones.
		err := atomicfile.Replace(host, []byte(text))
		if err != nil {
			return err
		}

		if !slices.Contains(s.changes, "saved "+name) {
			s.changes = append(s.changes, "saved "+name)
		}

		s.checkAgain("saved " + name)

		return nil
	}

	s.status = ""
	s.editor = tui.NewEditor("glus config-check  edit", name, string(content), save)
	s.editor.Goto(found.Line)
}

// deleteLine deletes the line of the selected finding from its file, when the file still holds it there, and
// reviews the files again, which numbers the lines after it anew.
func (s *screen) deleteLine() {
	found, ok := s.changeable()
	if !ok {
		return
	}

	if found.Kind == config.FindingFormat {
		s.status = "not deleted: glus config-check --fix rewrites the file"

		return
	}

	content, info, host, err := readFile(s.root, found.File)
	if err != nil {
		s.status = "not deleted: " + err.Error()

		return
	}

	where := cli.Quote(found.File) + ":" + strconv.Itoa(found.Line)
	lines := strings.SplitAfter(string(content), "\n")

	index := found.Line - 1
	if index < 0 || index >= len(lines) || !sameEntry(lines[index], found.Entry) {
		if index >= 0 && index < len(lines) && flagFinding(found) && lineHoldsFlag(lines[index], found.Entry) {
			s.status = "not deleted: glus config-check --fix takes away this flag of the line alone"
		} else {
			s.checkAgain(where + " changed since the review: reviewed again")
		}

		return
	}

	err = atomicfile.Write(host, []byte(strings.Join(slices.Delete(lines, index, index+1), "")), info)
	if err != nil {
		s.status = "not deleted: " + err.Error()

		return
	}

	s.changes = append(s.changes, "deleted "+where+": "+found.Entry)
	s.checkAgain("deleted " + where + ": " + found.Entry)
}

// sameEntry tells whether line holds entry, the line of a finding without its comment, word for word.
func sameEntry(line, entry string) bool {
	return config.WithoutComment(line) == strings.Join(strings.Fields(entry), " ")
}

// lineHoldsFlag reports whether line still contains the flag named by entry (along with other tokens).
func lineHoldsFlag(line, entry string) bool {
	head, tail, ok := strings.Cut(strings.Join(strings.Fields(entry), " "), " ")
	if !ok {
		return false
	}

	cleaned := config.WithoutComment(line)
	if cleaned == "" {
		return false
	}

	lineWords := strings.Fields(strings.NewReplacer(`"`, " ", "'", " ", "=", " ").Replace(cleaned))
	flagWords := strings.Fields(tail)

	return slices.Contains(lineWords, head) && slices.Contains(lineWords, flagWords[len(flagWords)-1])
}

// readFile reads a file of /etc/portage to change it, with what its replacement keeps: its mode, owner and group,
// and the path of the running system to write it to, its directories resolved within the tree, so that a link of
// another tree does not lead out of it. A link is refused, as writing a file in its place would cut it.
func readFile(root *fsroot.Root, name string) ([]byte, fs.FileInfo, string, error) {
	quoted := cli.Quote(name)

	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%s: %w", quoted, err)
	}

	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, nil, "", fmt.Errorf("%s %w", quoted, errLink)
	case !info.Mode().IsRegular():
		return nil, nil, "", fmt.Errorf("%s %w", quoted, errNotRegular)
	}

	resolved, err := root.Realpath(name)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%s: %w", quoted, err)
	}

	content, err := root.ReadFile(name)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%s: %w", quoted, err)
	}

	if !utf8.Valid(content) {
		return nil, nil, "", fmt.Errorf("%s %w", quoted, errNotText)
	}

	return content, info, root.Host(resolved), nil
}

// checkAgain reviews the files again after done, which the status line tells, and keeps the cursor where it was,
// within the new findings.
func (s *screen) checkAgain(done string) {
	found, status, err := s.recheck()

	switch {
	case err != nil && status == cli.ExitUsage:
		s.status = done + "; not reviewed again: " + err.Error()
		s.incomplete = true

		if !slices.Contains(s.review.Problems, err.Error()) {
			s.review.Problems = append(s.review.Problems, err.Error())
		}

		return
	case err != nil:
		s.status = done + "; incomplete: " + err.Error()

		if !slices.Contains(found.Problems, err.Error()) {
			found.Problems = append(found.Problems, err.Error())
		}
	default:
		s.status = done
	}

	s.review, s.incomplete = found, status == cli.ExitIncomplete || err != nil
	s.cursor = max(min(s.cursor, len(found.Findings)-1), 0)
}

func bodyRows(rows int) int {
	return max(rows-headerLines-footerLines, 1)
}
