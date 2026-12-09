// Package lostfilescmd implements "glus lostfiles".
package lostfilescmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/rules"
)

const command = "glus lostfiles"

const usage = `usage: glus lostfiles [options] [PATH...]

Lists the files below PATH, by default ` + "/bin /etc /lib /lib32 /lib64 /opt /sbin /usr /var" + `
and what else / holds itself, that no installed package records and no rule expects. Nothing is deleted
but from --interactive, after a "y" unless --confirm-delete=false or the settings file turns the question
off.

Scope and rules:
  --root DIR             scan the system mounted at DIR instead of /
  --init NAME            the init system that boots it: auto (detected), openrc or systemd; by default the
                         one that the settings file names, else auto
  --config-dir DIR       also read the rule files below DIR within the tree, which add to the shipped ones
                         (default lostfiles.rules beside the settings file)
  --no-default-rules     leave out the rules shipped with glus and those of the directories that the tree's
                         Portage configuration and glus.yml name
  -e PATTERN             also accept the paths PATTERN matches (repeatable)
  -E, --excludeconfig FILE
                         also read the rule file FILE (repeatable)

Policy:
  --strict               report links to recorded paths, state directories, keep directories, kernels and
                         tmpfiles.d entries too
  --no-statedirs         report what the state directories of single packages under /var hold
  --no-keepdirs          report what directories kept with a .keep_ file hold
  --no-kernels           report the modules and build trees of the kernels the system can boot
  --no-tmpfiles          report what the tmpfiles.d entries of installed packages create, and under systemd
                         the directories that their service units ask for
  --accept-open          take the files that services of installed packages hold open for writing as
                         recorded, like tmpfiles.d entries (needs root and --root /); by default as
                         the settings file says, and --accept-open=false turns it off
  --cross-mounts         enter mounts of local disk file systems below the scanned paths
  --expand               list what lost directories hold instead of the directories alone
  --force                scan while a package merge is in progress
  --in-use               tell which lost paths running processes hold open (needs root and --root /)

Output:
  -i, --interactive      list the lost paths on the terminal to browse them, delete one (d, after a "y") or
                         exclude it or its directory in the settings file (x, X), with permissions,
                         owner, size, date and age; n, s, t and o sort it by path, size, date or owner, and
                         the same key again reverses the order; Enter edits a text file, c turns the question
                         before a deletion on or off, Shift with a move selects paths for d to delete them all,
                         and ? lists every key
  --confirm-delete       with --interactive, ask for a "y" before each deletion; by default as
                         the settings file says, else it asks, and --confirm-delete=false
                         deletes at once
  -l, --long, --verbose  show type, mode, size, date and hints
  --human                print sizes as 4.0K, 1.2M (with --long)
  --age                  print ages instead of dates (with --long)
  --json                 write JSON Lines: header, entries, summary
  -0                     end each path with a NUL byte instead of a newline
  --dir-sizes            summarize what each lost directory holds
  --report-pruned        also report what rules and database facts cover
  --summary              print a summary on standard error
  --heartbeat DURATION   with --json, write a heartbeat line at this interval

Tools:
  --explain PATH         tell why PATH is reported or not
  --list-rules           list the rules and whether they apply here
  --check-rules          check the syntax of the rules
  --rules-test FILE      tell which rule covers each path listed in FILE
  --installed FILE       with --rules-test, the installed packages (category/name per line, or
                         category/name-version for the rules with version macros) instead of this
                         system's; with --init auto, the init system is then unknown

The settings file, /etc/portage/lostfiles.yml within the tree, or /etc/glus/lostfiles.yml on Debian and Ubuntu,
when it exists, sets the init system ("init: openrc"), turns --accept-open on for scans of the running system
("accept_open: true"), deletes at once in --interactive ("confirm_delete: false") and lists more patterns to
accept ("exclude:", then one "- PATTERN" per line); --init, --accept-open and --confirm-delete override it.

Exit status: 0 nothing lost, 1 lost paths found, 2 usage or rule errors, 3 incomplete scan.
`

