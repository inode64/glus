// Package ebuilddiffcmd implements "glus ebuild-diff".
package ebuilddiffcmd

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus ebuild-diff"

const usage = `usage: glus ebuild-diff [options] [PACKAGE...]

Tells how the ebuilds of the installed packages changed in their repositories since Portage merged them, without a
new revision: it compares the ebuild that Portage keeps in /var/db/pkg with the one of the same version in the
repository that the package came from. It leaves out what needs no rebuild: blank lines, comments, the messages of
elog, einfo and ewarn, and the assignments of dependencies and metadata (*DEPEND, *_COMPAT, *_REQ_USE, USE_RUBY,
KEYWORDS, DESCRIPTION, HOMEPAGE, LICENSE, IUSE, REQUIRED_USE, RESTRICT, PROPERTIES, SRC_URI and ruby_add_*depend),
up to the line that closes a value or array that goes on over several lines. It also tells a change of the keyword
of the profile's ARCH. PACKAGE, such as sys-devel/gcc or gcc, limits it to those packages.

When standard output is a terminal, the packages that changed show on a full-screen list, where the changes of each
one show in the colours of diff --color, a package can be left out of the rebuild, for this run alone, and the others
rebuilt at once with emerge. Elsewhere, and with --no-interactive, --list or --json, it writes them.

Options:
  --root DIR          compare the system mounted at DIR instead of /
  --list              write only the packages that changed, without their changes
  --json              write one JSON object: the packages that changed, with their changes, and the problems
  --no-interactive    write the packages that changed with their changes, without the full-screen list
  -t, --time          tell how long building each package takes, and all of them, by the emerge log; the full-screen
                      list opens with it, as t shows it

For each package that changed, a line tells it, with its repository, and what changed; the changes follow as
diff -u shows them, each hunk headed by the lines of the two ebuilds where it begins. A summary on standard error
tells the packages compared and the emerge command that rebuilds those that changed, but for those left out on the
list.

Keys of the list: ↑↓ PgUp PgDn Home End move, Enter shows the changes of the package, Space or x leaves it out of
the rebuild or takes it back, t shows or hides how long building each package takes, by the emerge log, e rebuilds the
packages not left out at once, q quits.
Keys of the changes: ↑↓ PgUp PgDn Home End scroll, n and p go to the next and previous package, Space, x and e as on
the list, q goes back.
With e, the list closes and emerge --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going builds the packages again,
each version from its repository, going on with the others when one fails; it rebuilds the running system alone, so
not with --root of another one.

Exit status: 0 no ebuild changed, 1 some changed, 2 usage or configuration errors, 3 incomplete: the package
database or an ebuild could not be read; after e, the status of emerge, or 3 when an ebuild could not be read.
`

// contextLines are the unchanged lines around each change, as diff -u shows.
const contextLines = 3

// rebuildOptions rebuild a package as it is installed: the world file stays as it was, and the dependencies, which
// did not change, are not built again. The binary package of the same version comes from the ebuild before the change.
// A package that fails leaves the others to be built.
const rebuildOptions = "--oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going"

type options struct {
	// console opens the terminal of the full-screen list; without it, the changes are written.
	console func() (tui.Console, error)
	// program is the emerge that the list rebuilds with, and elsewhere the --root of another system, which emerge
	// would not build, or empty.
	program       string
	elsewhere     string
	root          string
	deps          []atom.Dep
	names         []string
	asJSON        bool
	list          bool
	times         bool
	noInteractive bool
}

// change is an installed package whose ebuild changed in its repository.
type change struct {
	Package    string `json:"package"`
	Repository string `json:"repository"`
	// Installed is the ebuild that Portage keeps, and Ebuild the one of the repository.
	Installed string `json:"installed"`
	Ebuild    string `json:"ebuild"`
	// InstalledKeyword and Keyword are the keywords of ARCH in each, such as "~amd64", or empty.
	InstalledKeyword string `json:"installed_keyword"`
	Keyword          string `json:"keyword"`
	// Diff are the lines of the changes, as diff -u shows them after its file names.
	Diff    []string `json:"diff"`
	Removed int      `json:"removed"`
	Added   int      `json:"added"`
}

