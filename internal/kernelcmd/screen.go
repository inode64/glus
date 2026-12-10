package kernelcmd

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

const (
	listKeys    = "↑↓ PgUp PgDn Home End: move  Enter: paths  Space x: keep/remove  r: remove  q: quit"
	detailsKeys = "↑↓ PgUp PgDn Home End: scroll  n p: next/previous kernel  Space x: keep/remove  r: remove  q: back"
	// keptOnTheList is why clean keeps a kernel that Space kept on the list of -i.
	keptOnTheList = "chosen on the list"
)

var errNoTerminal = errors.New("no terminal")

// browse shows the kernels on the full-screen list, and removes those that clean would remove but for those that it
// kept, when r closed it. Without a terminal, it removes nothing and tells what clean would remove.
func (s *system) browse(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	plans := s.plan(opts.keep)
	if !slices.ContainsFunc(plans, func(plan kernelPlan) bool { return plan.removes() }) {
		return s.clean(opts, stdout, stderr)
	}

	term, err := tui.Console(nil), errNoTerminal
	if opts.console != nil {
		term, err = opts.console()
	}

	if err != nil {
		pretend := *opts
		pretend.pretend = true
		status := cli.Write(stderr, command+": -i needs a terminal: nothing is removed\n", cli.ExitOK)

		return max(status, s.clean(&pretend, stdout, stderr))
	}

	list := s.newScreen(opts, plans)

	err = tui.Session(ctx, list, term)

	switch {
	case err != nil:
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	case !list.Acted:
		return cli.Write(stdout, "Nothing removed\n", cli.ExitOK)
	default:
		s.keepOut(list, plans)

		return s.clean(opts, stdout, stderr)
	}
}

// newScreen is the list of the kernels of plans, the newest first: those that clean removes are in the removal, and
// the others stay.
func (s *system) newScreen(opts *options, plans []kernelPlan) *tui.Picker {
	choices := make([]tui.Choice, 0, len(plans))

	for _, plan := range plans {
		choice := tui.Choice{
			Name: plan.release, Row: plan.release + "  " + cli.Human(plan.freed()), Locked: "", Why: "", Out: false,
		}

		switch {
		case len(plan.reasons) > 0:
			choice.Row = plan.release + "  " + strings.Join(plan.reasons, ", ")
			choice.Locked, choice.Why = "kept", strings.Join(plan.reasons, ", ")
		case !plan.removes():
			choice.Row = plan.release + "  " + plan.state()
			choice.Locked, choice.Why = "left", plan.state()
		}

		choices = append(choices, choice)
	}

	list := tui.NewPicker(choices)
	list.In, list.Out = "remove", "keep"
	list.InNote, list.OutNote = "back in the removal", "kept for this run"
	list.ActKey, list.ListKeys, list.DetailKeys = "r", listKeys, detailsKeys
	list.Details = func(index int) []tui.Line { return details(plans[index]) }

	running := cmp.Or(s.running, "unknown")
	list.Header = func() string {
		return "glus kernel clean  " + kernelCount(len(plans)) + "  " + kernelCount(len(list.Chosen())) +
			" to remove  running " + running + "  root " + opts.root
	}

	list.Check = func() string {
		if len(list.Chosen()) == 0 {
			return "nothing to remove: every kernel is kept"
		}

		return ""
	}

	// The question tells what clean removes once the kernels kept on the list keep their paths too.
	list.Confirm = func() string {
		s.keepOut(list, plans)
		defer func() { s.kept = nil }()

		var (
			removed int
			freed   int64
		)

		for _, plan := range s.plan(opts.keep) {
			if plan.removes() {
				removed++
				freed += plan.freed()
			}
		}

		return "Remove " + kernelCount(removed) + ", " + cli.Human(freed) + "?"
	}

	return list
}

// keepOut keeps, when clean runs, the kernels of plans that the list took out of the removal.
func (s *system) keepOut(list *tui.Picker, plans []kernelPlan) {
	s.kept = map[string]bool{}

	for index, choice := range list.Choices {
		if choice.Out {
			s.kept[plans[index].release] = true
		}
	}
}

// details tell the paths of a kernel: in red those that clean removes, and the others of a kernel it removes as
// left.
func details(plan kernelPlan) []tui.Line {
	lines := make([]tui.Line, 0, 1+len(plan.paths))
	lines = append(lines, tui.Line{Style: tui.Bold, Text: plan.release + ": " + plan.state()})

	for _, item := range plan.paths {
		text := strings.TrimSuffix(pathLine(item), "\n")

		switch {
		case item.remove:
			lines = append(lines, tui.Line{Style: tui.Red, Text: text})
		case plan.removes():
			lines = append(lines, tui.Line{Style: "", Text: text + ": left"})
		default:
			lines = append(lines, tui.Line{Style: "", Text: text})
		}
	}

	return lines
}