// The options that the settings' accept_open and confirm_delete stand for.
const (
	acceptOpenFlag    = "accept-open"
	confirmDeleteFlag = "confirm-delete"
)

// The values of --init and of the settings' init.
const (
	autoInit    = "auto"
	openrcInit  = "openrc"
	systemdInit = "systemd"
)

var errUsage = errors.New("invalid usage")

type options struct {
	root      string
	mountInfo string
	configDir string
	explain   string
	rulesTest string
	installed string
	init      string
	// console opens the terminal of --interactive.
	console     func() (tui.Console, error)
	patterns    []string
	files       []string
	paths       []string
	settings    settings
	heartbeat   time.Duration
	noDefaults  bool
	strict      bool
	noStateDirs bool
	noKeepDirs  bool
	noKernels   bool
	noTmpfiles  bool
	crossMounts bool
	expand      bool
	force       bool
	inUse       bool
	acceptOpen  bool
	// acceptOpenGiven tells that the command line sets acceptOpen, so that the settings do not.
	acceptOpenGiven bool
	confirmDelete   bool
	// confirmDeleteGiven tells that the command line sets confirmDelete, so that the settings do not.
	confirmDeleteGiven bool
	long               bool
	human              bool
	age                bool
	json               bool
	interactive        bool
	null               bool
	dirSizes           bool
	reportPruned       bool
	summary            bool
	listRules          bool
	checkRules         bool
}

// Run runs "glus lostfiles" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr, "")
}

// run takes the mount table to read, so tests can describe the mounts of a fixture tree.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, mountInfo string) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	opts.mountInfo = mountInfo
	opts.console = func() (tui.Console, error) {
		term, openErr := tui.Open()
		if openErr != nil {
			return nil, openErr
		}

		return term, nil
	}

	return cli.Buffered(stdout, func(out *bufio.Writer) int { return dispatch(ctx, opts, out, stderr) })
}

func dispatch(ctx context.Context, opts *options, out *bufio.Writer, stderr io.Writer) int {
	if opts.checkRules || (opts.rulesTest != "" && opts.installed != "") {
		return runOffline(opts, out, stderr)
	}

	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	files, err := loadRules(root, opts)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	scanner, err := lostfiles.New(ctx, config(root, files, opts))
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	switch {
	case opts.explain != "":
		return explain(ctx, scanner, opts.explain, out, stderr)
	case opts.listRules:
		return listRules(scanner.Rules(), out)
	case opts.rulesTest != "":
		return rulesTest(scanner.Rules(), opts.rulesTest, out, stderr)
	case opts.interactive:
		return browse(ctx, scanner, root, opts, stderr, systemActions{scanner: scanner, root: root})
	default:
		return scan(ctx, scanner, opts, out, stderr)
	}
}

// runOffline runs the tools that need no package database.
func runOffline(opts *options, out *bufio.Writer, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	files, err := loadRules(nil, opts)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	if opts.checkRules {
		return cli.Write(out, fmt.Sprintf("%d rule files are valid\n", len(files)), cli.ExitOK)
	}

	installed, err := readLines(opts.installed)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	isInstalled, versions := installedList(installed)
	set := rules.Compile(files, rules.Env{
		Installed: isInstalled, RealDir: nil, Versions: versions, OS: distro.Detect(root).Matches,
		Init: opts.initSystem(),
	})

	return rulesTest(set, opts.rulesTest, out, stderr)
}

func parse(args []string) (*options, error) {
	var opts options

	flags := cli.Flags(command)

	defineFlags(flags, &opts)

	// Paths may come between options; everything after "--" is a path.
	paths, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	opts.paths = paths

	flags.Visit(func(given *flag.Flag) {
		switch given.Name {
		case acceptOpenFlag:
			opts.acceptOpenGiven = true
		case confirmDeleteFlag:
			opts.confirmDeleteGiven = true
		}
	})

	return &opts, validate(&opts)
}

