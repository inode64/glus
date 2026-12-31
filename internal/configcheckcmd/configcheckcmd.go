// Package configcheckcmd implements "glus config-check".
package configcheckcmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus config-check"

const usage = `usage: glus config-check [options]

Reviews the package files of /etc/portage, as eix-test-obsolete does:
package.accept_keywords and package.keywords, package.mask, package.unmask, package.license, package.use and
package.env. It tells the lines that Portage skips, those whose atoms match no ebuild of the repositories, the
keywords that accept nothing more than the configuration already does, the unmasks of versions that nothing masks,
the lines that repeat earlier ones and the files of package.env that /etc/portage/env lacks. It also tells what
--fix would change: the USE flags that change no USE, the flags of make.conf that no ebuild declares, and the files
that are not in its format.

When standard output is a terminal, the findings show on a full-screen list, where a line can be deleted or its
file edited at that line, and the files are reviewed again after each change: that is all it changes. Elsewhere,
and with --no-interactive or --json, it writes them and changes nothing.

--fix rewrites the package files, /etc/portage/profile/package.provided and the lists of USE flags of make.conf, as
--diff shows first:
  - it joins the lines of an atom in one rule and orders the rules by atom and the values by name, the sign
    aside; in package.use the flags of each NAME: come after the others, and in make.conf ${USE} first; lines
    are 130 columns at most, with each comment above its rule;
  - it takes away a value that a later one undoes or repeats, what comes before "-*", a line that repeats
    another but in package.env, the USE flags that no version of the package declares, or no ebuild for
    make.conf, and unless --keep-redundant, those whose USE the rest of the configuration already gives;
  - it leaves a file whose new content would change, as glus computes it, the USE, keywords, masks, licenses or
    files of package.env of a version, and links, the files of config_readonly and those it cannot read as text
    or write.
It copies the files it changes into /etc/portage.before-config-fix-DATE first. It writes them all or none: when one
of them changed since the review, or cannot be written, the others stay as they are. It leaves the flags of
make.conf that an ebuild whose metadata cannot be read may declare, and those of package.use for its package.

Options:
  --root DIR          review the system mounted at DIR instead of /
  --json              write one JSON object: the findings, the lines reviewed and the problems; with --diff or
                      --fix, each file with its diff, why it is left and what was written
  --uninstalled       also tell the entries that match no installed package, but masks
  --no-interactive    write the findings, without the full-screen list
  --diff              write what --fix would change, as diff -u, with why it takes each value away
  --fix               change the files as --diff shows
  --keep-redundant    keep the USE flags whose USE the rest of the configuration already gives

Each finding is a line with the file and the line number, the entry and why it is worth a review; a summary
follows on standard error, after the lines that the list deleted and the files it saved.

Keys of the list: ↑↓ PgUp PgDn Home End move, Enter edits the file at the line of the finding, d deletes the line,
q quits. The editor saves with Ctrl-S and leaves with Esc. The files that config_readonly of glus.yml matches are
shown and not changed, neither here nor by --fix.

Exit status: 0 nothing to review, 1 some lines to review, or with --diff and --fix, changes not written, 2 usage
or configuration errors, 3 incomplete: an ebuild, a repository or a file of /etc/portage could not be read, so its
part was not judged.
`

