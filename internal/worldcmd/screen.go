package worldcmd

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/world"
)

const (
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: who needs it  Space x: keep/remove  r: remove  q: quit"
	detailsKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous entry  Space x: keep/remove  r: remove  q: back"
	neededBy    = "needed by "
)

// browse shows the findings of report on the full-screen list, then removes the entries that it did not keep, when
// r closed it, as --fix --redundant does. Without a terminal to show them on, it writes them, as it does elsewhere.
func browse(ctx context.Context, opts options, report world.Report, stdout, stderr io.Writer) int {
	term, err := opts.console()
	if err != nil {
		return output(stdout, stderr, report, false)
	}

	list := newScreen(report, opts)

	err = tui.Session(ctx, list, term)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	if !list.Acted {
		count := pending(report)
		notes := slices.Concat(cli.Notes(command, report.Warnings), []string{
			command + ": " + cli.Plural(count, "entry", "entries") + " to review\n",
		})

		return cli.Write(stderr, strings.Join(notes, ""), cli.CheckStatus(false, count > 0))
	}

	return remove(ctx, opts, report, list.Chosen(), stdout, stderr)
}

// newScreen is the list of the findings of report: those that --fix removes are in the removal, the others stay,
// kept or for a review.
func newScreen(report world.Report, opts options) *tui.Picker {
	choices := make([]tui.Choice, 0, len(report.Findings))

	for _, finding := range report.Findings {
		choice := tui.Choice{Name: finding.Entry, Row: row(finding), Locked: "", Why: "", Out: false}

		switch {
		case finding.Removable:
		case finding.Kept:
			choice.Locked, choice.Why = "kept", finding.Reason
		default:
			choice.Locked, choice.Why = "stays", finding.Reason
		}

		choices = append(choices, choice)
	}

	list := tui.NewPicker(choices)
	list.In, list.Out = "remove", "keep"
	list.InNote, list.OutNote = "back in the removal", "kept in world"
	list.ActKey, list.ListKeys, list.DetailKeys = "r", listKeys, detailsKeys
	list.Details = func(index int) []tui.Line { return details(report.Findings[index]) }

	list.Header = func() string {
		return "glus world  " + cli.Plural(len(report.Findings), "entry", "entries") + " to review  " +
			strconv.Itoa(len(list.Chosen())) + " to remove  root " + opts.dir
	}

	// r runs at once: emerge --pretend --depclean checks world without the redundant entries before any goes, and
	// a copy of world is kept.
	list.Check = func() string {
		switch {
		case !opts.running:
			return "r removes entries of the running system alone, not of --root " + opts.dir
		case len(list.Chosen()) == 0:
			return "nothing to remove: every entry is kept"
		default:
			return ""
		}
	}

	if len(report.Warnings) > 0 {
		list.Status = "warning: " + strings.Join(report.Warnings, "; ")
	}

	return list
}

// row is the line of a finding on the list: its entry, why it is told, and its file when it is not world.
func row(finding world.Finding) string {
	text := finding.Entry + "  " + finding.Reason
	if finding.File != config.WorldFile {
		text += "  (" + finding.File + ")"
	}

	return text
}

// details tell where a finding is, and why it is told: what needs its package, one to a line.
func details(finding world.Finding) []tui.Line {
	lines := []tui.Line{
		{Style: tui.Bold, Text: finding.File + ":" + strconv.Itoa(finding.Line) + ": " + finding.Entry},
	}

	reason, needers, found := strings.Cut(finding.Reason, neededBy)
	if reason = strings.TrimRight(strings.TrimSpace(reason), ";:"); reason != "" {
		lines = append(lines, tui.Line{Style: "", Text: reason})
	}

	if found {
		lines = append(lines, tui.Line{Style: "", Text: strings.TrimSpace(neededBy) + ":"})

		for needer := range strings.SplitSeq(needers, ", ") {
			lines = append(lines, tui.Line{Style: "", Text: "  " + needer})
		}
	}

	return lines
}

// remove removes the entries chosen on the list, the indexes of findings of report, as --fix --redundant does: the
// review runs again, and leaves the rest in place.
func remove(ctx context.Context, opts options, report world.Report, chosen []int, stdout, stderr io.Writer) int {
	approved := map[[2]string]bool{}
	checked := ""

	for _, index := range chosen {
		finding := report.Findings[index]
		approved[[2]string{finding.File, finding.Entry}] = true

		if finding.Redundant {
			checked = ", once emerge --pretend --depclean agrees"
		}
	}

	status := cli.Write(stderr, command+": removing "+cli.Plural(len(chosen), "entry", "entries")+checked+"\n",
		cli.ExitOK)

	after, err := review(ctx, opts.dir, world.Options{
		Keep: nil, Leave: func(finding world.Finding) bool { return !approved[[2]string{finding.File, finding.Entry}] },
		Verify: opts.verify, Backup: "", Fix: true, Redundant: true,
	}, opts.keep)
	if err != nil {
		after.Problems = append(after.Problems, err.Error())
	}

	return max(status, output(stdout, stderr, after, false))
}

// pending counts the entries of report that need a review: those not kept.
func pending(report world.Report) int {
	count := 0

	for _, finding := range report.Findings {
		if !finding.Kept {
			count++
		}
	}

	return count
}
