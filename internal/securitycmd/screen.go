package securitycmd

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: advisory  Space x: exclude/include  e: upgrade  q: quit"
	detailsKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous  Space x: exclude/include  e: upgrade  q: back"
	// upgradeOptions are those of emerge that e runs: the best version of the slot that the advisory fixes.
	upgradeOptions = "--oneshot --update"
	// synopsisWidth is where the synopsis of the details wraps, within the width of any terminal.
	synopsisWidth = 76
)

// affected is an installed package that an advisory affects: a row of the list.
type affected struct {
	advisory advisoryReport
	pkg      packageReport
}

// browse shows the affected packages on the full-screen list, and upgrades those that it did not leave out when e
// closed it. Without a terminal to show them on, it writes them, as it does elsewhere.
func browse(ctx context.Context, opts options, checked report, status int, stdout, stderr io.Writer) int {
	term, err := opts.console()
	if err != nil {
		return cli.Report(stdout, stderr, describe(checked), summary(checked), status)
	}

	rows := make([]affected, 0, len(checked.Advisories))

	for _, advisory := range checked.Advisories {
		for _, pkg := range advisory.Packages {
			rows = append(rows, affected{advisory: advisory, pkg: pkg})
		}
	}

	list := newScreen(opts, checked, rows)

	err = tui.Session(ctx, list, term)
	if err != nil {
		status = cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	written := cli.Write(stderr, summary(checked), cli.ExitOK)
	if err != nil || !list.Acted {
		return max(status, written)
	}

	var atoms []string

	for _, index := range list.Chosen() {
		if atom := upgrade(rows[index].pkg); !slices.Contains(atoms, atom) {
			atoms = append(atoms, atom)
		}
	}

	emerge := &cli.Emerge{
		Stdout: stdout, Stderr: stderr, Command: command, Program: opts.program, Env: nil, Pretend: false,
	}

	status = cmp.Or(emerge.Run(ctx, nil, nil, strings.Fields(upgradeOptions), atoms), written)
	if status == cli.ExitOK && len(checked.Problems) > 0 {
		return cli.ExitIncomplete
	}

	return status
}

// newScreen is the list of rows: the packages with a fixed version that emerge may install are in the upgrade, the
// others stay.
func newScreen(opts options, checked report, rows []affected) *tui.Picker {
	choices := make([]tui.Choice, 0, len(rows))

	for _, row := range rows {
		choice := tui.Choice{
			Name: row.pkg.Package, Row: row.advisory.ID + "  " + row.pkg.Package + "  " + row.advisory.Title + "; " +
				remedy(row.pkg),
			Locked: "", Why: "", Out: false,
		}

		if row.pkg.Unfixed || row.pkg.Upgrade == "" {
			choice.Locked, choice.Why = "no fix", remedy(row.pkg)
		}

		choices = append(choices, choice)
	}

	list := tui.NewPicker(choices)
	list.In, list.Out = "upgrade", "excluded"
	list.InNote, list.OutNote = "back in the upgrade", "left out of the upgrade"
	list.ActKey, list.ListKeys, list.DetailKeys = "e", listKeys, detailsKeys
	list.Details = func(index int) []tui.Line { return details(rows[index]) }

	list.Header = func() string {
		return "glus security  " + affecting(checked) + "  " + cli.Plural(len(list.Chosen()), "package",
			"packages") + " to upgrade  root " + opts.root
	}

	// e runs at once, as glus ebuild-diff rebuilds: the list shows what each package is upgraded to.
	list.Check = func() string {
		switch {
		case opts.program == "":
			return "e upgrades the running system alone, not that of --root " + opts.root
		case len(list.Chosen()) == 0:
			return "nothing to upgrade: every package is left out or has no fix"
		default:
			return ""
		}
	}

	if len(checked.Problems) > 0 {
		list.Status = "incomplete: " + strings.Join(checked.Problems, "; ")
	}

	return list
}

// upgrade is the atom that emerge upgrades the package to: the best version of its slot from the one that fixes it.
func upgrade(pkg packageReport) string {
	slot, _, _ := strings.Cut(pkg.Slot, "/")

	return ">=" + pkg.Upgrade + ":" + slot
}

// details tell the advisory of row, and what fixes its package.
func details(row affected) []tui.Line {
	advisory := row.advisory.advisory
	lines := []tui.Line{{Style: tui.Bold, Text: row.advisory.ID + "  " + row.advisory.Title}}

	for _, line := range wrap(advisory.Synopsis, synopsisWidth) {
		lines = append(lines, tui.Line{Style: "", Text: line})
	}

	lines = append(lines, tui.Line{Style: "", Text: ""},
		tui.Line{Style: "", Text: "Package: " + row.pkg.Package + ", slot " + row.pkg.Slot + ", ::" +
			row.pkg.Repository},
		tui.Line{Style: tui.Yellow, Text: "Fix: " + remedy(row.pkg)})

	if !row.pkg.Unfixed && row.pkg.Upgrade != "" {
		lines = append(lines, tui.Line{Style: "", Text: "emerge " + upgradeOptions + " '" + upgrade(row.pkg) + "'"})
	}

	if advisory.Announced != "" {
		lines = append(lines, tui.Line{Style: "", Text: "Announced: " + advisory.Announced})
	}

	lines = append(lines, tui.Line{Style: "", Text: "https://security.gentoo.org/glsa/" + row.advisory.ID})

	for _, bug := range advisory.Bugs {
		lines = append(lines, tui.Line{Style: "", Text: "https://bugs.gentoo.org/" + bug})
	}

	return lines
}

// wrap splits text into lines of at most width characters, between words.
func wrap(text string, width int) []string {
	var lines []string

	line := ""

	for word := range strings.FieldsSeq(text) {
		switch {
		case line == "":
			line = word
		case len(line)+1+len(word) > width:
			lines = append(lines, line)
			line = word
		default:
			line += " " + word
		}
	}

	if line != "" {
		lines = append(lines, line)
	}

	return lines
}