type options struct {
	// console opens the terminal of the full-screen list; without it, the findings are written.
	console func() (tui.Console, error)
	// ebuilds keeps the ebuilds that a review reads for the next, after a change on the full-screen list.
	ebuilds       *config.Ebuilds
	root          string
	asJSON        bool
	uninstalled   bool
	noInteractive bool
	diff, fix     bool
	keepRedundant bool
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
	opts := options{
		console: nil, root: "/", asJSON: false, uninstalled: false, noInteractive: false, ebuilds: config.NewEbuilds(),
		diff: false, fix: false, keepRedundant: false,
	}

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	flags.BoolVar(&opts.uninstalled, "uninstalled", false, "")
	flags.BoolVar(&opts.noInteractive, "no-interactive", false, "")
	flags.BoolVar(&opts.diff, "diff", false, "")
	flags.BoolVar(&opts.fix, "fix", false, "")
	flags.BoolVar(&opts.keepRedundant, "keep-redundant", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err == nil && opts.uninstalled && (opts.diff || opts.fix) {
		err = errFixUninstalled
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	if opts.diff || opts.fix {
		return runFix(ctx, opts, stdout, stderr)
	}

	// The list is the default on a terminal alone, so that a pipe, a script or cron still get the findings written.
	if !opts.asJSON && !opts.noInteractive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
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

// review loads the configuration and the installed packages, and reviews the package files, with what a fix would
// change in those it may change. An error comes with the exit status that it stands for: ExitUsage when nothing was
// reviewed, ExitIncomplete when some entries were not judged.
func review(ctx context.Context, opts options) (config.Review, int, error) {
	empty := config.Review{Findings: nil, Problems: nil, Lines: 0}

	loaded, status, err := load(ctx, opts)
	if err != nil {
		return empty, status, err
	}

	found, err := loaded.cfg.Check(ctx, config.CheckOptions{Installed: loaded.installed, Uninstalled: opts.uninstalled})
	if err != nil {
		return found, cli.ExitIncomplete, err
	}

	readonly, err := configReadonly(loaded.root)
	if err == nil {
		var fixes []config.FileFix

		fixes, err = loaded.cfg.Fix(ctx, config.FixOptions{
			Skip: skipper(loaded.root, readonly, false), Installed: loaded.versions, Ebuilds: opts.ebuilds,
			KeepRedundant: opts.keepRedundant,
		})
		found.Findings = append(found.Findings, fixFindings(fixes)...)

		for _, item := range fixes {
			for _, ebuild := range item.Unread {
				if !slices.Contains(found.Problems, ebuild) {
					found.Problems = append(found.Problems, ebuild)
				}
			}
		}
	}

	if err != nil {
		found.Problems = append(found.Problems, "what a fix would change: "+err.Error())
	}

	return found, cli.CheckStatus(len(found.Problems) > 0, len(found.Findings) > 0), nil
}

// loadedSystem is what a review reads of the system: its tree, its configuration and its installed packages.
type loadedSystem struct {
	root      *fsroot.Root
	cfg       *config.Config
	installed []atom.Match
	versions  []config.Version
}

// load reads the configuration and the installed packages of the system of opts. An error comes with the exit
// status that it stands for.
func load(ctx context.Context, opts options) (loadedSystem, int, error) {
	loaded := loadedSystem{root: nil, cfg: nil, installed: nil, versions: nil}

	root, err := fstab.OpenPortage(opts.root)
	if err != nil {
		return loaded, cli.ExitUsage, err
	}

	cfg, err := config.Load(root)
	if err != nil {
		return loaded, cli.ExitUsage, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return loaded, cli.ExitUsage, err
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return loaded, cli.ExitIncomplete, err
	}

	loaded.root, loaded.cfg = root, cfg
	loaded.installed = make([]atom.Match, len(packages))
	loaded.versions = make([]config.Version, len(packages))

	parallel.Each(ctx, parallel.Readers, len(packages), func(index int) {
		pkg := packages[index]
		iuse, defaults := repo.SplitIUSE(database.Var(pkg, "IUSE"))
		loaded.installed[index] = pkg.Match()
		loaded.versions[index] = config.Version{
			Match:        loaded.installed[index],
			EAPI:         database.Var(pkg, "EAPI"),
			License:      database.Var(pkg, "LICENSE"),
			IUSE:         iuse,
			IUSEDefaults: defaults,
			Keywords:     strings.Fields(database.Var(pkg, "KEYWORDS")),
		}
	})

	err = ctx.Err()
	if err != nil {
		return loaded, cli.ExitIncomplete, fmt.Errorf("read installed metadata: %w", err)
	}

	return loaded, cli.ExitOK, nil
}

// fixFindings are what a review tells of fixes: the USE flags that change no USE, those of make.conf that no
// ebuild declares, which the review of the package files does not judge, and each file that is not as --fix writes
// it.
func fixFindings(fixes []config.FileFix) []config.Finding {
	var found []config.Finding

	for _, item := range fixes {
		if item.Kept != "" || item.After == item.Before {
			continue
		}

		for _, taken := range item.Findings {
			if flagFinding(taken) {
				found = append(found, taken)
			}
		}

		line, text := firstChange(item.Before, item.After)
		found = append(found, config.Finding{
			File: item.File, Kind: config.FindingFormat, Entry: text,
			Reason: "the file is not as glus config-check --fix writes it; --diff shows how", Line: line,
		})
	}

	return found
}

// flagFinding tells whether found is of a flag that a fix takes away, which its line may hold with others: one that
// changes no USE, or one of make.conf that no ebuild declares. Those of a package file are told line by line.
func flagFinding(found config.Finding) bool {
	return found.Kind == config.FindingRedundant ||
		found.Kind == config.FindingUnused && strings.HasPrefix(found.File, portageDir+"/make.conf")
}

// firstChange is the number and the text of the first line of before that after changes.
func firstChange(before, after string) (int, string) {
	old, changed := strings.Split(before, "\n"), strings.Split(after, "\n")

	for index, text := range old {
		if index >= len(changed) || changed[index] != text {
			return index + 1, strings.TrimSpace(text)
		}
	}

	return len(old), ""
}

// configReadonly reads the config_readonly patterns of glus.yml from root.
func configReadonly(root *fsroot.Root) ([]string, error) {
	return updatecmd.ConfigReadonly(root)
}

func toFindings(items []config.Finding) []finding {
	out := make([]finding, 0, len(items))
	for _, item := range items {
		out = append(out, finding(item))
	}

	return out
}

func writeJSON(stdout, stderr io.Writer, review config.Review, status int) int {
	out := report{Findings: toFindings(review.Findings), Problems: review.Problems, Lines: review.Lines}
	if out.Problems == nil {
		out.Problems = []string{}
	}

	return cli.WriteJSON(stdout, stderr, command, out, status)
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}
