package ebuilddiffcmd

import (
	"fmt"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	rebuildWord = "rebuild"
	excludeWord = "excluded"
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: changes  Space x: exclude/include  e: rebuild  q: quit"
	changesKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous package  Space x: exclude/include  " +
		"e: rebuild  q: back"
)

// screen is the full-screen list of the packages whose ebuilds changed, and the changes of one of them.
type screen struct {
	*tui.Picker

	changes []change
}

// newScreen is the list of what changed in out, all of it in the rebuild, which refusal keeps e from running when it
// is not empty. The ebuilds that could not be read show on its status line.
func newScreen(out report, root, refusal string) *screen {
	choices := make([]tui.Choice, 0, len(out.Changes))
	for _, found := range out.Changes {
		choices = append(choices, tui.Choice{
			Name: found.Package, Row: found.Package + "::" + found.Repository + "  " + summary(found), Locked: "",
			Why: "", Out: false,
		})
	}

	list := &screen{Picker: tui.NewPicker(choices), changes: out.Changes}
	list.In, list.Out = rebuildWord, excludeWord
	list.InNote, list.OutNote = "back in the rebuild", "left out of the rebuild"
	list.ActKey, list.ListKeys, list.DetailKeys = "e", listKeys, changesKeys
	list.Details = func(index int) []tui.Line { return changeLines(out.Changes[index]) }

	list.Header = func() string {
		header := fmt.Sprintf("glus ebuild-diff  %d of %s changed  %d to rebuild  root %s", len(out.Changes),
			cli.Plural(out.Compared, "ebuild", "ebuilds"), len(list.Chosen()), root)
		if out.WithoutEbuild > 0 {
			header += "  " + cli.Plural(out.WithoutEbuild, "package", "packages") + " without an ebuild"
		}

		return header
	}

	// e runs at once: the list shows what it rebuilds, each package built again as it is.
	list.Check = func() string {
		switch {
		case refusal != "":
			return refusal
		case len(list.Chosen()) == 0:
			return "nothing to rebuild: every package is left out"
		default:
			return ""
		}
	}

	if len(out.Problems) > 0 {
		list.Status = "incomplete: " + strings.Join(out.Problems, "; ")
	}

	return list
}

// rebuild are the packages that changed but for those left out of the rebuild.
func (s *screen) rebuild() []change {
	chosen := s.Chosen()
	packages := make([]change, 0, len(chosen))

	for _, index := range chosen {
		packages = append(packages, s.changes[index])
	}

	return packages
}

// changeLines are the changes of found in the colours of diff --color: the keyword first when it changed, then the
// names of the two ebuilds and the hunks.
func changeLines(found change) []tui.Line {
	var lines []tui.Line

	if found.InstalledKeyword != found.Keyword {
		lines = append(lines, tui.Line{
			Style: tui.Yellow, Text: "keyword " + orNone(found.InstalledKeyword) + " -> " + orNone(found.Keyword),
		})
	}

	if len(found.Diff) > 0 {
		lines = append(lines, tui.Line{Style: tui.Bold, Text: "--- " + found.Installed},
			tui.Line{Style: tui.Bold, Text: "+++ " + found.Ebuild})
	}

	for _, text := range found.Diff {
		lines = append(lines, diffLine(text))
	}

	return lines
}

// diffLine is a line of a hunk in its colour: cyan its head, red a line removed and green one added.
func diffLine(text string) tui.Line {
	if text == "" {
		return tui.Line{Style: "", Text: ""}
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
	return tui.Line{Style: style, Text: text[:1] + tui.Printable(text[1:])}
}
