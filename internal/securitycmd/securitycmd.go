// Package securitycmd implements "glus security".
package securitycmd

import (
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/glsa"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus security"

// injectedFile lists the advisories that glsa-check --inject marked as applied, which are left out.
const injectedFile = "/var/lib/portage/glsa_injected"

const usage = `usage: glus security [options]

Tells the Gentoo Linux Security Advisories, the GLSAs of the main repository, that affect the installed packages,
as glsa-check -t all of Portage does, and the version that fixes each package: the lowest that emerge may install
in its slot, of those the advisory names unaffected. Run after an update, it tells what is still pending. The
advisories that glsa-check --inject marked as applied are left out.

On Debian and Ubuntu, it tells instead the installed packages that a security archive offers upgrades of, such as
trixie-security or noble-security, as apt-get -s dist-upgrade tells them from the package lists that glus sync
updated, without advisory ids. A held package is told too, as glus update does not upgrade it. The archives
without security archives, such as Proxmox VE's, tell no security upgrades.

On Gentoo, when standard output is a terminal, the affected packages show on a full-screen list: Enter tells the
advisory, Space leaves a package out, t shows or hides how long building each upgrade takes, by the emerge log, and e
upgrades the others at once with emerge --oneshot --update --keep-going, which goes on with the others when one fails,
on the running system alone. Elsewhere, and with --no-interactive or --json, it writes them.

Options:
  --root DIR          check the system mounted at DIR instead of /, on Gentoo
  --json              write one JSON object: the advisories that affect the system, with their packages, or the
                      security upgrades
  --no-interactive    write the affected packages, without the full-screen list
  -t, --time          tell how long building each upgrade takes, and all of them, by the emerge log, on Gentoo; the
                      full-screen list opens with it, as t shows it

Each affected package is a line: the advisory, the installed version, the title of the advisory and what fixes
it, or on Debian and Ubuntu, the package, its version and its upgrade; a summary follows on standard error.

Exit status: 0 no advisory affects the system, 1 some advisories affect it, 2 usage or configuration errors,
3 incomplete: the package database, glsa_injected, some advisories or ebuilds could not be read, even when some
advisories affect the system, or apt-get failed. After e on the list, the status of emerge.
`

// errNoAdvisories reports a system whose main repository holds no advisories.
var errNoAdvisories = errors.New("no main repository holds the advisories")

type report struct {
	Advisories []advisoryReport `json:"advisories"`
	Applied    []string         `json:"applied"`
	Problems   []string         `json:"problems"`
	Checked    int              `json:"checked"`
}

type advisoryReport struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Packages []packageReport `json:"packages"`
	// advisory is the advisory itself, which the full-screen list tells.
	advisory glsa.Advisory
}

type packageReport struct {
	Package    string `json:"package"`
	Slot       string `json:"slot"`
	Repository string `json:"repository"`
	// Upgrade is the version that fixes the package, empty when none can be installed.
	Upgrade string `json:"upgrade,omitempty"`
	// Unfixed tells that the advisory names no unaffected version of the package: it is to be removed.
	Unfixed bool `json:"unfixed"`
}

// options are what the command line asks of glus security.
type options struct {
	// console opens the terminal of the full-screen list; without it, the affected packages are written.
	console func() (tui.Console, error)
	root    string
	// program is the emerge that e runs on the list, and elsewhere the --root of another system, which emerge
	// would not upgrade, or empty.
	program   string
	elsewhere string
	asJSON    bool
	times     bool
}

