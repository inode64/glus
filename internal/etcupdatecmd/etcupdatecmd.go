// Package etcupdatecmd implements "glus etc-update".
package etcupdatecmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
)

const command = "glus etc-update"

const usage = `usage: glus etc-update [options] [PATH...]

Merges the configuration updates that Portage sets aside below CONFIG_PROTECT, as etc-update does: rather than
overwrite a file that may have been edited, Portage installs its new version next to it as ._cfg0000_NAME. On a
full-screen list, each update can be compared with the current file and accepted whole, merged block by block or
discarded. With paths, absolute ones, it looks below them instead of CONFIG_PROTECT.

Before the list, the updates that need no review replace their files, as etc-update merges them on its own: those
below CONFIG_PROTECT_MASK, links to the same target, and files with the same mode, owner and group that change
only comments, blank lines and blanks at the end of lines. When a file has several updates, the newest counts and
the older ones go with it.

Options:
  --root DIR         work on the system mounted at DIR instead of /
  -p, --preen        merge the updates that need no review and quit, as etc-update --preen
  -l, --list         list the updates and quit, changing nothing
  --no-automerge     show every update on the list, also those that need no review

On Debian and Ubuntu it merges the updates that dpkg and ucf set aside below /etc: NAME.dpkg-dist and
NAME.ucf-dist, the new version of a file that was edited, NAME.ucf-new, and NAME.dpkg-new while no package is left
unfinished.

Keys of the list: ↑↓ PgUp PgDn Home End move, Enter reviews the update, a accepts it, d discards it, q quits.
Keys of a review: ↑↓ PgUp PgDn scroll, n and p go to the next and previous block, Space takes or keeps the current
block, m writes the file with the taken blocks, a accepts the whole update, d discards it, q goes back.
Every change asks for a "y" first.

Exit status: 0 no updates left, 1 updates left (with --preen: 0), 2 usage, configuration or terminal errors,
3 incomplete: a directory could not be read, an update could not be merged, or the run was stopped.
`

var errUsage = errors.New("invalid usage")

type options struct {
	console     func() (tui.Console, error)
	root        string
	paths       []string
	preen       bool
	list        bool
	noAutomerge bool
}

// Run runs "glus etc-update" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts.console = tui.Opener()

	return cli.Buffered(stdout, func(out *bufio.Writer) int { return run(ctx, opts, out, stderr) })
}

func parse(args []string) (*options, error) {
	opts := options{console: nil, root: "/", paths: nil, preen: false, list: false, noAutomerge: false}

	flags := cli.Flags(command)

	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.noAutomerge, "no-automerge", false, "")

	for _, name := range []string{"p", "preen"} {
		flags.BoolVar(&opts.preen, name, false, "")
	}

	for _, name := range []string{"l", "list"} {
		flags.BoolVar(&opts.list, name, false, "")
	}

	// Paths may come between options.
	paths, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	for _, name := range paths {
		// A path is of the system at --root, so a relative one would not be where the current directory is.
		if !path.IsAbs(name) {
			return nil, fmt.Errorf("%w: %s is not an absolute path", errUsage, name)
		}
	}

	opts.paths = paths

	switch {
	case opts.preen && opts.list:
		return nil, fmt.Errorf("%w: --preen merges and --list changes nothing; choose one", errUsage)
	case opts.noAutomerge && (opts.preen || opts.list):
		return nil, fmt.Errorf("%w: --no-automerge goes with the full-screen list alone", errUsage)
	}

	return &opts, nil
}

func run(ctx context.Context, opts *options, out, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	updater, err := newUpdater(ctx, root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	report := &reporter{out: out, stderr: stderr, names: tui.ReadOwners(root), problems: 0, automerged: 0}

	if opts.list || opts.preen {
		entries, collectErr := report.collect(ctx, updater, opts)

		switch {
		case collectErr != nil:
			return fail(stderr, collectErr, cli.ExitIncomplete)
		case opts.list:
			return report.list(entries)
		default:
			return report.preen(entries)
		}
	}

	// The terminal is checked before anything changes.
	term, err := opts.console()
	if err != nil {
		return fail(stderr, fmt.Errorf("the full-screen list %w; --list and --preen do without one", err),
			cli.ExitUsage)
	}

	entries, err := report.collect(ctx, updater, opts)
	if err != nil {
		return fail(stderr, cmp.Or(err, term.Close()), cli.ExitIncomplete)
	}

	return report.browse(ctx, &screen{
		updater: updater, pending: nil, open: nil, names: report.names, root: opts.root, status: "",
		entries: entries, lines: nil, starts: nil, cursor: 0, offset: 0, scroll: 0, block: 0,
		automerged: report.automerged, replaced: 0, merged: 0, discarded: 0,
	}, term)
}

// newUpdater finds the updates that the package manager of the tree sets aside: Portage below CONFIG_PROTECT, dpkg
// and ucf below /etc.
func newUpdater(ctx context.Context, root *fsroot.Root) (*etcupdate.Updater, error) {
	if distro.Detect(root).Family == distro.Debian {
		packages, err := dpkg.OpenPackages(ctx, root)
		if err != nil {
			return nil, err
		}

		return etcupdate.NewDpkg(root, packages), nil
	}

	// CONFIG_PROTECT comes from the profile, which may lie on a tree mounted on demand: unmounted, the profile
	// would read as invalid rather than as not mounted.
	err := fstab.Check(root, fstab.MountInfo, config.Dirs(root)...)
	if err != nil {
		return nil, err
	}

	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}

	return etcupdate.New(root, cfg.ConfigProtect(), cfg.ConfigProtectMask()), nil
}