func defineFlags(flags *flag.FlagSet, opts *options) {
	flags.StringVar(&opts.root, "root", "/", "")
	flags.StringVar(&opts.configDir, "config-dir", "", "")
	flags.BoolVar(&opts.noDefaults, "no-default-rules", false, "")
	flags.Func("e", "", appendTo(&opts.patterns))
	flags.Func("E", "", appendTo(&opts.files))
	flags.Func("excludeconfig", "", appendTo(&opts.files))
	flags.BoolVar(&opts.strict, "strict", false, "")
	flags.BoolVar(&opts.noStateDirs, "no-statedirs", false, "")
	flags.BoolVar(&opts.noKeepDirs, "no-keepdirs", false, "")
	flags.BoolVar(&opts.noKernels, "no-kernels", false, "")
	flags.BoolVar(&opts.noTmpfiles, "no-tmpfiles", false, "")
	flags.BoolVar(&opts.crossMounts, "cross-mounts", false, "")
	flags.BoolVar(&opts.expand, "expand", false, "")
	flags.BoolVar(&opts.force, "force", false, "")
	flags.BoolVar(&opts.inUse, "in-use", false, "")
	flags.BoolVar(&opts.acceptOpen, acceptOpenFlag, false, "")
	flags.BoolVar(&opts.confirmDelete, confirmDeleteFlag, true, "")

	for _, name := range []string{"l", "long", "verbose"} {
		flags.BoolVar(&opts.long, name, false, "")
	}

	flags.BoolVar(&opts.human, "human", false, "")
	flags.BoolVar(&opts.age, "age", false, "")
	flags.BoolVar(&opts.json, "json", false, "")

	for _, name := range []string{"i", "interactive"} {
		flags.BoolVar(&opts.interactive, name, false, "")
	}

	flags.BoolVar(&opts.null, "0", false, "")
	flags.BoolVar(&opts.dirSizes, "dir-sizes", false, "")
	flags.BoolVar(&opts.reportPruned, "report-pruned", false, "")
	flags.BoolVar(&opts.summary, "summary", false, "")
	flags.DurationVar(&opts.heartbeat, "heartbeat", 0, "")
	flags.StringVar(&opts.explain, "explain", "", "")
	flags.BoolVar(&opts.listRules, "list-rules", false, "")
	flags.BoolVar(&opts.checkRules, "check-rules", false, "")
	flags.StringVar(&opts.rulesTest, "rules-test", "", "")
	flags.StringVar(&opts.installed, "installed", "", "")
	// Empty until given, so that the settings file supplies it.
	flags.StringVar(&opts.init, "init", "", "")
}

func validate(opts *options) error {
	formats := count(opts.long, opts.json, opts.null, opts.interactive)
	tools := count(opts.explain != "", opts.listRules, opts.checkRules, opts.rulesTest != "")
	processes := processOption(opts)
	lacking := lackingCompanion(opts)

	switch {
	case formats > 1:
		return fmt.Errorf("%w: --long, --json, -0 and --interactive exclude each other", errUsage)
	case tools > 1:
		return fmt.Errorf("%w: --explain, --list-rules, --check-rules and --rules-test exclude each other", errUsage)
	case tools > 0 && (len(opts.paths) > 0 || opts.interactive):
		return fmt.Errorf("%w: paths and --interactive are for scans only", errUsage)
	case opts.heartbeat < 0 || (opts.heartbeat > 0 && !opts.json):
		return fmt.Errorf("%w: --heartbeat needs --json and a positive interval", errUsage)
	case opts.init != "" && !isInitSystem(opts.init):
		return fmt.Errorf("%w: --init takes auto, openrc or systemd", errUsage)
	case lacking != "":
		return fmt.Errorf("%w: %s", errUsage, lacking)
	case processes != "" && fsroot.Clean(opts.root) != "/":
		return fmt.Errorf("%w: %s reads the processes of the running system, so it needs --root /", errUsage,
			processes)
	}

	return nil
}

// lackingCompanion tells which option given lacks the one it goes with, or is empty.
func lackingCompanion(opts *options) string {
	switch {
	case opts.installed != "" && opts.rulesTest == "":
		return "--installed goes with --rules-test"
	case opts.confirmDeleteGiven && !opts.interactive:
		return "--confirm-delete goes with --interactive"
	default:
		return ""
	}
}