type report struct {
	Changes  []change `json:"changes"`
	Problems []string `json:"problems"`
	// Compared counts the packages whose ebuilds were compared, and WithoutEbuild those whose repository has no
	// ebuild of their version any more, or is not configured.
	Compared      int `json:"compared"`
	WithoutEbuild int `json:"without_ebuild"`
}

// Run runs "glus ebuild-diff" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts := options{
		console: nil, program: "emerge", elsewhere: "", root: "/", deps: nil, names: nil, asJSON: false, list: false,
		times: false, noInteractive: false,
	}

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.list, "list", false, "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	flags.BoolVar(&opts.noInteractive, "no-interactive", false, "")
	cli.BoolFlag(flags, &opts.times, "t", "time")

	names, err := cli.ParseWords(flags, args)
	if err == nil && opts.asJSON && opts.times {
		err = historycmd.ErrTimesJSON
	}

	if err == nil {
		opts.names = names
		opts.deps, err = cli.ParseAtoms(names)
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts.elsewhere = cli.Elsewhere(opts.root)

	// The list is the default on a terminal alone, so that a pipe, a script or cron still get the changes written.
	if !opts.list && !opts.asJSON && !opts.noInteractive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
	}

	return execute(ctx, opts, stdout, stderr)
}

// execute compares the ebuilds as opts asks, and shows what changed on the full-screen list when opts has a console.
func execute(ctx context.Context, opts options, stdout, stderr io.Writer) int {
	out, status := compare(ctx, opts, stderr)

	switch {
	case status == cli.ExitUsage:
		return status
	case opts.asJSON:
		return cli.WriteJSON(stdout, stderr, command, out, status)
	case opts.console != nil && len(out.Changes) > 0 && ctx.Err() == nil:
		return browse(ctx, opts, out, status, stdout, stderr)
	default:
		return write(opts, out, status, stdout, stderr)
	}
}

// write writes the changes, with how long building each package takes when opts asks for it.
func write(opts options, out report, status int, stdout, stderr io.Writer) int {
	cells := make([]string, len(out.Changes))
	total := ""

	if opts.times && len(out.Changes) > 0 {
		builds := make([]string, len(out.Changes))
		for index, found := range out.Changes {
			builds[index] = found.Package
		}

		cells, total = historycmd.BuildTimes(opts.root, builds, builds)
	}

	messages := notes(out, out.Changes)

	if total != "" {
		messages += command + ": build time: " + total + "\n"
	}

	return cli.Report(stdout, stderr, describe(out.Changes, cells, opts.list), messages, status)
}

