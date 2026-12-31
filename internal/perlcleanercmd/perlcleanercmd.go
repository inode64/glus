// Package perlcleanercmd implements "glus perl-cleaner".
package perlcleanercmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/perlclean"
)

const command = "glus perl-cleaner"

const usage = `usage: glus perl-cleaner [options] [-- EMERGE_OPTION...]

Builds again what a Perl update leaves behind, as perl-cleaner --all of Gentoo does. It removes the installed
perl-core packages from the world file, as only the Perl virtuals should pull them in, and updates the installed Perl
virtuals. It then builds again from source, with emerge --oneshot, the slots of the packages that installed Perl
modules for another Perl, or programs and libraries that need another libperl. Last, it lists the files that remain
in the directories of other Perls, and removes those that Perl and its tools are known to leave behind. Without
perl in the PATH, there is nothing to clean.

Options:
  -p, --pretend    show what emerge would do, with emerge --pretend, and remove nothing

The options after -- go to emerge. The update of the virtuals and the builds go on with the other packages when one
fails: the options follow their --keep-going, so that --keep-going=n there turns it off. The builds leave out the
options of binary packages, there and in EMERGE_DEFAULT_OPTS: the letters g, G, k and K of the short options,
--getbinpkg, --getbinpkgonly, --usepkg and --usepkgonly.

Exit status: 0 done; 1 a file could not be removed; 2 usage errors; 3 incomplete: the system or Perl could not be
read or the cleanup was interrupted; else the status of the first emerge that failed.
`

// perlInfo tells, a line each, the major and minor version, the archname and the osname of the Perl that runs it,
// as perl-cleaner reads them.
const perlInfo = `use Config; $^V =~ /(\d+\.\d+)/; print "$1\n$Config{archname}\n$Config{osname}\n"`

const (
	// exitFailed tells that a file could not be removed.
	exitFailed = 1
	// defaultsVar holds the options that emerge takes before those of its command line.
	defaultsVar = "EMERGE_DEFAULT_OPTS"
	// perlLines are those that perlInfo writes.
	perlLines = 3
	// binaryLetters are the short options of emerge that install binary packages.
	binaryLetters = "gGkK"
)

// errPerl reports a perl that did not tell what perlInfo asks.
var errPerl = errors.New("perl did not tell its version, archname and osname")

type options struct {
	root string
	// perl is the command that runs perlInfo; program, the emerge that builds.
	perl    []string
	program string
	emerge  []string
	// environ is the environment of emerge, where EMERGE_DEFAULT_OPTS may set its defaults.
	environ []string
	pretend bool
}

// Run runs "glus perl-cleaner" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts.environ = os.Environ()

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := &options{
		root: "", perl: []string{"perl", "-e", perlInfo}, program: "emerge", emerge: nil, environ: nil, pretend: false,
	}

	flags := cli.Flags(command)

	cli.BoolFlag(flags, &opts.pretend, "p", "pretend")

	emerge, err := cli.EmergeArgs(flags, args)
	if err != nil {
		return nil, err
	}

	opts.emerge = emerge

	return opts, nil
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	perl, err := installedPerl(ctx, opts.perl)
	if errors.Is(err, exec.ErrNotFound) {
		return cli.Write(stdout, "Perl is not installed: nothing to clean\n", cli.ExitOK)
	}

	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	plan, err := perlclean.Find(ctx, root, perl)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	defaults, err := defaultOptions(root, opts.environ)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	cleaner := &cleaner{
		Emerge: &cli.Emerge{
			Stdout: stdout, Stderr: stderr, Command: command, Program: opts.program, Env: opts.environ,
			Pretend: opts.pretend,
		},
	}

	// Before the options of the user, so that a --keep-going=n of theirs, which comes later, wins.
	keepGoing := slices.Concat([]string{"--keep-going"}, opts.emerge)

	// perl-cleaner goes on when the deselection or the update of the virtuals fails; glus reports it at the end.
	status := cleaner.Run(ctx, nil, opts.emerge, []string{"--deselect"}, plan.PerlCore)
	status = cmp.Or(status, cleaner.Run(ctx, nil, keepGoing, []string{"--update", "--oneshot"}, plan.Virtuals))

	if len(plan.Rebuild) == 0 {
		status = cmp.Or(status, cli.Write(stdout, "No package needs to be built again\n", cli.ExitOK))
	} else {
		built := cleaner.Run(ctx, []string{defaultsVar + "=" + strings.Join(sourceOnly(defaults), " ")},
			sourceOnly(keepGoing), []string{"--oneshot", "--backtrack=200", "--selective=n"}, plan.Rebuild)
		if built != cli.ExitOK {
			return cmp.Or(status, built)
		}

		// The packages built again took their files out of the directories of the old Perls: what remains is
		// what nothing installed.
		if !opts.pretend {
			plan.Leftovers = perl.Leftovers(root)
		}
	}

	return cmp.Or(status, cleaner.leftovers(ctx, root, plan.Leftovers))
}

