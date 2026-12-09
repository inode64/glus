// Package qcheckcmd implements "glus qcheck".
package qcheckcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"runtime"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus qcheck"

// errNoMatch reports an atom that matches no installed package.
var errNoMatch = errors.New("no installed package matches")

const usage = `usage: glus qcheck [options] [PACKAGE...]

Checks that the files of the installed packages are as the package manager recorded them: Portage in CONTENTS,
as qcheck of portage-utils does, or dpkg in its md5sums files, as dpkg --verify does. Each path must exist with
the recorded kind, each file must keep its MD5 checksum and, on Gentoo, its modification time, and each symbolic
link its target; neither records sizes or permissions to compare, and dpkg records no times. The configuration
files are left out, as they are there to be edited: on Gentoo, the paths below CONFIG_PROTECT, but for those below
CONFIG_PROTECT_MASK, and on Debian and Ubuntu, the conffiles of the packages. So are the paths that the filters
of dpkg kept from being installed, and the changed files that the rules of glus lostfiles expect the system to
write, such as the module caches that packages build again after an update.

PACKAGE is, on Gentoo, an atom, such as sys-apps/portage, portage or >=sys-apps/portage-3.0, and on Debian and
Ubuntu, a package name, which may hold the wildcards of the shell and end in :ARCH, such as libc6:i386 or
'linux-image-*'. Without one, every installed package is checked.

Options:
  --root DIR       check the system mounted at DIR instead of /
  --protected      also check the configuration files
  --no-checksum    compare no checksums, which reads no files
  --no-mtime       compare no modification times
  --no-rules       also report the changed files that the rules of glus lostfiles expect

Each path that differs is a line with its package and what differs; a summary follows on standard error.

Exit status: 0 every path is as recorded, 1 some paths differ, 2 usage or configuration errors, 3 incomplete: a
package or a file could not be read.
`

type options struct {
	root       string
	packages   []string
	protected  bool
	noChecksum bool
	noMTime    bool
	noRules    bool
}

// Run runs "glus qcheck" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return cli.Buffered(stdout, func(out *bufio.Writer) int { return run(ctx, opts, out, stderr) })
}

func parse(args []string) (*options, error) {
	opts := options{root: "/", packages: nil, protected: false, noChecksum: false, noMTime: false, noRules: false}

	flags := cli.Flags(command)

	flags.StringVar(&opts.root, "root", "/", "")
	flags.BoolVar(&opts.protected, "protected", false, "")
	flags.BoolVar(&opts.noChecksum, "no-checksum", false, "")
	flags.BoolVar(&opts.noMTime, "no-mtime", false, "")
	flags.BoolVar(&opts.noRules, "no-rules", false, "")

	// Packages may come between options.
	packages, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	opts.packages = packages

	return &opts, nil
}

func run(ctx context.Context, opts *options, out *bufio.Writer, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	open := openPortage
	if distro.Detect(root).Family == distro.Debian {
		open = openDpkg
	}

	opened, status, err := open(ctx, root, opts)
	if err != nil {
		return fail(stderr, err, status)
	}

	check := checker{
		verifier: pkgdb.NewVerifier(opened.source), expected: nil,
		opts: pkgdb.VerifyOptions{
			Skip: opened.skip, NoChecksum: opts.noChecksum, NoMTime: opts.noMTime || opened.noMTime,
		},
	}

	if !opts.noRules {
		check.expected, err = expectations(root, opened.installed)
		if err != nil {
			return fail(stderr, err, cli.ExitUsage)
		}
	}

	report := newReporter(out, stderr, len(opened.chosen), opened.leftOut)
	verify(ctx, opened.chosen, func(pkg pkgdb.Package) result { return check.check(ctx, pkg) }, report.add)

	return report.finish()
}

// database is the package database of the tree, and what qcheck checks of it.
type database struct {
	source pkgdb.Source
	// skip tells the entries that are left unchecked, which leftOut describes for the summary.
	skip    func(pkgdb.Entry) bool
	leftOut string
	// installed are the installed packages, and chosen those to check.
	installed, chosen []pkgdb.Package
	// noMTime is set where the database records no modification times.
	noMTime bool
}

