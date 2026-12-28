package ebuilddiffcmd

import (
	"fmt"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/tui"
)

// newScreen is the list of what changed in out, all of it in the rebuild, which e does not run on the root of
// another system. The ebuilds that could not be read show on its status line.
func newScreen(opts options, out report) *tui.Picker {
	choices := make([]tui.Choice, 0, len(out.Changes))
	versions := make([]string, 0, len(out.Changes))

	for _, found := range out.Changes {
		versions = append(versions, found.Package)
		choices = append(choices, tui.Choice{
			Name: found.Package, Row: found.Package + "::" + found.Repository + "  " + summary(found), Locked: "",
			Why: "", Out: false,
		})
	}

	list := tui.NewEmerge(choices, "rebuild")
	list.Opens, list.Elsewhere = "changes", opts.elsewhere
	list.Details = func(index int) []tui.Line { return changeLines(out.Changes[index]) }

	times := historycmd.AddBuildTimes(list, opts.root, versions, opts.times)

	list.Header = func() string {
		header := fmt.Sprintf("glus ebuild-diff  %d of %s changed  %d to rebuild%s  root %s", len(out.Changes),
			cli.Plural(out.Compared, "ebuild", "ebuilds"), len(list.Chosen()), times(), opts.root)
		if out.WithoutEbuild > 0 {
			header += "  " + cli.Plural(out.WithoutEbuild, "package", "packages") + " without an ebuild"
		}

		return header
	}

	// e runs at once: the list shows what it rebuilds, each package built again as it is.
	list.Empty = "nothing to rebuild: every package is left out"

	if len(out.Problems) > 0 {
		list.Status = "incomplete: " + strings.Join(out.Problems, "; ")
	}

	return list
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
