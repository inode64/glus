package ebuilddiffcmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	// headerLines are the title; footerLines the status and the keys.
	headerLines = 1
	footerLines = 2
	rebuildWord = "rebuild"
	excludeWord = "excluded"
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: changes  Space x: exclude/include  e: rebuild  q: quit"
	changesKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous package  Space x: exclude/include  " +
		"e: rebuild  q: back"
)

// screen is the full-screen list of the packages whose ebuilds changed, and the changes of one of them.
type screen struct {
	root   string
	status string
	// refusal tells why e cannot rebuild from the list, or is empty when it can.
	refusal string
	// changes are the packages that changed, and excluded those of them left out of the rebuild, by index.
	changes  []change
	excluded []bool
	// lines are the changes of the package open, each with its colour.
	lines         []styled
	compared      int
	withoutEbuild int
	// open is the index of the package whose changes show, or -1 on the list.
	open   int
	cursor int
	offset int
	scroll int
	// emerge tells that the list closed to rebuild the packages not left out.
	emerge bool
}

// styled is a line of the changes, with the escape sequence of its colour or none.
type styled struct {
	style string
	text  string
}

// newScreen is the list of what changed in out, all of it in the rebuild, which refusal keeps e from running when it
// is not empty. The ebuilds that could not be read show on its status line.
func newScreen(out report, root, refusal string) *screen {
	list := &screen{
		root: root, status: "", refusal: refusal, changes: out.Changes, excluded: make([]bool, len(out.Changes)),
		lines: nil, compared: out.Compared, withoutEbuild: out.WithoutEbuild, open: -1, cursor: 0, offset: 0,
		scroll: 0, emerge: false,
	}

	if len(out.Problems) > 0 {
		list.status = "incomplete: " + strings.Join(out.Problems, "; ")
	}

	return list
}

// Handle acts on a key. It reports whether the list closes: with q on the list, Ctrl-C anywhere, or e to rebuild.
func (s *screen) Handle(_ context.Context, key string, rows int, _ func()) bool {
	page := bodyRows(rows)

	switch {
	case key == tui.KeyInterrupt:
		return true
	case key == "e":
		return s.startEmerge()
	case s.open >= 0:
		s.handleChanges(key, page)

		return false
	}

	switch key {
	case "q", tui.KeyEscape:
		return true
	case tui.KeyEnter, tui.KeyRight, "l":
		s.show(s.cursor)
	case " ", "x":
		s.toggle(s.cursor)
	default:
		s.cursor, _ = tui.Move(key, s.cursor, len(s.changes), page)
	}

	return false
}

// View draws the list or the changes of a package, rows lines of at most columns characters.
func (s *screen) View(rows, columns int) []string {
	body := bodyRows(rows)

	if s.open >= 0 {
		return s.viewChanges(body, columns)
	}

	s.offset = tui.Follow(s.cursor, s.offset, body, len(s.changes))

	header := fmt.Sprintf("glus ebuild-diff  %d of %s changed  %d to rebuild  root %s", len(s.changes),
		cli.Plural(s.compared, "ebuild", "ebuilds"), len(s.rebuild()), s.root)
	if s.withoutEbuild > 0 {
		header += "  " + cli.Plural(s.withoutEbuild, "package", "packages") + " without an ebuild"
	}

	lines := []string{tui.Header(header, columns)}

	for row := range body {
		index := s.offset + row

		switch {
		case index >= len(s.changes):
			lines = append(lines, "")
		case index == s.cursor:
			lines = append(lines, tui.Highlight("", s.line(index), columns))
		default:
			lines = append(lines, tui.Fit(s.line(index), columns))
		}
	}

	return append(lines, tui.Fit(s.status, columns), tui.Fit(listKeys, columns))
}

func (s *screen) handleChanges(key string, page int) {
	switch key {
	case "q", tui.KeyEscape, tui.KeyLeft, "h":
		s.open = -1
	case " ", "x":
		s.toggle(s.open)
	case "n", tui.KeyTab:
		s.show(s.open + 1)
	case "p", tui.KeyBacktab:
		s.show(s.open - 1)
	default:
		// The last position shows the last page of the changes.
		s.scroll, _ = tui.Move(key, s.scroll, len(s.lines)-page+1, page)
	}
}