// reporter writes what happens: merges to standard output, problems to standard error.
type reporter struct {
	out        io.Writer
	stderr     io.Writer
	names      tui.Owners
	problems   int
	automerged int
}

// collect finds the updates and prepares them for the list. Only an interruption is an error: what could not be
// read is a problem of the report.
func (r *reporter) collect(ctx context.Context, updater *etcupdate.Updater, opts *options) ([]*entry, error) {
	updates, err := updater.Find(ctx, opts.paths)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("find updates: %w", ctx.Err())
	}

	if err != nil {
		r.problem(err)
	}

	return r.prepare(ctx, updater, updates, !opts.list && !opts.noAutomerge)
}

// prepare reads the updates, and with automerge merges those that need no review. It returns the others. Once ctx
// ends, it leaves the rest as they are.
func (r *reporter) prepare(ctx context.Context, updater *etcupdate.Updater, updates []etcupdate.Update,
	automerge bool,
) ([]*entry, error) {
	entries := make([]*entry, 0, len(updates))

	for _, update := range updates {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("read the updates: %w", err)
		}

		if item := r.prepareOne(updater, update, automerge); item != nil {
			entries = append(entries, item)
		}
	}

	return entries, nil
}

// prepareOne is update as an entry of the list, or nil when it was merged or cannot be read.
func (r *reporter) prepareOne(updater *etcupdate.Updater, update etcupdate.Update, automerge bool) *entry {
	var (
		reason string
		err    error
	)

	if automerge {
		reason, err = updater.Automerge(update)
		if reason != "" {
			r.automerged++
			r.write("merged " + cli.Quote(update.Live) + " without review: " + reason + "\n")

			return nil
		}
	} else {
		reason, err = updater.Automatic(update)
	}

	// An automerge that failed, such as through a link to /dev/null, leaves the update on the list, where it can
	// still be discarded; only an update that cannot be read stays off it.
	if err != nil {
		r.problem(err)
	}

	change, readErr := updater.Read(update)
	if readErr != nil {
		if err == nil {
			r.problem(readErr)
		}

		return nil
	}

	return newEntry(change, reason)
}

// list writes one line per update, as the full-screen list shows it, and answers whether any is left.
func (r *reporter) list(entries []*entry) int {
	for _, item := range entries {
		r.write(cli.Quote(item.change.Update.Live) + "  " + kind(item.change) + ": " + summary(item, r.names) + "\n")
	}

	return r.status(len(entries))
}

// preen tells how many updates need a review; they do not make it fail, as etc-update --preen.
func (r *reporter) preen(entries []*entry) int {
	if len(entries) > 0 {
		text := cli.Plural(len(entries), "update needs", "updates need") + " a review: glus etc-update"
		cli.Write(r.stderr, command+": "+text+"\n", cli.ExitOK)
	}

	return r.status(0)
}

// browse shows the list on term, then tells what was done.
func (r *reporter) browse(ctx context.Context, list *screen, term tui.Console) int {
	err := tui.Session(ctx, list, term)
	if err != nil {
		return fail(r.stderr, err, cli.ExitIncomplete)
	}

	text := fmt.Sprintf("glus etc-update: accepted %d, merged in part %d, discarded %d, %s left\n", list.replaced,
		list.merged, list.discarded, cli.Plural(len(list.entries), "update", "updates"))
	if cli.Write(r.stderr, text, cli.ExitOK) != cli.ExitOK {
		return cli.ExitIncomplete
	}

	return r.status(len(list.entries))
}

// status is the exit status: incomplete after a problem, else whether updates are left, which --preen does not
// tell.
func (r *reporter) status(left int) int {
	switch {
	case r.problems > 0:
		return cli.ExitIncomplete
	case left > 0:
		return cli.ExitFound
	default:
		return cli.ExitOK
	}
}

func (r *reporter) write(text string) {
	if cli.Write(r.out, text, cli.ExitOK) != cli.ExitOK {
		r.problems++
	}
}

func (r *reporter) problem(err error) {
	r.problems++
	cli.Fail(r.stderr, command, err, cli.ExitOK)
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Fail(stderr, command, err, code)
}
