// Package configcheckcmd implements "glus config-check".
package configcheckcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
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

Options:
  --root DIR       review the system mounted at DIR instead of /
  --json           write one JSON object: the findings, the lines reviewed and the problems
  --uninstalled    also tell the entries that match no installed package, but masks

Each finding is a line with the file and the line number, the entry and why it is worth a review; a summary
follows on standard error.

Exit status: 0 nothing to review, 1 some lines to review, 2 usage or configuration errors, 3 incomplete: the
ebuilds of a package could not be read, and its entries were not judged.
`

type options struct {
	root        string
	asJSON      bool
	uninstalled bool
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
	opts := options{root: "/", asJSON: false, uninstalled: false}

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	flags.BoolVar(&opts.uninstalled, "uninstalled", false, "")

	err := flags.Parse(args)
	if err == nil && flags.NArg() > 0 {
		err = fmt.Errorf("%w %s", errArgument, flags.Arg(0))
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	review, status := check(ctx, opts, stderr)
	if status == cli.ExitUsage {
		return status
	}

	if opts.asJSON {
		return writeJSON(stdout, stderr, review, status)
	}

	lines := make([]string, 0, len(review.Findings))
	for _, item := range review.Findings {
		lines = append(lines, cli.Quote(item.File)+":"+strconv.Itoa(item.Line)+": "+item.Entry+": "+item.Reason+"\n")
	}

	messages := make([]string, 0, len(review.Problems)+1)
	for _, problem := range review.Problems {
		messages = append(messages, command+": "+problem+"\n")
	}

	messages = append(messages, command+": "+cli.Plural(len(review.Findings), "line", "lines")+" to review, of "+
		cli.Plural(review.Lines, "line", "lines")+"\n")

	return max(
		cli.Write(stdout, strings.Join(lines, ""), status),
		cli.Write(stderr, strings.Join(messages, ""), status),
	)
}

// errArgument reports a word that is not an option: the command takes none.
var errArgument = errors.New("unexpected argument")

// check loads the configuration and the installed packages, and reviews the package files.
func check(ctx context.Context, opts options, stderr io.Writer) (config.Review, int) {
	empty := config.Review{Findings: nil, Problems: nil, Lines: 0}

	root, err := fsroot.New(opts.root)
	if err != nil {
		return empty, fail(stderr, err, cli.ExitUsage)
	}

	err = fstab.Check(root, fstab.MountInfo, config.Dirs(root)...)
	if err != nil {
		return empty, fail(stderr, err, cli.ExitUsage)
	}

	cfg, err := config.Load(root)
	if err != nil {
		return empty, fail(stderr, err, cli.ExitUsage)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return empty, fail(stderr, err, cli.ExitUsage)
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return empty, fail(stderr, err, cli.ExitIncomplete)
	}

	installed := make([]atom.Match, 0, len(packages))
	for _, pkg := range packages {
		installed = append(installed, atom.Match{Slot: pkg.Slot, Repo: pkg.Repo, CPV: pkg.CPV})
	}

	review, err := cfg.Check(ctx, config.CheckOptions{Installed: installed, Uninstalled: opts.uninstalled})

	status := cli.ExitOK

	switch {
	case err != nil:
		status = fail(stderr, err, cli.ExitIncomplete)
	case len(review.Problems) > 0:
		status = cli.ExitIncomplete
	case len(review.Findings) > 0:
		status = cli.ExitFound
	}

	return review, status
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

	content, err := json.Marshal(out)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	return cli.Write(stdout, string(content)+"\n", status)
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Write(stderr, command+": "+err.Error()+"\n", status)
}
