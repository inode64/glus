package revdepcmd

import (
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/vdb"
)

const (
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: broken files  Space x: exclude/include  e: rebuild  q: quit"
	detailsKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous  Space x: exclude/include  e: rebuild  q: back"
	leftWord    = "left"
	// fileLines are the lines of the details of a broken file: its path and what it needs.
	fileLines = 2
)

// item is a row of the list: the slot of a package, cat/pkg:slot as emerge takes it, or a file of no package, with
// its broken files.
type item struct {
	name  string
	files []revdep.Broken
}

// browse shows the slots of the packages of the broken files on the full-screen list, and builds again those that
// it did not leave out when e closed it. Without a terminal, it lists the broken files and builds nothing, as
// --list does.
func browse(ctx context.Context, opts *options, root *fsroot.Root, broken []revdep.Broken,
	owners map[string][]vdb.Package, stdout, stderr io.Writer,
) int {
	if opts.console == nil {
		status := cli.Write(stderr, command+": -i needs a terminal: nothing is built\n", cli.ExitOK)

		return max(status, cli.Write(stdout, report(broken, owners), cli.ExitFound))
	}

	targets, status := installable(ctx, root, owners, stderr)
	if status != cli.ExitOK || len(targets) == 0 {
		return max(status, cli.Write(stdout, report(broken, owners), cli.ExitOK))
	}

	term, err := opts.console()
	if err != nil {
		status = cli.Write(stderr, command+": -i needs a terminal: nothing is built\n", cli.ExitOK)

		return max(status, cli.Write(stdout, report(broken, owners), cli.ExitFound))
	}

	items := slotItems(broken, owners, targets)
	list := newScreen(opts, items, targets, len(broken))

	err = tui.Session(ctx, list, term)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	status = cli.Write(stdout, report(broken, owners), cli.ExitOK)

	switch {
	case status != cli.ExitOK:
		return status
	case !list.Acted:
		return cli.ExitFound
	}

	chosen := make([]string, 0, len(items))
	for _, index := range list.Chosen() {
		chosen = append(chosen, items[index].name)
	}

	return rebuild(ctx, opts, chosen, stdout, stderr)
}

// slotItems are the slots of the packages of broken, the targets that emerge can build first, and then the files of
// no package.
func slotItems(broken []revdep.Broken, owners map[string][]vdb.Package, targets []string) []item {
	bySlot := map[string][]revdep.Broken{}
	stray := make([]item, 0, len(broken))

	for _, file := range broken {
		if len(owners[file.Path]) == 0 {
			stray = append(stray, item{name: file.Path, files: []revdep.Broken{file}})
		}

		for _, pkg := range owners[file.Path] {
			slot := pkg.CPV.CP() + ":" + pkg.Slot.Main
			bySlot[slot] = append(bySlot[slot], file)
		}
	}

	items := make([]item, 0, len(bySlot)+len(stray))
	for _, slot := range targets {
		items = append(items, item{name: slot, files: bySlot[slot]})
	}

	for _, slot := range slices.Sorted(maps.Keys(bySlot)) {
		if !slices.Contains(targets, slot) {
			items = append(items, item{name: slot, files: bySlot[slot]})
		}
	}

	return append(items, stray...)
}

// newScreen is the list of items, the targets in the rebuild and the rest left.
func newScreen(opts *options, items []item, targets []string, broken int) *tui.Picker {
	choices := make([]tui.Choice, 0, len(items))

	for _, entry := range items {
		choice := tui.Choice{
			Name: entry.name, Row: entry.name + "  " + cli.Plural(len(entry.files), "broken file", "broken files"),
			Locked: "", Why: "", Out: false,
		}

		switch {
		case strings.HasPrefix(entry.name, "/"):
			choice.Row = tui.Printable(entry.name + "  needs " + strings.Join(entry.files[0].Missing, ", "))
			choice.Locked, choice.Why = leftWord, "no package installed it"
		case !slices.Contains(targets, entry.name):
			choice.Locked, choice.Why = leftWord, "no version of it can be installed: emerge would refuse it"
		}

		choices = append(choices, choice)
	}

	list := tui.NewPicker(choices)
	list.In, list.Out = "rebuild", "excluded"
	list.InNote, list.OutNote = "back in the rebuild", "left out of the rebuild"
	list.ActKey, list.ListKeys, list.DetailKeys = "e", listKeys, detailsKeys
	list.Details = func(index int) []tui.Line { return details(items[index].files) }

	root := cmp.Or(opts.root, "/")
	list.Header = func() string {
		return "glus revdep  " + cli.Plural(broken, "broken file", "broken files") + "  " +
			cli.Plural(len(list.Chosen()), "package", "packages") + " to rebuild  root " + root
	}

	// e runs at once, as glus revdep does without -i: emerge builds each slot again.
	list.Check = func() string {
		switch {
		case opts.elsewhere != "":
			return "e rebuilds the running system alone, not that of --root " + opts.elsewhere
		case len(list.Chosen()) == 0:
			return "nothing to rebuild: every package is left out"
		default:
			return ""
		}
	}

	return list
}

// details tell each broken file and what it misses.
func details(files []revdep.Broken) []tui.Line {
	lines := make([]tui.Line, 0, fileLines*len(files))

	for _, file := range files {
		lines = append(lines, tui.Line{Style: tui.Bold, Text: tui.Printable(file.Path)},
			tui.Line{Style: "", Text: "  needs " + tui.Printable(strings.Join(file.Missing, ", "))})
	}

	return lines
}
