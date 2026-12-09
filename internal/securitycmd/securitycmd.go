// Package securitycmd implements "glus security".
package securitycmd

import (
	"context"
	"errors"
	"io"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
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

Options:
  --root DIR    check the system mounted at DIR instead of /, on Gentoo
  --json        write one JSON object: the advisories that affect the system, with their packages, or the
                security upgrades

Each affected package is a line: the advisory, the installed version, the title of the advisory and what fixes
it, or on Debian and Ubuntu, the package, its version and its upgrade; a summary follows on standard error.

Exit status: 0 no advisory affects the system, 1 some advisories affect it, 2 usage or configuration errors,
3 incomplete: some advisories or ebuilds could not be read, even when some advisories affect the system, or
apt-get failed.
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

// Run runs "glus security" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := cli.Flags(command)
	root := flags.String("root", "/", "")
	asJSON := flags.Bool("json", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	tree, err := fsroot.New(*root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	if distro.Detect(tree).Family == distro.Debian {
		if filepath.Clean(*root) != "/" {
			return cli.Fail(stderr, command, errRootOnDebian, cli.ExitUsage)
		}

		return runApt(ctx, tree, *asJSON, stdout, stderr)
	}

	checked, err := check(ctx, *root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	status := cli.CheckStatus(len(checked.Problems) > 0, len(checked.Advisories) > 0)

	if *asJSON {
		return cli.WriteJSON(stdout, stderr, command, checked, status)
	}

	return cli.Report(stdout, stderr, describe(checked), summary(checked), status)
}

// load reads the configuration of the system at rootDir, unless its tree is not mounted.
func load(rootDir string) (*fsroot.Root, *config.Config, error) {
	root, err := fsroot.New(rootDir)
	if err != nil {
		return nil, nil, err
	}

	err = fstab.Check(root, fstab.MountInfo, config.Dirs(root)...)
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
func check(ctx context.Context, rootDir string) (report, error) {
	checked := report{Advisories: []advisoryReport{}, Applied: []string{}, Problems: []string{}, Checked: 0}

	root, cfg, err := load(rootDir)
	if err != nil {
		return checked, err
	}

	database, err := vdb.Open(root)
	if err != nil {
		return checked, err
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return checked, err
	}

	main := cfg.Repos().Get(cfg.Repos().Main)
	if main == nil {
		return checked, errNoAdvisories
	}

	advisories, errs := glsa.Load(root, path.Join(main.Location, glsa.Dir))
	for _, err := range errs {
		checked.Problems = append(checked.Problems, err.Error())
	}

	byCP := vdb.ByCP(installed)

	upgrades := upgrader{cfg: cfg, ebuilds: map[string][]repo.Ebuild{}, problems: &checked.Problems}
	applied := injected(root)

	for _, advisory := range advisories {
		checked.Checked++

		affected := affectedPackages(advisory, cfg.Arch, byCP, upgrades)
		if len(affected) == 0 {
			continue
		}

		if applied[advisory.ID] {
			checked.Applied = append(checked.Applied, advisory.ID)

			continue
		}

		checked.Advisories = append(checked.Advisories, advisoryReport{
			ID: advisory.ID, Title: advisory.Title, Packages: affected,
		})
	}

	return checked, nil
}

// affectedPackages are the installed packages that an advisory affects on arch, with what fixes each one.
func affectedPackages(
	advisory glsa.Advisory, arch string, byCP map[string][]vdb.Package, upgrades upgrader,
) []packageReport {
	var affected []packageReport

	for _, entry := range advisory.Packages {
		if !entry.For(arch) {
			continue
		}

		for _, pkg := range byCP[entry.Name] {
			if !entry.Affects(pkg.Match()) {
				continue
			}

			affected = append(affected, packageReport{
				Package: pkg.CPV.String(), Slot: pkg.Slot.String(), Repository: pkg.Repo,
				Upgrade: upgrades.lowest(entry, pkg), Unfixed: len(entry.Unaffected) == 0,
			})
		}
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
func injected(root *fsroot.Root) map[string]bool {
	content, err := root.ReadFile(injectedFile)
	if err != nil {
		return nil
	}

	applied := map[string]bool{}
	for id := range strings.FieldsSeq(string(content)) {
		applied[id] = true
	}

	return applied
}

// describe is a line for each affected package.
func describe(checked report) string {
	var lines []string

	for _, advisory := range checked.Advisories {
		for _, pkg := range advisory.Packages {
			remedy := "upgrade to " + pkg.Upgrade

			switch {
			case pkg.Unfixed:
				remedy = "no version is fixed"
			case pkg.Upgrade == "":
				remedy = "no fixed version of its slot that emerge may install"
			}

			lines = append(lines, advisory.ID+": "+pkg.Package+": "+advisory.Title+"; "+remedy+"\n")
		}
	}

	return strings.Join(lines, "")
}

// summary tells the problems, how many advisories were checked and how many affect the system.
func summary(checked report) string {
	lines := make([]string, 0, len(checked.Problems)+1)
	for _, problem := range checked.Problems {
		lines = append(lines, command+": "+problem+"\n")
	}

	verb := " affect the system\n"
	if len(checked.Advisories) == 1 {
		verb = " affects the system\n"
	}

	lines = append(lines, command+": "+strconv.Itoa(len(checked.Advisories))+" of "+
		cli.Plural(checked.Checked, "advisory", "advisories")+verb)

	if len(checked.Applied) > 0 {
		lines = append(lines, command+": "+cli.Plural(len(checked.Applied), "advisory", "advisories")+
			" marked as applied with glsa-check --inject: "+strings.Join(checked.Applied, ", ")+"\n")
	}

	return strings.Join(lines, "")
}
