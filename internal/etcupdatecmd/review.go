package etcupdatecmd

import (
	"fmt"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

// review opens the selected update: its unified diff, or what each side is when they are not text.
func (s *screen) review() {
	item := s.selected()
	if item == nil {
		return
	}

	change := item.change
	s.open, s.scroll, s.block, s.starts = item, 0, 0, nil

	switch {
	case change.CurrentLink != "" || change.NewLink != "" || change.Binary:
		s.lines = []etcupdate.Line{
			{
				Text:  "current: " + what(change.Update.LiveInfo, change.CurrentLink, 0),
				Block: -1,
				Kind:  etcupdate.KindRemoved,
			},
			{Text: "update:  " + what(change.Update.NewInfo, change.NewLink, 0), Block: -1, Kind: etcupdate.KindAdded},
		}
	default:
		s.lines = change.Diff.Unified(contextLines)
	}

	for index, line := range s.lines {
		if line.Block == len(s.starts) {
			s.starts = append(s.starts, index)
		}
	}

	if len(s.lines) == 0 {
		s.lines = []etcupdate.Line{{Text: "the files have the same lines", Block: -1, Kind: etcupdate.KindContext}}
	}

	s.status = ""
}

func (s *screen) handleReview(key string, rows int) {
	switch key {
	case "q", tui.KeyEscape, tui.KeyLeft, "h":
		s.open, s.status = nil, ""
	case " ":
		s.toggle()
	case "a":
		s.askReplace()
	case "d":
		s.askDiscard()
	case "m":
		s.askMerge()
	case "n", tui.KeyTab:
		s.jump(s.block+1, rows)
	case "p", tui.KeyBacktab:
		s.jump(s.block-1, rows)
	default:
		s.scrollBy(key, rows)
	}
}

// scrollBy scrolls the diff, and makes the first block on the screen the current one when the current one leaves it.
func (s *screen) scrollBy(key string, rows int) {
	body := bodyRows(rows)

	switch key {
	case tui.KeyUp, "k":
		s.scroll--
	case tui.KeyDown, "j":
		s.scroll++
	case tui.KeyPageUp:
		s.scroll -= body
	case tui.KeyPageDown:
		s.scroll += body
	case tui.KeyHome, "g":
		s.scroll = 0
	case tui.KeyEnd, "G":
		s.scroll = len(s.lines)
	default:
		return
	}

	s.scroll = max(min(s.scroll, len(s.lines)-body), 0)

	if len(s.starts) > 0 && !s.visible(s.block, body) {
		for block := range s.starts {
			if s.visible(block, body) {
				s.block = block

				break
			}
		}
	}
}

// visible tells whether a line of block is on the screen.
func (s *screen) visible(block, body int) bool {
	for index := s.starts[block]; index < len(s.lines) && s.lines[index].Block == block; index++ {
		if index >= s.scroll && index < s.scroll+body {
			return true
		}
	}

	return false
}

// jump makes block the current one, and scrolls to it with some context above.
func (s *screen) jump(block, rows int) {
	if block < 0 || block >= len(s.starts) {
		return
	}

	s.block = block

	if !s.visible(block, bodyRows(rows)) {
		s.scroll = max(min(s.starts[block]-contextLines-1, len(s.lines)-bodyRows(rows)), 0)
	}
}

func (s *screen) toggle() {
	switch {
	case !s.open.change.Mergeable:
		s.status = "this update cannot be merged in part: a accepts it, d discards it"
	case len(s.starts) > 0:
		s.open.take[s.block] = !s.open.take[s.block]
	}
}

func (s *screen) askMerge() {
	item := s.open
	change := item.change
	taken := 0

	for _, take := range item.take {
		if take {
			taken++
		}
	}

	switch {
	case !change.Mergeable:
		s.status = "this update cannot be merged in part: a accepts it, d discards it"

		return
	case taken == 0:
		s.status = "no block is taken: Space takes the current one"

		return
	}

	live := cli.Quote(change.Update.Live)
	blocks := cli.Plural(len(item.take), "block", "blocks")
	text := fmt.Sprintf("Write %s with %d of %s of the update", live, taken, blocks)

	if ownership(change.Update.LiveInfo, s.names) != ownership(change.Update.NewInfo, s.names) {
		text += ", keeping " + ownership(change.Update.LiveInfo, s.names)
	}

	s.ask(text+"?", func() string {
		err := s.updater.Merge(change, item.take)
		if err != nil {
			return "not merged: " + err.Error()
		}

		s.merged++
		s.drop(item)

		return fmt.Sprintf("merged %d of %s into %s", taken, cli.Plural(len(item.take), "block", "blocks"), live)
	})
}

func (s *screen) viewReview(rows, columns int) []string {
	change := s.open.change
	update := change.Update
	body := bodyRows(rows)

	header := cli.Quote(update.Live) + "  ←  " + cli.Quote(update.New)
	if len(s.starts) > 0 {
		header += fmt.Sprintf("  block %d of %d", s.block+1, len(s.starts))
	}

	lines := []string{
		tui.Reverse + tui.Fit(header, columns) + tui.Plain,
		tui.Fit(side("current", update.LiveInfo, s.names)+"   "+side("update", update.NewInfo, s.names), columns),
	}

	for row := range body {
		index := s.scroll + row
		if index >= len(s.lines) {
			lines = append(lines, "")

			continue
		}

		lines = append(lines, s.diffLine(s.lines[index], columns))
	}

	return append(lines, tui.Fit(s.status, columns), tui.Fit(reviewKeys, columns))
}

// diffLine draws a line of the diff: a marker that tells whether its block is taken, then the line in the colours
// of diff --color; the marker of the current block is in reverse video.
func (s *screen) diffLine(line etcupdate.Line, columns int) string {
	marker := contextMarker

	if line.Block >= 0 {
		marker = keptMarker
		if s.open.take[line.Block] {
			marker = takenMarker
		}

		if line.Block == s.block {
			marker = tui.Reverse + marker + tui.Plain
		}
	}

	text := printable(line.Text)
	if line.Kind != etcupdate.KindHunk && line.Kind != etcupdate.KindNoNewline {
		text = string(line.Kind) + text
	}

	text = tui.Fit(text, columns-len(contextMarker))

	switch line.Kind {
	case etcupdate.KindRemoved:
		return marker + tui.Red + text + tui.Plain
	case etcupdate.KindAdded:
		return marker + tui.Green + text + tui.Plain
	case etcupdate.KindHunk:
		return marker + tui.Cyan + text + tui.Plain
	default:
		return marker + text
	}
}

func bodyRows(rows int) int {
	return max(rows-reviewHeader-footerLines, 1)
}