// Run runs "glus security" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := cli.Flags(command)
	root := flags.String("root", "/", "")
	asJSON := flags.Bool("json", false, "")
	noInteractive := flags.Bool("no-interactive", false, "")
	times := flags.Bool("t", false, "")
	flags.BoolVar(times, "time", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err == nil && *asJSON && *times {
		err = historycmd.ErrTimesJSON
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	tree, err := fsroot.New(*root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	if distro.Detect(tree).Family == distro.Debian {
		if *times {
			return cli.Fail(stderr, command, errTimesOnDebian, cli.ExitUsage)
		}

		if cli.Elsewhere(*root) != "" {
			return cli.Fail(stderr, command, errRootOnDebian, cli.ExitUsage)
		}

		return runApt(ctx, tree, *asJSON, stdout, stderr)
	}

	opts := options{
		console: nil, root: *root, program: "emerge", elsewhere: cli.Elsewhere(*root), asJSON: *asJSON, times: *times,
	}

	// The list is the default on a terminal alone, so that a pipe, a script or cron still get the packages written.
	if !*asJSON && !*noInteractive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
	}

	return execute(ctx, opts, stdout, stderr)
}

// execute finds the advisories that affect the system at opts.root, and shows them on the full-screen list when
// opts has a console.
func execute(ctx context.Context, opts options, stdout, stderr io.Writer) int {
	checked, status, err := check(ctx, opts.root)
	if err != nil {
		return cli.Fail(stderr, command, err, status)
	}

	status = cli.CheckStatus(len(checked.Problems) > 0, len(checked.Advisories) > 0)

	switch {
	case opts.asJSON:
		return cli.WriteJSON(stdout, stderr, command, checked, status)
	case opts.console != nil && len(checked.Advisories) > 0 && ctx.Err() == nil:
		return browse(ctx, opts, checked, status, stdout, stderr)
	default:
		return write(opts, checked, status, stdout, stderr)
	}
}

// write writes the affected packages, with how long building each upgrade takes when opts asks for it.
func write(opts options, checked report, status int, stdout, stderr io.Writer) int {
	rows := affectedRows(checked)
	cells := make([]string, len(rows))
	total := ""

	if opts.times && len(rows) > 0 {
		names := make([]string, len(rows))
		builds := make([]string, len(rows))

		for index, row := range rows {
			names[index], builds[index] = row.pkg.Package, row.pkg.Upgrade
		}

		cells, total = historycmd.BuildTimes(opts.root, names, builds)
	}

	messages := summary(checked)

	if total != "" {
		messages += command + ": build time: " + total + "\n"
	}

	return cli.Report(stdout, stderr, describe(rows, cells), messages, status)
}

// load reads the configuration of the system at rootDir, unless its tree is not mounted.
func load(rootDir string) (*fsroot.Root, *config.Config, error) {
	root, err := fstab.OpenPortage(rootDir)
	if err != nil {
		return nil, nil, err
	}

	cfg, err := config.Load(root)
	if err != nil {
		return nil, nil, err
	}

	return root, cfg, nil
}

// check reads the configuration, the installed packages and the advisories, and finds those that affect the system.
func check(ctx context.Context, rootDir string) (report, int, error) {
	checked := report{Advisories: []advisoryReport{}, Applied: []string{}, Problems: []string{}, Checked: 0}

	root, cfg, err := load(rootDir)
	if err != nil {
		return checked, cli.ExitUsage, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		if errors.Is(err, vdb.ErrNoDatabase) {
			return checked, cli.ExitUsage, err
		}

		return checked, cli.ExitIncomplete, err
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return checked, cli.ExitIncomplete, err
	}

	main := cfg.Repos().Get(cfg.Repos().Main)
	if main == nil {
		return checked, cli.ExitUsage, errNoAdvisories
	}

	advisories, errs := glsa.LoadContext(ctx, root, path.Join(main.Location, glsa.Dir))
	for _, err := range errs {
		checked.Problems = append(checked.Problems, err.Error())
	}

	byCP := vdb.ByCP(installed)

	upgrades := upgrader{cfg: cfg, ebuilds: map[string][]repo.Ebuild{}, problems: &checked.Problems}

	applied, err := injected(root)
	if err != nil {
		checked.Problems = append(checked.Problems, err.Error())
	}

	for _, advisory := range advisories {
		checked.Checked++

		matches := matchedPackages(advisory, cfg.Arch, byCP)
		if len(matches) == 0 {
			continue
		}

		if applied[advisory.ID] {
			checked.Applied = append(checked.Applied, advisory.ID)

			continue
		}

		checked.Advisories = append(checked.Advisories, advisoryReport{
			ID: advisory.ID, Title: advisory.Title, Packages: affectedPackages(matches, upgrades), advisory: advisory,
		})
	}

	return checked, cli.ExitOK, nil
}

type affectedMatch struct {
	pkg   vdb.Package
	entry glsa.Package
}

// matchedPackages are the installed packages that an advisory affects on arch.
func matchedPackages(advisory glsa.Advisory, arch string, byCP map[string][]vdb.Package) []affectedMatch {
	var matches []affectedMatch

	for _, entry := range advisory.Packages {
		if !entry.For(arch) {
			continue
		}

		for _, pkg := range byCP[entry.Name] {
			if entry.Affects(pkg.Match()) {
				matches = append(matches, affectedMatch{entry: entry, pkg: pkg})
			}
		}
	}

	return matches
}

// affectedPackages builds the package reports for matches, looking up the lowest upgrade for each.
func affectedPackages(matches []affectedMatch, upgrades upgrader) []packageReport {
	affected := make([]packageReport, 0, len(matches))

	for _, match := range matches {
		affected = append(affected, packageReport{
			Package: match.pkg.CPV.String(), Slot: match.pkg.Slot.String(), Repository: match.pkg.Repo,
			Upgrade: upgrades.lowest(match.entry, match.pkg), Unfixed: len(match.entry.Unaffected) == 0,
		})
	}

	return affected
}

// upgrader finds the versions that fix a package.
type upgrader struct {
	cfg      *config.Config
	ebuilds  map[string][]repo.Ebuild
	problems *[]string
}

// lowest is the lowest version of the slot of pkg, newer than pkg, that emerge may install and that entry names
// unaffected, as glsa-check proposes it; empty for none.
func (u upgrader) lowest(entry glsa.Package, pkg vdb.Package) string {
	ebuilds, read := u.ebuilds[entry.Name]
	if !read {
		var errs []error

		ebuilds, errs = u.cfg.Repos().Ebuilds(entry.Name)
		for _, err := range errs {
			*u.problems = append(*u.problems, err.Error())
		}

		for index := range ebuilds {
			if ebuilds[index].Stale {
				*u.problems = append(*u.problems, ebuilds[index].CPV.String()+"::"+ebuilds[index].Repo.Name+
					": the metadata cache is older than the ebuild")
			}
		}

		u.ebuilds[entry.Name] = ebuilds
	}

	var best *repo.Ebuild

	for index := range ebuilds {
		ebuild := &ebuilds[index]

		fixes := ebuild.Slot.Main == pkg.Slot.Main && ebuild.CPV.Compare(pkg.CPV) > 0 && entry.Fixes(ebuild.Match())
		if fixes && len(u.cfg.EbuildMasks(*ebuild)) == 0 && (best == nil || ebuild.CPV.Compare(best.CPV) < 0) {
			best = ebuild
		}
	}

	if best == nil {
		return ""
	}

	return best.CPV.String()
}

// injected are the advisories that glsa-check --inject marked as applied.
func injected(root *fsroot.Root) (map[string]bool, error) {
	content, err := root.ReadFile(injectedFile)
	if fsroot.Absent(err) {
		return map[string]bool{}, nil
	}

	if err != nil {
		return nil, err
	}

	applied := map[string]bool{}
	for id := range strings.FieldsSeq(string(content)) {
		applied[id] = true
	}

	return applied, nil
}

// describe is a line for each of rows, after its cell.
func describe(rows []affected, cells []string) string {
	lines := make([]string, 0, len(rows))

	for index, row := range rows {
		lines = append(lines, cells[index]+row.advisory.ID+": "+row.pkg.Package+": "+row.advisory.Title+"; "+
			remedy(row.pkg)+"\n")
	}

	return strings.Join(lines, "")
}

// remedy tells what fixes an affected package.
func remedy(pkg packageReport) string {
	switch {
	case pkg.Unfixed:
		return "no version is fixed"
	case pkg.Upgrade == "":
		return "no fixed version of its slot that emerge may install"
	default:
		return "upgrade to " + pkg.Upgrade
	}
}

// affecting tells how many of the advisories checked affect the system.
func affecting(checked report) string {
	verb := " affect the system"
	if len(checked.Advisories) == 1 {
		verb = " affects the system"
	}

	return strconv.Itoa(len(checked.Advisories)) + " of " + cli.Plural(checked.Checked, "advisory", "advisories") + verb
}

// summary tells the problems, how many advisories were checked and how many affect the system.
func summary(checked report) string {
	lines := append(cli.Notes(command, checked.Problems), command+": "+affecting(checked)+"\n")

	if len(checked.Applied) > 0 {
		lines = append(lines, command+": "+cli.Plural(len(checked.Applied), "advisory", "advisories")+
			" marked as applied with glsa-check --inject: "+strings.Join(checked.Applied, ", ")+"\n")
	}

	return strings.Join(lines, "")
}
