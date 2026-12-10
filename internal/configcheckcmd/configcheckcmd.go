// Package configcheckcmd implements "glus config-check".
package configcheckcmd

import (
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus config-check"

const usage = `usage: glus config-check [options]

Reviews the package files of /etc/portage, as eix-test-obsolete does, without changing anything:
package.accept_keywords and package.keywords, package.mask, package.unmask, package.license, package.use and
package.env. It tells the lines that Portage skips, those whose atoms match no ebuild of the repositories, the
keywords that accept nothing more than the configuration already does, the unmasks of versions that nothing masks,
the lines that repeat earlier ones and the files of package.env that /etc/portage/env lacks.

When standard output is a terminal, the findings show on a full-screen list, where a line can be deleted or its
file edited at that line, and the files are reviewed again after each change. Elsewhere, and with --no-interactive
or --json, it writes them.

Options:
  --root DIR          review the system mounted at DIR instead of /
  --json              write one JSON object: the findings, the lines reviewed and the problems
  --uninstalled       also tell the entries that match no installed package, but masks
  --no-interactive    write the findings, without the full-screen list

Each finding is a line with the file and the line number, the entry and why it is worth a review; a summary
follows on standard error, after the lines that the list deleted and the files it saved.

Keys of the list: ↑↓ PgUp PgDn Home End move, Enter edits the file at the line of the finding, d deletes the line,
q quits. The editor saves with Ctrl-S and leaves with Esc. The files that config_readonly of glus.yml matches are
shown and not changed.

Exit status: 0 nothing to review, 1 some lines to review, 2 usage or configuration errors, 3 incomplete: the
ebuilds of a package could not be read, and its entries were not judged.
`

type options struct {
	// console opens the terminal of the full-screen list; without it, the findings are written.
	console       func() (tui.Console, error)
	root          string
	asJSON        bool
	uninstalled   bool
	noInteractive bool
}

type report struct {
	Findings []finding `json:"findings"`
	Problems []string  `json:"problems"`
	Lines    int       `json:"lines"`
}

type finding struct {
	File   string `json:"file"`
	Kind   string `json:"kind"`
	Entry  string `json:"entry"`
	Reason string `json:"reason"`
	Line   int    `json:"line"`
}

// Run runs "glus config-check" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts := options{console: nil, root: "/", asJSON: false, uninstalled: false, noInteractive: false}

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	flags.BoolVar(&opts.uninstalled, "uninstalled", false, "")
	flags.BoolVar(&opts.noInteractive, "no-interactive", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	// The list is the default on a terminal alone, so that a pipe, a script or cron still get the findings written.
	if !opts.asJSON && !opts.noInteractive && tui.IsTerminal(stdout) {
		opts.console = func() (tui.Console, error) {
			term, openErr := tui.Open()
			if openErr != nil {
				return nil, openErr
			}

			return term, nil
		}
	}

	return execute(ctx, opts, stdout, stderr)
}

// execute reviews the package files as opts asks, and shows the findings on the full-screen list when opts has a
// console.
func execute(ctx context.Context, opts options, stdout, stderr io.Writer) int {
	found, status := check(ctx, opts, stderr)

	switch {
	case status == cli.ExitUsage:
		return status
	case opts.asJSON:
		return writeJSON(stdout, stderr, found, status)
	case opts.console != nil && len(found.Findings) > 0 && ctx.Err() == nil:
		return browse(ctx, opts, found, status, stdout, stderr)
	default:
		return cli.Report(stdout, stderr, describe(found), summary(found), status)
	}
}

// describe is a line for each finding: its file and line, its entry and its reason.
func describe(found config.Review) string {
	lines := make([]string, 0, len(found.Findings))
	for _, item := range found.Findings {
		lines = append(lines, findingLine(item)+"\n")
	}

	return strings.Join(lines, "")
}

func findingLine(item config.Finding) string {
	return cli.Quote(item.File) + ":" + strconv.Itoa(item.Line) + ": " + item.Entry + ": " + item.Reason
}

// summary tells the problems, and how many lines are to review of those reviewed.
func summary(found config.Review) string {
	messages := cli.Notes(command, found.Problems)

	messages = append(messages, command+": "+cli.Plural(len(found.Findings), "line", "lines")+" to review, of "+
		cli.Plural(found.Lines, "line", "lines")+"\n")

	return strings.Join(messages, "")
}

// check reviews the package files, and tells on stderr what kept it from doing so.
func check(ctx context.Context, opts options, stderr io.Writer) (config.Review, int) {
	found, status, err := review(ctx, opts)
	if err != nil {
		return found, fail(stderr, err, status)
	}

	return found, status
}

// review loads the configuration and the installed packages, and reviews the package files. An error comes with
// the exit status that it stands for: ExitUsage when nothing was reviewed, ExitIncomplete when some entries were
// not judged.
func review(ctx context.Context, opts options) (config.Review, int, error) {
	empty := config.Review{Findings: nil, Problems: nil, Lines: 0}

	root, err := fstab.OpenPortage(opts.root)
	if err != nil {
		return empty, cli.ExitUsage, err
	}

	cfg, err := config.Load(root)
	if err != nil {
		return empty, cli.ExitUsage, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return empty, cli.ExitUsage, err
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return empty, cli.ExitIncomplete, err
	}

	installed := make([]atom.Match, 0, len(packages))
	for _, pkg := range packages {
		installed = append(installed, pkg.Match())
	}

	found, err := cfg.Check(ctx, config.CheckOptions{Installed: installed, Uninstalled: opts.uninstalled})
	if err != nil {
		return found, cli.ExitIncomplete, err
	}

	return found, cli.CheckStatus(len(found.Problems) > 0, len(found.Findings) > 0), nil
}

func writeJSON(stdout, stderr io.Writer, review config.Review, status int) int {
	out := report{Findings: make([]finding, 0, len(review.Findings)), Problems: review.Problems, Lines: review.Lines}
	if out.Problems == nil {
		out.Problems = []string{}
	}

	for _, item := range review.Findings {
		out.Findings = append(out.Findings, finding{
			File: item.File, Kind: item.Kind, Entry: item.Entry, Reason: item.Reason, Line: item.Line,
		})
	}

	return cli.WriteJSON(stdout, stderr, command, out, status)
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}