// installedPerl runs the command perl to tell of the installed Perl.
func installedPerl(ctx context.Context, perl []string) (perlclean.Perl, error) {
	out, err := exec.CommandContext(ctx, perl[0], perl[1:]...).Output() //nolint:gosec // perl, as PATH finds it.
	if err != nil {
		return perlclean.Perl{}, fmt.Errorf("run perl: %w", err)
	}

	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != perlLines || slices.Contains(lines, "") {
		return perlclean.Perl{}, errPerl
	}

	return perlclean.Perl{Version: lines[0], Archname: lines[1], Osname: lines[2]}, nil
}

// defaultOptions are the options of EMERGE_DEFAULT_OPTS: in environ, where emerge takes them from first, else in
// make.conf.
func defaultOptions(root *fsroot.Root, environ []string) ([]string, error) {
	for _, variable := range slices.Backward(environ) {
		value, found := strings.CutPrefix(variable, defaultsVar+"=")
		if found {
			return strings.Fields(value), nil
		}
	}

	vars, err := config.Vars(root)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", defaultsVar, err)
	}

	return strings.Fields(vars[defaultsVar]), nil
}

// sourceOnly are the options without those that install binary packages, as perl-cleaner leaves them out of
// EMERGE_DEFAULT_OPTS: the letters g, G, k and K of the short options, and the long options of binary packages, with
// the y or n that may follow each.
func sourceOnly(options []string) []string {
	binaryOptions := []string{"--getbinpkg", "--getbinpkgonly", "--usepkg", "--usepkgonly"}
	kept := make([]string, 0, len(options))
	// dropped tells that the option before is left out, and its value with it.
	dropped := false

	for _, option := range options {
		if dropped && (option == "y" || option == "n") {
			dropped = false

			continue
		}

		name, _, _ := strings.Cut(option, "=")
		dropped = slices.Contains(binaryOptions, name)

		if isShort(option) {
			dropped = strings.ContainsAny(option[len(option)-1:], binaryLetters)

			option = strings.Map(func(letter rune) rune {
				if strings.ContainsRune(binaryLetters, letter) {
					return -1
				}

				return letter
			}, option)
			if option == "-" {
				continue
			}
		} else if dropped {
			continue
		}

		kept = append(kept, option)
	}

	return kept
}

// isShort tells a word of short options, as perl-cleaner tells them: a dash, then a letter or a digit.
func isShort(option string) bool {
	if len(option) < len("-x") || option[0] != '-' {
		return false
	}

	letter := option[1]

	return letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z' || letter >= '0' && letter <= '9'
}

// cleaner runs the emerges of the cleaning and removes its leftovers.
type cleaner struct {
	*cli.Emerge
}

// leftovers lists the files that remain of other Perls, and removes those that Perl and its tools leave behind.
func (c *cleaner) leftovers(ctx context.Context, root *fsroot.Root, files []perlclean.Leftover) int {
	if len(files) == 0 {
		return cli.ExitOK
	}

	status := cli.Write(c.Stdout, "Files that remain of other Perls, installed by hand or edited:\n", cli.ExitOK)

	for _, file := range files {
		err := ctx.Err()
		if err != nil {
			return cmp.Or(status, fail(c.Stderr, err, cli.ExitIncomplete))
		}

		line := "  " + cli.Quote(file.Path)

		switch {
		case !file.Known:
		case c.Pretend:
			line += " (known, would be removed)"
		default:
			err = os.Remove(root.Host(file.Path))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			if err != nil {
				status = cmp.Or(status, fail(c.Stderr, err, exitFailed))

				continue
			}

			line += " (known, removed)"
		}

		status = cmp.Or(status, cli.Write(c.Stdout, line+"\n", cli.ExitOK))
	}

	return status
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Fail(stderr, command, err, code)
}