// openPortage opens the database of Portage. Without a database, the failure's status comes with it.
func openPortage(ctx context.Context, root *fsroot.Root, opts *options) (database, int, error) {
	var none database

	portage, err := vdb.Open(root)
	if err != nil {
		return none, cli.ExitUsage, err
	}

	var skip func(pkgdb.Entry) bool

	if !opts.protected {
		skip, err = protection(root)
		if err != nil {
			return none, cli.ExitUsage, err
		}
	}

	installed, err := portage.Packages(ctx)
	if err != nil {
		return none, cli.ExitIncomplete, err
	}

	chosen, err := choose(installed, opts.packages)
	if err != nil {
		return none, cli.ExitUsage, err
	}

	return database{
		source: portage.Source(), skip: skip, leftOut: "below CONFIG_PROTECT", installed: neutral(installed),
		chosen: neutral(chosen), noMTime: false,
	}, cli.ExitOK, nil
}

// openDpkg opens the database of dpkg, which records checksums and no times. Without a database, the failure's
// status comes with it.
func openDpkg(ctx context.Context, root *fsroot.Root, opts *options) (database, int, error) {
	var none database

	status, err := dpkg.Open(root)
	if err != nil {
		return none, cli.ExitUsage, err
	}

	excluded, err := dpkg.Excluded(root)
	if err != nil {
		return none, cli.ExitUsage, err
	}

	records, err := status.Packages(ctx)
	if err != nil {
		return none, cli.ExitIncomplete, err
	}

	source := status.Source()

	installed, err := source.Packages(ctx)
	if err != nil {
		return none, cli.ExitIncomplete, err
	}

	chosen, err := chooseDpkg(records, opts.packages)
	if err != nil {
		return none, cli.ExitUsage, err
	}

	conffiles := map[string]bool{}

	for _, record := range records {
		for _, conffile := range record.Conffiles {
			conffiles[conffile.Path] = !opts.protected
		}
	}

	// What the filters kept out was never installed, and is not there to check.
	skip := func(entry pkgdb.Entry) bool { return conffiles[entry.Path] || excluded(entry.Path) }

	return database{
		source: source, skip: skip, leftOut: "of configuration files or filtered out by dpkg",
		installed: installed, chosen: chosen, noMTime: true,
	}, cli.ExitOK, nil
}

// neutral are the packages of Portage as pkgdb names them.
func neutral(packages []vdb.Package) []pkgdb.Package {
	names := make([]pkgdb.Package, len(packages))
	for index, pkg := range packages {
		names[index] = pkg.Neutral()
	}

	return names
}

// expectations tells the paths that the rules of glus lostfiles expect the system to write, for the installed
// packages: those rules hold the files that programs write after their packages install them.
func expectations(root *fsroot.Root, installed []pkgdb.Package) (func(string) bool, error) {
	files, err := rules.Load(root, rules.LoadOptions{
		Defaults: nil, ConfigDir: "", Files: nil, Patterns: nil, NoDefaults: false,
	})
	if err != nil {
		return nil, fmt.Errorf("read the rules of glus lostfiles: %w", err)
	}

	versions := lostfiles.InstalledVersions(installed)
	isInstalled := func(name string) bool { return len(versions(name)) > 0 }
	set := rules.Compile(files, rules.Env{
		Installed: isInstalled, RealDir: root.RealDir, Versions: versions,
		Init: lostfiles.DetectInit(root, isInstalled),
	})

	return func(name string) bool {
		_, _, matched := set.Explain(pkgdb.Canonical(root, name), false)

		return matched
	}, nil
}

