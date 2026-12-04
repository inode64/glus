package etcupdatecmd

import (
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	// dateForm is how dates read on the screen, as ls --time-style=long-iso writes them.
	dateForm = "2006-01-02 15:04"
	tabStop  = 8
	del      = 0x7f
	// caretBit turns a control character into the letter that follows "^" in its caret notation.
	caretBit = 0x40
)

// entry is an update on the list, with the blocks chosen so far.
type entry struct {
	change *etcupdate.Change
	// reason is why the update needs no review, when automerging is off.
	reason string
	take   []bool
}

func newEntry(change *etcupdate.Change, reason string) *entry {
	return &entry{change: change, reason: reason, take: make([]bool, len(change.Diff.Blocks))}
}

// kind is what the update is: a file that does not exist yet, a link on either side, a binary file, or a change.
func kind(change *etcupdate.Change) string {
	switch {
	case change.Update.LiveInfo == nil:
		return "new"
	case change.CurrentLink != "" || change.NewLink != "":
		return "link"
	case change.Binary:
		return "binary"
	default:
		return "changed"
	}
}

// summary tells in a few words what the update changes.
func summary(item *entry, names tui.Owners) string {
	change := item.change
	update := change.Update

	var parts []string

	switch kind(change) {
	case "new":
		parts = append(parts, "new file: "+what(update.NewInfo, change.NewLink, len(change.Diff.New)))
	case "link", "binary":
		parts = append(parts, what(update.LiveInfo, change.CurrentLink, len(change.Diff.Old))+" → "+
			what(update.NewInfo, change.NewLink, len(change.Diff.New)))
	default:
		parts = append(parts, counts(change.Diff))
	}

	if update.LiveInfo != nil && ownership(update.LiveInfo, names) != ownership(update.NewInfo, names) {
		parts = append(parts, ownership(update.LiveInfo, names)+" → "+ownership(update.NewInfo, names))
	}

	if len(update.Older) > 0 {
		parts = append(parts, plural(len(update.Older), "older update", "older updates"))
	}

	if update.Masked {
		parts = append(parts, "in CONFIG_PROTECT_MASK")
	}

	if item.reason != "" {
		parts = append(parts, "needs no review: "+item.reason)
	}

	return strings.Join(parts, ", ")
}

// what describes one side of an update: a link and its target, a file and its size in lines or bytes, or none.
func what(info fs.FileInfo, target string, lines int) string {
	switch {
	case info == nil:
		return "no file"
	case target != "":
		return "link to " + cli.Quote(target)
	case info.Mode().IsRegular() && lines > 0:
		return plural(lines, "line", "lines")
	case info.Mode().IsRegular():
		return plural(int(info.Size()), "byte", "bytes")
	default:
		return tui.LsMode(info.Mode())
	}
}

// counts are the lines that the update adds and removes, and in how many blocks.
func counts(diff etcupdate.Diff) string {
	added, removed := 0, 0

	for _, block := range diff.Blocks {
		added += block.NewEnd - block.NewStart
		removed += block.OldEnd - block.OldStart
	}

	if len(diff.Blocks) == 0 {
		return "same lines"
	}

	return fmt.Sprintf("+%d -%d in %s", added, removed, plural(len(diff.Blocks), "block", "blocks"))
}

// ownership is the mode, owner and group of a file, as ls -l shows them.
func ownership(info fs.FileInfo, names tui.Owners) string {
	return tui.LsMode(info.Mode()) + " " + names.Of(info)
}

// side describes one file of an update in full: mode, owner, group and date.
func side(label string, info fs.FileInfo, names tui.Owners) string {
	if info == nil {
		return label + " none"
	}

	return label + " " + ownership(info, names) + " " + info.ModTime().Format(dateForm)
}

func plural(count int, one, many string) string {
	if count == 1 {
		return "1 " + one
	}

	return strconv.Itoa(count) + " " + many
}

// printable makes a line of a file safe to show: tabs become spaces up to the next stop of 8, other control
// characters read as cat -v writes them, and bytes that are not UTF-8 as "�".
func printable(text string) string {
	shown := make([]byte, 0, len(text))

	for _, char := range strings.ToValidUTF8(text, "�") {
		switch {
		case char == '\t':
			spaces := tabStop - utf8.RuneCount(shown)%tabStop
			shown = append(shown, strings.Repeat(" ", spaces)...)
		case char < ' ' || char == del:
			shown = utf8.AppendRune(append(shown, '^'), char^caretBit)
		default:
			shown = utf8.AppendRune(shown, char)
		}
	}

	return string(shown)
}
