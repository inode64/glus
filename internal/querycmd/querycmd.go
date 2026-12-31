// Package querycmd implements "glus query".
package querycmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

const (
	command = "glus query"

	belongsQuestion = "belongs"
	dependsQuestion = "depends"
	filesQuestion   = "files"
	listQuestion    = "list"
	sizeQuestion    = "size"
	usesQuestion    = "uses"
)

const usage = `usage: glus query belongs [options] PATH...
       glus query depends [options] PACKAGE...
       glus query files [options] PACKAGE...
       glus query list [options] [PACKAGE...]
       glus query size [options] [PACKAGE...]
       glus query uses [options] PACKAGE...

Tells what the database of installed packages, /var/db/pkg, records, as equery and the applets of portage-utils
do, without running Portage:

  belongs  the packages that record each PATH, as equery belongs and qfile do
  depends  the installed packages that depend on each PACKAGE, as equery depends does
  files    the paths that each PACKAGE recorded, as equery files and qlist do
  list     installed packages, with their versions, slots and repositories; all packages without PACKAGE
  size     how much each PACKAGE, or every installed package, takes, the largest first, as qsize does
  uses     the USE flags that the ebuild of each PACKAGE declares, and which of them it was built with

PATH is absolute. The links in the directories it goes through are followed, so /bin/sh finds the package that
records /usr/bin/sh on a merged-usr system. PACKAGE is an atom, such as sys-apps/portage, portage,
>=sys-apps/portage-3.0, or a quoted wildcard with optional ::repository restriction.

Options:
  --root DIR    query the system mounted at DIR instead of /
  --json        write one JSON object instead of lines
  --type LIST   for files, list only these kinds of path, separated by commas: dir, obj, sym, dev and fif

belongs writes a line for each package that records a PATH: the package and the path, then between parentheses
the entry of CONTENTS that records it when that entry is not the path itself. depends writes a line for each atom
of the recorded dependencies of a package that names a PACKAGE: the package and the atom, then between parentheses
the variables that hold it, such as RDEPEND, marked "in || ( )" where another package can take its place. files
writes a path per line, with the target of a link after " -> ", and uses a flag per line, after + when it was
enabled and - when not. When several packages match, each line of files and uses starts with the package. size
writes a line for each package: the size of the files it installed, which Portage records when it merges it, the
package and how many files it installed, then the count and the size of them all. list writes one line per
installed version, as category/package-version:slot::repository, omitting unknown slots and repositories.

On Debian and Ubuntu, it reads the database of dpkg, /var/lib/dpkg, as dpkg-query and dpkg -S do. PACKAGE is the
name of a package, with the wildcards of the shell, such as 'linux-image-*', and :ARCH after it, as libc6:i386, and
a package is written as apt names it, name=version. belongs follows the diversions of dpkg-divert; list adds the
state of a package that dpkg left unfinished or removed but for its configuration files; size tells the
Installed-Size that a package records, or the size of the configuration files that a removed one left; depends
reads the names of Depends and Pre-Depends, marking those "among alternatives", and not the virtual packages that
another provides. uses is only for Gentoo.

Exit status: 0 each PATH or PACKAGE was found, 1 some PATH is recorded by no package, some PACKAGE matches no
installed package or, for depends, no installed package depends on it, 2 usage or configuration errors,
3 incomplete: the database could not be read whole.
`

var (
	errNoQuestion       = errors.New("ask belongs, depends, files, list, size or uses")
	errUnknownQuestion  = errors.New("unknown question")
	errNoPath           = errors.New("belongs needs a PATH")
	errNoPackage        = errors.New("needs a PACKAGE")
	errRelative         = errors.New("PATH is not absolute")
	errUnknownKind      = errors.New("unknown kind of path")
	errKindsWithoutFile = errors.New("--type is for files alone")
	errUsesOnDebian     = errors.New("uses is only for Gentoo: dpkg records no USE flags")
)

type options struct {
	// kinds are the kinds of path that files lists, every kind when nil.
	kinds    map[pkgdb.EntryType]bool
	root     string
	question string
	args     []string
	// deps are the atoms of args, but for belongs, on Gentoo; on Debian and Ubuntu, args are names of packages.
	deps   []atom.Dep
	asJSON bool
	debian bool
}

// Run runs "glus query" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return cli.Buffered(stdout, func(out *bufio.Writer) int {
		answer := output{out: out, stderr: stderr, status: cli.ExitOK}
		answer.run(ctx, opts)

		return answer.status
	})
}

// Validate checks a query without opening the installed database. MCP shares the CLI's argument rules.
func Validate(args []string) error {
	_, err := parse(args)

	return err
}

func parse(args []string) (*options, error) {
	opts := options{kinds: nil, root: "/", question: "", args: nil, deps: nil, asJSON: false, debian: false}
	kinds := ""

	flags := cli.Flags(command)
	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.asJSON, "json", false, "")
	flags.StringVar(&kinds, "type", "", "")

	// The question and its arguments may come between options.
	words, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	if len(words) == 0 {
		return nil, errNoQuestion
	}

	opts.question, opts.args = words[0], words[1:]

	// A root that cannot be read is told when the query runs.
	opts.debian = distro.DetectDir(opts.root).Family == distro.Debian

	err = opts.check(kinds)
	if err != nil {
		return nil, err
	}

	return &opts, nil
}