// protection tells the paths that Portage protects, which are left unchecked.
func protection(root *fsroot.Root) (func(pkgdb.Entry) bool, error) {
	cfg, err := config.Load(root)
	if err != nil {
		return nil, fmt.Errorf("read CONFIG_PROTECT: %w", err)
	}

	protect, mask := cfg.ConfigProtect(), cfg.ConfigProtectMask()

	return func(entry pkgdb.Entry) bool { return config.Protected(entry.Path, protect, mask) }, nil
}

// choose returns the installed packages of Portage that the atoms match, every one without atoms. A name without a
// category matches the packages of that name in any category, as qcheck takes it.
func choose(installed []vdb.Package, args []string) ([]vdb.Package, error) {
	if len(args) == 0 {
		return installed, nil
	}

	deps, err := cli.ParseAtoms(args)
	if err != nil {
		return nil, err
	}

	chosen, unmatched := cli.Select(installed, deps)
	if len(unmatched) > 0 {
		return nil, fmt.Errorf("%w %s", errNoMatch, args[unmatched[0]])
	}

	return chosen, nil
}

// chooseDpkg returns the installed packages of dpkg that the names match, every one without names. A name may hold
// the wildcards of the shell, and end in ":" and the architecture of the packages it chooses.
func chooseDpkg(records []dpkg.Package, args []string) ([]pkgdb.Package, error) {
	picked := make([]bool, len(records))

	for _, arg := range args {
		err := pick(records, arg, picked)
		if err != nil {
			return nil, err
		}
	}

	var chosen []pkgdb.Package

	for index, record := range records {
		if picked[index] || len(args) == 0 && record.Present() {
			chosen = append(chosen, record.Neutral())
		}
	}

	return chosen, nil
}

// pick marks in picked the installed packages of dpkg that the name arg matches.
func pick(records []dpkg.Package, arg string, picked []bool) error {
	pattern, architecture, _ := strings.Cut(arg, ":")
	matched := false

	for index, record := range records {
		found, err := path.Match(pattern, record.Name)
		if err != nil {
			return fmt.Errorf("%s: %w", arg, err)
		}

		if found && record.Present() && (architecture == "" || architecture == record.Architecture) {
			picked[index], matched = true, true
		}
	}

	if !matched {
		return fmt.Errorf("%w %s", errNoMatch, arg)
	}

	return nil
}

type result struct {
	err      error
	pkg      pkgdb.Package
	verified pkgdb.Verified
	// expected counts the changed files that rules expect, which verified no longer holds.
	expected int
}

// checker verifies a package, and leaves out the changes that rules expect when expected is not nil.
type checker struct {
	verifier *pkgdb.Verifier
	expected func(string) bool
	opts     pkgdb.VerifyOptions
}

func (c checker) check(ctx context.Context, pkg pkgdb.Package) result {
	verified, err := c.verifier.Verify(ctx, pkg, c.opts)
	checked := result{err: err, pkg: pkg, verified: verified, expected: 0}

	if c.expected == nil {
		return checked
	}

	kept := verified.Differences[:0]

	for _, difference := range verified.Differences {
		changed := difference.Change == pkgdb.Checksum || difference.Change == pkgdb.MTime
		if changed && c.expected(difference.Entry.Path) {
			checked.expected++

			continue
		}

		kept = append(kept, difference)
	}

	checked.verified.Differences = kept

	return checked
}

// verify checks the packages in parallel, as reading their files waits on the disk more than on the processor,
// and hands each result to report in the order of the packages.
func verify(ctx context.Context, packages []pkgdb.Package, check func(pkgdb.Package) result, report func(result)) {
	results := make([]chan result, len(packages))
	for index := range results {
		results[index] = make(chan result, 1)
	}

	// Every package gets the result that the loop below waits for, even once ctx ends.
	checked := make(chan struct{})

	go func() {
		parallel.Each(context.WithoutCancel(ctx), runtime.GOMAXPROCS(0), len(packages), func(index int) {
			results[index] <- check(packages[index])
		})
		close(checked)
	}()

	for _, done := range results {
		report(<-done)
	}

	<-checked
}

func fail(stderr io.Writer, err error, code int) int {
	return cli.Fail(stderr, command, err, code)
}
