package etcupdatecmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	// headerLines are the title and, on a review, the files' modes; footerLines the status and the keys.
	headerLines  = 1
	reviewHeader = 2
	footerLines  = 2
	kindWidth    = 7
	contextLines = 3
	listKeys     = "↑↓ PgUp PgDn Home End: move  Enter: review  a: accept  d: discard  q: quit"
	reviewKeys   = "↑↓ PgUp PgDn: scroll  n p: next/previous block  Space: take/keep block  m: merge taken blocks  " +
		"a: accept all  d: discard  q: back"
	takenMarker   = "[x] "
	keptMarker    = "[ ] "
	contextMarker = "    "
)

// question waits for "y" before it runs an action.
type question struct {
	run  func() string
	text string
}

// screen is the full-screen list of updates, and the review of one of them.
type screen struct {
	updater *etcupdate.Updater
	pending *question
	// open is the update under review; nil on the list.
	open    *entry
	names   tui.Owners
	root    string
	status  string
	entries []*entry
	// lines are the unified diff of open, and starts the line where each of its blocks starts.
	lines      []etcupdate.Line
	starts     []int
	cursor     int
	offset     int
	scroll     int
	block      int
	automerged int
	replaced   int
	merged     int
	discarded  int
}

// Handle acts on a key. It reports whether the list closes: with q on the list, or Ctrl-C anywhere.
func (s *screen) Handle(_ context.Context, key string, rows int, redraw func()) bool {
	if s.pending != nil {
		pending := s.pending
		s.pending = nil

		if key != "y" && key != "Y" {
			s.status = "cancelled"

			return false
		}

		s.status = "working: " + pending.text

		redraw()

		s.status = pending.run()

		return false
	}

	switch {
	case key == tui.KeyInterrupt:
		return true
	case s.open != nil:
		s.handleReview(key, rows)

		return false
	default:
		return s.handleList(key, rows)
	}
}

// View draws the list or the review, rows lines of at most columns characters.
func (s *screen) View(rows, columns int) []string {
	if s.open != nil {
		return s.viewReview(rows, columns)
	}

	listRows := max(rows-headerLines-footerLines, 1)

	switch {
	case s.cursor < s.offset:
		s.offset = s.cursor
	case s.cursor >= s.offset+listRows:
		s.offset = s.cursor - listRows + 1
	}

	s.offset = max(min(s.offset, len(s.entries)-listRows), 0)

	header := fmt.Sprintf("glus etc-update  %s  root %s", cli.Plural(len(s.entries), "update", "updates"), s.root)
	if s.automerged > 0 {
		header += fmt.Sprintf("  merged %d without review", s.automerged)
	}

	if s.replaced+s.merged+s.discarded > 0 {
		header += fmt.Sprintf("  accepted %d  merged in part %d  discarded %d", s.replaced, s.merged, s.discarded)
	}

	lines := []string{tui.Reverse + tui.Fit(header, columns) + tui.Plain}

	for row := range listRows {
		index := s.offset + row

		switch {
		case index >= len(s.entries):
			lines = append(lines, "")
		case index == s.cursor:
			lines = append(lines, highlight(s.line(s.entries[index]), columns))
		default:
			lines = append(lines, tui.Fit(s.line(s.entries[index]), columns))
		}
	}

	if len(s.entries) == 0 && s.status == "" {
		s.status = "no updates left"
	}

	return append(lines, tui.Fit(s.status, columns), tui.Fit(listKeys, columns))
}

func (s *screen) handleList(key string, rows int) bool {
	page := max(rows-headerLines-footerLines, 1)

	switch key {
	case "q", tui.KeyEscape:
		return true
	case tui.KeyEnter, tui.KeyRight, "l":
		s.review()
	case "a":
		s.askReplace()
	case "d":
		s.askDiscard()
	case tui.KeyUp, "k":
		s.cursor--
	case tui.KeyDown, "j":
		s.cursor++
	case tui.KeyPageUp:
		s.cursor -= page
	case tui.KeyPageDown:
		s.cursor += page
	case tui.KeyHome, "g":
		s.cursor = 0
	case tui.KeyEnd, "G":
		s.cursor = len(s.entries) - 1
	}

	s.cursor = max(min(s.cursor, len(s.entries)-1), 0)

	return false
}

func (s *screen) selected() *entry {
	if s.open != nil {
		return s.open
	}

	if len(s.entries) == 0 {
		return nil
	}

	return s.entries[s.cursor]
}

func (s *screen) line(item *entry) string {
	return fmt.Sprintf("%-*s %s  %s", kindWidth, kind(item.change), cli.Quote(item.change.Update.Live),
		summary(item, s.names))
}

func (s *screen) askReplace() {
	s.askApply(s.updater.Replace, &s.replaced, "Replace %s with the update?", "not replaced",
		"replaced %s with the update")
}

func (s *screen) askDiscard() {
	s.askApply(s.updater.Discard, &s.discarded, "Discard the update of %s, keeping the file as it is?",
		"not discarded", "kept %s, discarded its update")
}

// askApply asks question about the update of the selected file, named in place of %s, and on yes applies apply to
// it, counting it in tally: done tells that it went, with the file in place of %s, and failed that it did not.
func (s *screen) askApply(apply func(etcupdate.Update) error, tally *int, question, failed, done string) {
	item := s.selected()
	if item == nil {
		return
	}

	live := cli.Quote(item.change.Update.Live)
	s.ask(fmt.Sprintf(question, live), func() string {
		err := apply(item.change.Update)
		if err != nil {
			return failed + ": " + err.Error()
		}

		*tally++

		s.drop(item)

		return fmt.Sprintf(done, live)
	})
}

func (s *screen) ask(text string, run func() string) {
	s.pending = &question{run: run, text: text}
	s.status = text + " y/N"
}

// drop takes a merged update off the list, and closes its review.
func (s *screen) drop(item *entry) {
	s.entries = slices.DeleteFunc(s.entries, func(other *entry) bool { return other == item })
	s.cursor = max(min(s.cursor, len(s.entries)-1), 0)

	if s.open == item {
		s.open = nil
	}
}

// highlight shows text in reverse video across the whole width.
func highlight(text string, columns int) string {
	text = tui.Fit(text, columns)

	return tui.Reverse + text + strings.Repeat(" ", max(columns-utf8.RuneCountInString(text), 0)) + tui.Plain
}