// check validates the question and its arguments, and reads the kinds of path of --type.
func (o *options) check(kinds string) error {
	if kinds != "" && o.question != filesQuestion {
		return errKindsWithoutFile
	}

	switch o.question {
	case belongsQuestion:
		if len(o.args) == 0 {
			return errNoPath
		}

		for _, name := range o.args {
			if !strings.HasPrefix(name, "/") {
				return fmt.Errorf("%w: %s", errRelative, cli.Quote(name))
			}
		}

		return nil
	case dependsQuestion, filesQuestion, listQuestion, sizeQuestion, usesQuestion:
		return o.checkPackages(kinds)
	default:
		return fmt.Errorf("%w %s: %w", errUnknownQuestion, cli.Quote(o.question), errNoQuestion)
	}
}

// checkPackages validates the arguments of a question about packages: atoms on Gentoo, names on Debian and
// Ubuntu, which dpkg.Select reads.
func (o *options) checkPackages(kinds string) error {
	if len(o.args) == 0 && o.question != sizeQuestion && o.question != listQuestion {
		return fmt.Errorf("%s %w", o.question, errNoPackage)
	}

	if o.debian && o.question == usesQuestion {
		return errUsesOnDebian
	}

	var err error

	if o.debian {
		err = dpkg.CheckPatterns(o.args)
	} else {
		o.deps, err = cli.ParseAtoms(o.args)
	}

	if err != nil {
		return err
	}

	o.kinds, err = parseKinds(kinds)

	return err
}

// parseKinds reads a list of the keywords of CONTENTS entries, such as "obj,sym"; an empty list is every kind.
func parseKinds(list string) (map[pkgdb.EntryType]bool, error) {
	if list == "" {
		return nil, nil //nolint:nilnil // No list selects no kind out.
	}

	kinds := make(map[pkgdb.EntryType]bool)

	for name := range strings.SplitSeq(list, ",") {
		found := false

		for kind := pkgdb.Dir; kind <= pkgdb.Fif; kind++ {
			if kind.String() == name {
				kinds[kind], found = true, true
			}
		}

		if !found {
			return nil, fmt.Errorf("%w: %s", errUnknownKind, cli.Quote(name))
		}
	}

	return kinds, nil
}

// output writes the answer, and keeps its exit status: the worst of what each argument found, ExitIncomplete
// once a write fails.
type output struct {
	out    *bufio.Writer
	stderr io.Writer
	status int
}

func (o *output) run(ctx context.Context, opts *options) {
	root, err := fsroot.New(opts.root)
	if err != nil {
		o.problem(err.Error(), cli.ExitUsage)

		return
	}

	if opts.debian {
		o.runDpkg(ctx, root, opts)

		return
	}

	database, err := vdb.Open(root)
	if err != nil {
		status := cli.ExitIncomplete
		if errors.Is(err, vdb.ErrNoDatabase) {
			status = cli.ExitUsage
		}

		o.problem(err.Error(), status)

		return
	}

	if opts.question == belongsQuestion {
		o.belongs(ctx, root, database.Source(), opts)

		return
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		o.problem(err.Error(), cli.ExitIncomplete)

		return
	}

	chosen, unmatched := cli.Select(installed, opts.deps)
	for _, index := range unmatched {
		o.problem(cli.ErrNoMatch.Error()+" "+opts.args[index], cli.ExitFound)
	}

	if len(opts.deps) == 0 {
		chosen = installed
	}

	switch opts.question {
	case listQuestion:
		o.list(chosen, opts.asJSON)
	case sizeQuestion:
		o.sizes(ctx, root, database, chosen, opts.asJSON)
	case dependsQuestion:
		o.depends(ctx, database, installed, chosen, opts, unmatched)
	case usesQuestion:
		o.uses(ctx, database, chosen, opts.asJSON)
	default:
		o.files(ctx, database.Source(), pkgdb.Neutral(chosen), opts)
	}
}

func (o *output) line(text string) {
	_, err := o.out.WriteString(text + "\n")
	if err != nil {
		o.raise(cli.ExitIncomplete)
	}
}

func (o *output) json(value any) {
	o.raise(cli.WriteJSON(o.out, o.stderr, command, value, cli.ExitOK))
}

// unread tells the lines of the CONTENTS of name, a package, that are damaged.
func (o *output) unread(name string, lines int) {
	o.problem(name+": "+cli.Plural(lines, "line", "lines")+" of CONTENTS could not be read", cli.ExitIncomplete)
}

// problem tells on stderr what kept an argument from an answer.
func (o *output) problem(text string, status int) {
	o.raise(status)

	_, err := io.WriteString(o.stderr, command+": "+text+"\n")
	if err != nil {
		o.raise(cli.ExitIncomplete)
	}
}

func (o *output) raise(status int) {
	o.status = max(o.status, status)
}

// prefix starts each line of files and uses with the package when several packages match.
func prefix(id string, several bool) string {
	if several {
		return id + ": "
	}

	return ""
}

// packageReport identifies a package in the JSON answers.
type packageReport struct {
	Package    string `json:"package"`
	Slot       string `json:"slot"`
	Repository string `json:"repository"`
}

func reportPackage(pkg pkgdb.Package) packageReport {
	return packageReport{Package: pkg.ID, Slot: pkg.Slot, Repository: pkg.Repo}
}

// entryReport is a CONTENTS entry in the JSON answers.
type entryReport struct {
	Type   string `json:"type"`
	Path   string `json:"path"`
	Target string `json:"target,omitempty"`
	MD5    string `json:"md5,omitempty"`
	MTime  int64  `json:"mtime,omitempty"`
}

func reportEntry(entry pkgdb.Entry) entryReport {
	return entryReport{
		Type: entry.Type.String(), Path: entry.Path, Target: entry.Target, MD5: entry.MD5, MTime: entry.MTime,
	}
}
