package kernelcmd

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
)

// keptOnTheList is why clean keeps a kernel that Space kept on the list of -i.
const keptOnTheList = "chosen on the list"

// changedSince is why clean keeps a kernel that has a path to remove now, which the list did not tell.
const changedSince = "changed since the list showed it"

// browse shows the kernels of plans on the full-screen list, and removes those that clean would remove but for those
// that it kept, when r closed it. Without a terminal, it removes nothing and tells what clean would remove.
func (s *system) browse(
	ctx context.Context, opts *options, plans []kernelPlan, stdout, stderr io.Writer,
) int {
	if !slices.ContainsFunc(plans, func(plan kernelPlan) bool { return plan.removes() }) {
		return s.clean(ctx, opts, plans, stdout, stderr)
	}

	term, err := tui.Console(nil), tui.ErrNoTerminal
	if opts.console != nil {
		term, err = opts.console()
	}

	if err != nil {
		pretend := *opts
		pretend.pretend = true
		status := cli.Write(stderr, command+": -i needs a terminal: nothing is removed\n", cli.ExitOK)

		return max(status, s.clean(ctx, &pretend, plans, stdout, stderr))
	}

	list := s.newScreen(opts, plans)

	err = tui.Session(ctx, list, term)

	switch {
	case err != nil:
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	case !list.Acted:
		return cli.Write(stdout, "Nothing removed\n", cli.ExitOK)
	}

	now, current, err := s.again(ctx, opts)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	return now.clean(ctx, opts, confirm(list, plans, current), stdout, stderr)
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

	list := tui.NewRemoval(choices, "kept for this run")
	list.Opens = "paths"
	list.Details = func(index int) []tui.Line { return details(chosen(list, plans)[index]) }

	running := cmp.Or(s.running, "unknown")
	list.Header = func() string {
		return "glus kernel clean  " + kernelCount(len(plans)) + "  " + kernelCount(len(list.Chosen())) +
			" to remove  running " + running + "  root " + opts.root
	}

	list.Empty = "nothing to remove: every kernel is kept"

	list.Confirm = func() string {
		removed, freed := removal(chosen(list, plans))

		return "Remove " + kernelCount(removed) + ", " + cli.Human(freed) + "?"
	}

	return list
}

// chosen are plans once the kernels that the list took out of the removal are kept.
func chosen(list *tui.Picker, plans []kernelPlan) []kernelPlan {
	picked := slices.Clone(plans)
	for index := range picked {
		picked[index].paths = slices.Clone(picked[index].paths)
	}

	keepWhole(picked, keptOnTheList, takenOut(list))

	return picked
}

// takenOut tells whether the list took a kernel out of the removal.
func takenOut(list *tui.Picker) func(*kernelPlan) bool {
	return func(plan *kernelPlan) bool {
		return slices.ContainsFunc(list.Choices, func(choice tui.Choice) bool {
			return choice.Out && choice.Name == plan.release
		})
	}
}

// keepWhole keeps for reason, with the paths that they share, the kernels of plans that clean would remove and that
// keep tells.
func keepWhole(plans []kernelPlan, reason string, keep func(*kernelPlan) bool) {
	for index := range plans {
		plan := &plans[index]
		if plan.removes() && keep(plan) {
			plan.reasons = []string{reason}
		}
	}

	decide(plans)
}

// again reads the system once more: a kernel may have been installed, or /boot unmounted, while the list showed.
func (s *system) again(ctx context.Context, opts *options) (*system, []kernelPlan, error) {
	now, err := open(s.root, opts)
	if err != nil {
		return nil, nil, err
	}

	err = now.own(ctx)
	if err != nil {
		return nil, nil, err
	}

	plans, err := now.cleanable(opts.keep)

	return now, plans, err
}

// confirm keeps the kernels of plans, those of the system as it is now, that the list took out of the removal, and
// those with a path to remove that the list, which showed the plans of shown, did not tell.
func confirm(list *tui.Picker, shown, plans []kernelPlan) []kernelPlan {
	told := map[string]bool{}

	for _, plan := range chosen(list, shown) {
		for _, item := range plan.paths {
			told[item.name] = told[item.name] || item.remove
		}
	}

	keepWhole(plans, keptOnTheList, takenOut(list))
	keepWhole(plans, changedSince, func(plan *kernelPlan) bool {
		return slices.ContainsFunc(plan.paths, func(item kernelPath) bool { return item.remove && !told[item.name] })
	})

	return plans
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