// show opens the changes of the package at index, when there is one, and puts the cursor of the list on it.
func (s *screen) show(index int) {
	if index < 0 || index >= len(s.changes) {
		return
	}

	s.open, s.cursor, s.scroll = index, index, 0
	s.lines = changeLines(s.changes[index])
}

// toggle leaves the package at index out of the rebuild, or takes it back.
func (s *screen) toggle(index int) {
	if index < 0 || index >= len(s.changes) {
		return
	}

	s.excluded[index] = !s.excluded[index]

	s.status = s.changes[index].Package + " back in the rebuild"
	if s.excluded[index] {
		s.status = s.changes[index].Package + " left out of the rebuild"
	}
}

// startEmerge reports whether the list closes to rebuild the packages not left out, at once: the list shows what
// they are, each built again as it is. Else it tells why it does not.
func (s *screen) startEmerge() bool {
	switch {
	case s.refusal != "":
		s.status = s.refusal
	case len(s.rebuild()) == 0:
		s.status = "nothing to rebuild: every package is left out"
	default:
		s.emerge = true
	}

	return s.emerge
}

// rebuild are the packages that changed but for those left out of the rebuild.
func (s *screen) rebuild() []change {
	kept := make([]change, 0, len(s.changes))

	for index, found := range s.changes {
		if !s.excluded[index] {
			kept = append(kept, found)
		}
	}

	return kept
}

// viewChanges draws the changes of the open package, from the line scrolled to.
func (s *screen) viewChanges(body, columns int) []string {
	found := s.changes[s.open]
	header := fmt.Sprintf("%s::%s  %s  %s  package %d of %d", found.Package, found.Repository, s.state(s.open),
		summary(found), s.open+1, len(s.changes))
	lines := []string{tui.Header(header, columns)}

	for row := range body {
		index := s.scroll + row
		if index >= len(s.lines) {
			lines = append(lines, "")

			continue
		}

		line := s.lines[index]

		text := tui.Fit(line.text, columns)
		if line.style != "" {
			text = line.style + text + tui.Plain
		}

		lines = append(lines, text)
	}

	return append(lines, tui.Fit(s.status, columns), tui.Fit(changesKeys, columns))
}

// line is the row of the package at index on the list: whether it is rebuilt, the package and what changed.
func (s *screen) line(index int) string {
	found := s.changes[index]

	return fmt.Sprintf("%-*s  %s::%s  %s", len(excludeWord), s.state(index), found.Package, found.Repository,
		summary(found))
}

func (s *screen) state(index int) string {
	if s.excluded[index] {
		return excludeWord
	}

	return rebuildWord
}

// changeLines are the changes of found in the colours of diff --color: the keyword first when it changed, then the
// names of the two ebuilds and the hunks.
func changeLines(found change) []styled {
	var lines []styled

	if found.InstalledKeyword != found.Keyword {
		lines = append(lines, styled{
			style: tui.Yellow, text: "keyword " + orNone(found.InstalledKeyword) + " -> " + orNone(found.Keyword),
		})
	}

	if len(found.Diff) > 0 {
		lines = append(lines, styled{style: tui.Bold, text: "--- " + found.Installed},
			styled{style: tui.Bold, text: "+++ " + found.Ebuild})
	}

	for _, text := range found.Diff {
		lines = append(lines, diffLine(text))
	}

	return lines
}

// diffLine is a line of a hunk in its colour: cyan its head, red a line removed and green one added.
func diffLine(text string) styled {
	if text == "" {
		return styled{style: "", text: ""}
	}

	style := ""

	switch text[0] {
	case '@':
		style = tui.Cyan
	case '-':
		style = tui.Red
	case '+':
		style = tui.Green
	}

	// The ebuild's tabs and control characters would move the rest of the screen; the mark of the line goes as is.
	return styled{style: style, text: text[:1] + tui.Printable(text[1:])}
}

func bodyRows(rows int) int {
	return max(rows-headerLines-footerLines, 1)
}