// processOption names an option given that reads the processes of the running system, or is empty.
func processOption(opts *options) string {
	switch {
	case opts.inUse:
		return "--in-use"
	case opts.acceptOpen:
		return "--accept-open"
	default:
		return ""
	}
}

func isInitSystem(name string) bool {
	return name == autoInit || name == openrcInit || name == systemdInit
}

// acceptsOpen tells whether the scan takes what services hold open as recorded: as --accept-open says, else as the
// settings do when it scans the running system, which they describe; another tree's system is not running here.
func (o *options) acceptsOpen() bool {
	if o.acceptOpenGiven {
		return o.acceptOpen
	}

	return o.settings.acceptOpen && fsroot.Clean(o.root) == "/"
}

// confirmsDeletion tells whether --interactive asks for a "y" before a deletion: as --confirm-delete says, else
// unless the settings turn the question off.
func (o *options) confirmsDeletion() bool {
	if o.confirmDeleteGiven {
		return o.confirmDelete
	}

	return !o.settings.deleteAtOnce
}

// initSystem is the init system that --init or else the settings name, or empty to detect it.
func (o *options) initSystem() string {
	name := cmp.Or(o.init, o.settings.init)
	if name == autoInit {
		return ""
	}

	return name
}

func count(set ...bool) int {
	total := 0

	for _, isSet := range set {
		if isSet {
			total++
		}
	}

	return total
}

func appendTo(list *[]string) func(string) error {
	return func(value string) error {
		*list = append(*list, value)

		return nil
	}
}

// loadRules reads the settings and the rules of the tree at --root; root is nil for the tools that read no package
// database, which leave out the directories of the tree's Portage configuration too, as Debian and Ubuntu do. The
// settings' exclusions load last.
func loadRules(root *fsroot.Root, opts *options) ([]*rules.File, error) {
	withPortage := root != nil && !opts.noDefaults

	if root == nil {
		empty, err := fsroot.New(opts.root)
		if err != nil {
			return nil, err
		}

		root = empty
	}

	var err error

	opts.settings, err = readSettings(root)
	if err != nil {
		return nil, err
	}

	files, err := rules.Load(root, rules.LoadOptions{
		Defaults:   nil,
		ConfigDir:  opts.configDir,
		Files:      opts.files,
		Patterns:   opts.patterns,
		NoDefaults: opts.noDefaults,
	})
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}

	if withPortage {
		files, err = appendConfigured(files, root)
		if err != nil {
			return nil, err
		}
	}

	if excludes := opts.settings.rules(); excludes != nil {
		files = append(files, excludes)
	}

	return files, nil
}

// appendConfigured appends to files the rules of the directories that the configuration of the tree at root names:
// those of glus, and on Gentoo, those of Portage and genkernel.
func appendConfigured(files []*rules.File, root *fsroot.Root) ([]*rules.File, error) {
	glus, err := glusRules(root)
	if err != nil {
		return nil, err
	}

	if distro.Detect(root).Family == distro.Debian {
		return append(files, glus...), nil
	}

	portage, err := portageRules(root)
	if err != nil {
		return nil, err
	}

	genkernel, err := genkernelRules(root)
	if err != nil {
		return nil, err
	}

	return append(append(append(files, portage...), glus...), genkernel...), nil
}

func config(root *fsroot.Root, files []*rules.File, opts *options) lostfiles.Config {
	return lostfiles.Config{
		Root:         root,
		MountInfo:    opts.mountInfo,
		Rules:        files,
		Init:         opts.initSystem(),
		Strict:       opts.strict,
		NoStateDirs:  opts.noStateDirs,
		NoKeepDirs:   opts.noKeepDirs,
		NoKernels:    opts.noKernels,
		NoTmpfiles:   opts.noTmpfiles,
		CrossMounts:  opts.crossMounts,
		Expand:       opts.expand,
		DirSizes:     opts.dirSizes || opts.interactive,
		ReportPruned: opts.reportPruned,
		Force:        opts.force,
		InUse:        opts.inUse,
		AcceptOpen:   opts.acceptsOpen(),
	}
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}