// browse shows the changes on the full-screen list, then rebuilds the packages not left out there when the list
// closed for it, or else tells the command that does. Without a terminal to show them on, it writes them, as it does
// by default elsewhere.
func browse(ctx context.Context, opts options, out report, status int, stdout, stderr io.Writer) int {
	term, err := opts.console()
	if err != nil {
		return write(opts, out, status, stdout, stderr)
	}

	list := newScreen(opts, out)

	err = tui.Session(ctx, list, term)
	if err != nil {
		status = cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	if err != nil || !list.Acted {
		return cli.Write(stderr, notes(out, list.Pick(out.Changes)), status)
	}

	return rebuild(ctx, opts, out, list.Pick(out.Changes), stdout, stderr)
}

// rebuild tells the summary and runs emerge on packages, and returns its status, or ExitIncomplete when emerge
// built them but an ebuild could not be read.
func rebuild(ctx context.Context, opts options, out report, packages []change, stdout, stderr io.Writer) int {
	status := cli.Write(stderr, strings.Join(tally(out, packages), ""), cli.ExitOK)
	emerge := &cli.Emerge{
		Stdout: stdout, Stderr: stderr, Command: command, Program: opts.program, Env: nil, Pretend: false,
	}

	status = cmp.Or(emerge.Run(ctx, nil, nil, strings.Fields(rebuildOptions), atoms(packages)), status)
	if status == cli.ExitOK && len(out.Problems) > 0 {
		return cli.ExitIncomplete
	}

	return status
}

// compare reads the installed packages and compares the ebuild of each one with that of its repository.
func compare(ctx context.Context, opts options, stderr io.Writer) (report, int) {
	out := report{Changes: []change{}, Problems: []string{}, Compared: 0, WithoutEbuild: 0}

	// A repository that is not mounted would leave every package without its ebuild.
	root, err := fstab.OpenPortage(opts.root)
	if err != nil {
		return out, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	cfg, err := config.Load(root)
	if err != nil {
		return out, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	packages, status, err := installed(ctx, root, opts)
	if err != nil {
		return out, cli.Fail(stderr, command, err, status)
	}

	// Reading a shared repository can be slow. Keep the report in installed-package order.
	results := make([]report, len(packages))
	parallel.Each(ctx, parallel.Readers, len(packages), func(index int) {
		results[index].compare(root, cfg, packages[index])
	})

	for _, result := range results {
		out.Compared += result.Compared
		out.WithoutEbuild += result.WithoutEbuild
		out.Changes = append(out.Changes, result.Changes...)
		out.Problems = append(out.Problems, result.Problems...)
	}

	err = ctx.Err()
	if err != nil {
		out.Problems = append(out.Problems, err.Error())
	}

	return out, cli.CheckStatus(len(out.Problems) > 0, len(out.Changes) > 0)
}

// installed are the installed packages that opts selects, with the exit status on failure.
func installed(ctx context.Context, root *fsroot.Root, opts options) ([]vdb.Package, int, error) {
	database, err := vdb.Open(root)
	if err != nil {
		if errors.Is(err, vdb.ErrNoDatabase) {
			return nil, cli.ExitUsage, err
		}

		return nil, cli.ExitIncomplete, err
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, cli.ExitIncomplete, err
	}

	chosen, err := cli.Choose(packages, opts.deps, opts.names)
	if err != nil {
		return nil, cli.ExitUsage, err
	}

	return chosen, cli.ExitOK, nil
}

// compare compares the ebuild of pkg with that of the same version in its repository, and adds what changed.
func (r *report) compare(root *fsroot.Root, cfg *config.Config, pkg vdb.Package) {
	repository := cfg.Repos().Get(pkg.Repo)
	if repository == nil {
		r.WithoutEbuild++

		return
	}

	cpv := pkg.CPV
	ebuild := path.Join(repository.Location, cpv.Category, cpv.Name, cpv.PF()+".ebuild")

	updated, err := root.ReadFile(ebuild)
	if errors.Is(err, fs.ErrNotExist) {
		r.WithoutEbuild++

		return
	}

	merged := []byte(nil)
	installedEbuild := path.Join(vdb.DatabaseDir, cpv.Category, cpv.PF(), cpv.PF()+".ebuild")

	if err == nil {
		merged, err = root.ReadFile(installedEbuild)
	}

	if err != nil {
		r.Problems = append(r.Problems, cpv.String()+": "+err.Error())

		return
	}

	r.Compared++

	found := differences(string(merged), string(updated), cfg.Arch)
	if len(found.Diff) > 0 || found.InstalledKeyword != found.Keyword {
		found.Package, found.Repository, found.Installed, found.Ebuild = cpv.String(), pkg.Repo, installedEbuild, ebuild
		r.Changes = append(r.Changes, found)
	}
}

// differences are the changes from the meaningful lines of merged to those of updated, with the keywords of arch.
func differences(merged, updated, arch string) change {
	before, after := meaningful(merged), meaningful(updated)
	found := change{
		Package: "", Repository: "", Installed: "", Ebuild: "", Diff: []string{}, Removed: 0, Added: 0,
		InstalledKeyword: keyword(merged, arch), Keyword: keyword(updated, arch),
	}

	diff := etcupdate.Compare(joined(before), joined(after))

	for _, hunk := range diff.Hunks(contextLines) {
		found.Diff = append(found.Diff, "@@ -"+strconv.Itoa(number(before, hunk.OldFrom))+" +"+
			strconv.Itoa(number(after, hunk.NewFrom))+" @@")

		for _, text := range hunk.Lines {
			found.Diff = append(found.Diff, string(text.Kind)+text.Text)

			switch text.Kind {
			case etcupdate.KindRemoved:
				found.Removed++
			case etcupdate.KindAdded:
				found.Added++
			}
		}
	}

	return found
}

// joined are the texts of lines, each with its "\n".
func joined(lines []line) []byte {
	size := 0
	for _, kept := range lines {
		size += len(kept.text) + 1
	}

	out := make([]byte, 0, size)
	for _, kept := range lines {
		out = append(out, kept.text...)
		out = append(out, '\n')
	}

	return out
}

// number is the line of the file where lines[index] is, or past their end the last one, as a hunk that adds lines
// at the end of a file begins there.
func number(lines []line, index int) int {
	switch {
	case index < len(lines):
		return lines[index].number
	case len(lines) > 0:
		return lines[len(lines)-1].number
	default:
		return 0
	}
}

// describe writes a line for each change after its cell, and unless list, its changes.
func describe(changes []change, cells []string, list bool) string {
	lines := make([]string, 0, len(changes))

	for index, found := range changes {
		lines = append(lines, cells[index]+found.Package+"::"+found.Repository+": "+summary(found))

		if !list && len(found.Diff) > 0 {
			lines = append(lines, "--- "+found.Installed, "+++ "+found.Ebuild)
			lines = append(lines, found.Diff...)
		}
	}

	if len(lines) == 0 {
		return ""
	}

	return strings.Join(lines, "\n") + "\n"
}

// summary tells how many lines changed, and how the keyword did.
func summary(found change) string {
	var parts []string

	switch {
	case found.Removed > 0 && found.Added > 0:
		parts = append(parts, cli.Plural(found.Removed, "line", "lines")+" removed, "+strconv.Itoa(found.Added)+
			" added")
	case found.Removed > 0:
		parts = append(parts, cli.Plural(found.Removed, "line", "lines")+" removed")
	case found.Added > 0:
		parts = append(parts, cli.Plural(found.Added, "line", "lines")+" added")
	}

	if found.InstalledKeyword != found.Keyword {
		parts = append(parts, "keyword "+orNone(found.InstalledKeyword)+" -> "+orNone(found.Keyword))
	}

	return strings.Join(parts, "; ")
}

// orNone is word, or "none" when it is empty.
func orNone(word string) string {
	if word == "" {
		return "none"
	}

	return word
}

// notes are the problems, the summary and the command that rebuilds rebuild, the packages that changed but for
// those left out of the rebuild on the list.
func notes(out report, rebuild []change) string {
	messages := tally(out, rebuild)

	if len(rebuild) > 0 {
		whom := "them"
		if len(rebuild) < len(out.Changes) {
			whom = "the others"
		}

		messages = append(messages, command+": to rebuild "+whom+": emerge "+rebuildOptions+" "+
			strings.Join(atoms(rebuild), " ")+"\n")
	}

	return strings.Join(messages, "")
}

// tally are the problems, and the line that counts the ebuilds compared, those that changed and those of them left
// out of rebuild.
func tally(out report, rebuild []change) []string {
	total := command + ": " + strconv.Itoa(len(out.Changes)) + " of " +
		cli.Plural(out.Compared, "ebuild", "ebuilds") + " changed in the repositories since the merge"
	if out.WithoutEbuild > 0 {
		total += "; " + cli.Plural(out.WithoutEbuild, "package", "packages") +
			" without an ebuild of the installed version"
	}

	if excluded := len(out.Changes) - len(rebuild); excluded > 0 {
		total += "; " + strconv.Itoa(excluded) + " left out of the rebuild"
	}

	return append(cli.Notes(command, out.Problems), total+"\n")
}

// atoms are the atoms of changes for emerge: each version from its repository.
func atoms(changes []change) []string {
	atoms := make([]string, 0, len(changes))
	for _, found := range changes {
		atoms = append(atoms, "="+found.Package+"::"+found.Repository)
	}

	return atoms
}
