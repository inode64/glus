// Package ebuilddiffcmd implements "glus ebuild-diff".
package ebuilddiffcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus ebuild-diff"

const usage = `usage: glus ebuild-diff [options] [PACKAGE...]

Tells how the ebuilds of the installed packages changed in their repositories since Portage merged them, without a
new revision: it compares the ebuild that Portage keeps in /var/db/pkg with the one of the same version in the
repository that the package came from. It leaves out what needs no rebuild: blank lines, comments, the messages of
elog, einfo and ewarn, and the assignments of dependencies and metadata (*DEPEND, KEYWORDS, DESCRIPTION, HOMEPAGE,
LICENSE, IUSE, REQUIRED_USE, RESTRICT, PROPERTIES, SRC_URI and ruby_add_*depend), up to the line that closes a
value that goes on over several lines. It also tells a change of the keyword of the profile's ARCH. PACKAGE, such as
sys-devel/gcc or gcc, limits it to those packages.

Options:
  --root DIR   compare the system mounted at DIR instead of /
  --list       write only the packages that changed, without their changes
  --json       write one JSON object: the packages that changed, with their changes, and the problems

For each package that changed, a line tells it, with its repository, and what changed; the changes follow as
diff -u shows them, each hunk headed by the lines of the two ebuilds where it begins. A summary on standard error
tells the packages compared and the emerge command that rebuilds those that changed.

Exit status: 0 no ebuild changed, 1 some changed, 2 usage or configuration errors, 3 incomplete: an ebuild could
not be read.
`

// contextLines are the unchanged lines around each change, as diff -u shows.
const contextLines = 3

var errNoMatch = errors.New("no installed package matches")

type options struct {
	root   string
	deps   []atom.Dep
	names  []string
	asJSON bool
	list   bool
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
	opts := options{root: "/", deps: nil, names: nil, asJSON: false, list: false}

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.list, "list", false, "")
	flags.BoolVar(&opts.asJSON, "json", false, "")

	names, err := cli.ParseWords(flags, args)
	if err == nil {
		opts.names = names
		opts.deps, err = cli.ParseAtoms(names)
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	out, status := compare(ctx, opts, stderr)
	if status == cli.ExitUsage {
		return status
	}

	if opts.asJSON {
		return cli.WriteJSON(stdout, stderr, command, out, status)
	}

	return cli.Report(stdout, stderr, describe(out.Changes, opts.list), notes(out), status)
}

// compare reads the installed packages and compares the ebuild of each one with that of its repository.
func compare(ctx context.Context, opts options, stderr io.Writer) (report, int) {
	out := report{Changes: []change{}, Problems: []string{}, Compared: 0, WithoutEbuild: 0}

	root, err := fsroot.New(opts.root)
	if err == nil {
		// A repository that is not mounted would leave every package without its ebuild.
		err = fstab.Check(root, fstab.MountInfo, config.Dirs(root)...)
	}

	if err != nil {
		return out, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	cfg, err := config.Load(root)
	if err != nil {
		return out, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	packages, err := installed(ctx, root, opts)
	if err != nil {
		return out, cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	for _, pkg := range packages {
		if ctx.Err() != nil {
			out.Problems = append(out.Problems, ctx.Err().Error())

			break
		}

		out.compare(root, cfg, pkg)
	}

	return out, cli.CheckStatus(len(out.Problems) > 0, len(out.Changes) > 0)
}

// installed are the installed packages that opts selects.
func installed(ctx context.Context, root *fsroot.Root, opts options) ([]vdb.Package, error) {
	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	packages, err := database.Packages(ctx)
	if err != nil || len(opts.deps) == 0 {
		return packages, err
	}

	chosen, unmatched := cli.Select(packages, opts.deps)
	if len(unmatched) > 0 {
		return nil, fmt.Errorf("%w %s", errNoMatch, opts.names[unmatched[0]])
	}

	return chosen, nil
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

	diff := etcupdate.Compare([]byte(joined(before)), []byte(joined(after)))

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
func joined(lines []line) string {
	texts := make([]string, 0, len(lines))
	for _, kept := range lines {
		texts = append(texts, kept.text+"\n")
	}

	return strings.Join(texts, "")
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

// describe writes a line for each change, and unless list, its changes.
func describe(changes []change, list bool) string {
	lines := make([]string, 0, len(changes))

	for _, found := range changes {
		lines = append(lines, found.Package+"::"+found.Repository+": "+summary(found))

		if !list && len(found.Diff) > 0 {
			lines = slices.Concat(lines, []string{"--- " + found.Installed, "+++ " + found.Ebuild}, found.Diff)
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

// notes are the problems, the summary and the command that rebuilds the packages that changed.
func notes(out report) string {
	messages := make([]string, 0, len(out.Problems))
	for _, problem := range out.Problems {
		messages = append(messages, command+": "+problem+"\n")
	}

	total := command + ": " + strconv.Itoa(len(out.Changes)) + " of " +
		cli.Plural(out.Compared, "ebuild", "ebuilds") + " changed in the repositories since the merge"
	if out.WithoutEbuild > 0 {
		total += "; " + cli.Plural(out.WithoutEbuild, "package", "packages") +
			" without an ebuild of the installed version"
	}

	messages = append(messages, total+"\n")

	if len(out.Changes) > 0 {
		atoms := make([]string, 0, len(out.Changes))
		for _, found := range out.Changes {
			atoms = append(atoms, "="+found.Package+"::"+found.Repository)
		}

		messages = append(messages, command+": to rebuild them: emerge --oneshot --nodeps "+
			strings.Join(atoms, " ")+"\n")
	}

	return strings.Join(messages, "")
}
