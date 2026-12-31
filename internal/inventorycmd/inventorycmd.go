// Package inventorycmd implements "glus inventory".
package inventorycmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const command = "glus inventory"

const usage = `usage: glus inventory [--json]

Tells what the system is, to keep an inventory of the hosts or to compare them: the name of the host, its running
kernel, its profile, the CHOST, ARCH, flags of the compiler and the linker and ACCEPT_KEYWORDS of its configuration,
the packages and the sets of its world file, and each installed package with its slot, its repository, the USE
flags it was built with and when it was built. Without the repositories, as when they are not mounted, the
configuration is that of make.globals and make.conf alone.

On Debian and Ubuntu, it tells the distribution and its release, the architecture of the system, and each installed
package with its version and architecture, whether it was asked for or apt installed it as a dependency of another,
as apt-mark showmanual tells, and whether it is held.

Options:
  --json  write one JSON object instead of lines

Exit status: 0 done; 2 usage errors; 3 incomplete: the database of installed packages, the world file, world_sets,
make.conf or (on Debian and Ubuntu) extended_states could not be read.
`

// inventoryFields are the lines of text that tell the system.
const inventoryFields = 11

// The variables of Portage that the inventory tells.
const (
	chostVar    = "CHOST"
	archVar     = "ARCH"
	cflagsVar   = "CFLAGS"
	cxxflagsVar = "CXXFLAGS"
	ldflagsVar  = "LDFLAGS"
	keywordsVar = "ACCEPT_KEYWORDS"
)

type inventory struct {
	Host           string      `json:"host"`
	Kernel         string      `json:"kernel"`
	Profile        string      `json:"profile"`
	CHOST          string      `json:"chost"`
	Arch           string      `json:"arch"`
	CFLAGS         string      `json:"cflags"`
	CXXFLAGS       string      `json:"cxxflags"`
	LDFLAGS        string      `json:"ldflags"`
	AcceptKeywords []string    `json:"accept_keywords"`
	World          []string    `json:"world"`
	WorldSets      []string    `json:"world_sets"`
	Packages       []installed `json:"packages"`
	// problems are the files that could not be read.
	problems []error
}

type installed struct {
	Package    string   `json:"package"`
	Slot       string   `json:"slot"`
	Repository string   `json:"repository"`
	USE        []string `json:"use"`
	// BuildTime is when the package was built, in seconds since the epoch: a binary package installed on two
	// hosts has the same.
	BuildTime int64 `json:"build_time"`
}

type options struct {
	root   string
	asJSON bool
}

// Run runs "glus inventory" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts := options{root: "/", asJSON: false}
	flags := cli.Flags(command)
	flags.BoolVar(&opts.asJSON, "json", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return run(ctx, opts, stdout, stderr)
}

func run(ctx context.Context, opts options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	if release := distro.Detect(root); release.Family == distro.Debian {
		return runDpkg(ctx, root, release, opts, stdout, stderr)
	}

	database, err := vdb.Open(root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	found := describe(ctx, root, database, packages)

	err = ctx.Err()
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	status := cli.ExitOK
	for _, problem := range found.problems {
		status = cli.Fail(stderr, command, problem, cli.ExitIncomplete)
	}

	if opts.asJSON {
		return cli.WriteJSON(stdout, stderr, command, found, status)
	}

	return cli.Write(stdout, found.text(), status)
}

// describe reads what the system at root is, with the installed packages of database.
func describe(ctx context.Context, root *fsroot.Root, database *vdb.DB, packages []vdb.Package) *inventory {
	vars, arch, keywords, varsErr := configuration(root)
	world, worldErr := config.Selected(root, config.WorldFile)
	sets, setsErr := config.Selected(root, config.WorldSetsFile)

	found := &inventory{
		Host: hostname(), Kernel: kernels.Running(root), Profile: profile(root), CHOST: vars[chostVar],
		Arch: arch, CFLAGS: vars[cflagsVar], CXXFLAGS: vars[cxxflagsVar], LDFLAGS: vars[ldflagsVar],
		AcceptKeywords: keywords, World: world, WorldSets: sets, Packages: make([]installed, len(packages)),
		problems: slices.DeleteFunc([]error{varsErr, worldErr, setsErr}, func(err error) bool { return err == nil }),
	}

	// Keep the first recorded CHOST in database order when the profile is out of reach.
	for _, pkg := range packages {
		if found.CHOST != "" || ctx.Err() != nil {
			break
		}

		found.CHOST = strings.TrimSpace(database.Var(pkg, chostVar))
	}

	parallel.Each(ctx, parallel.Readers, len(packages), func(index int) {
		pkg := packages[index]
		built, _ := database.Number(pkg, "BUILD_TIME")

		found.Packages[index] = installed{
			Package: pkg.CPV.String(), Slot: pkg.Slot.String(), Repository: pkg.Repo, USE: enabledFlags(database, pkg),
			BuildTime: built,
		}
	})

	return found
}

// hostname is the name of the host, or "" when it cannot be told.
func hostname() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}

	return host
}

// configuration are the variables of Portage, the ARCH of the profile and ACCEPT_KEYWORDS: with the profile when
// it can be read, else those of make.globals and make.conf alone. An error tells that these cannot be read either.
func configuration(root *fsroot.Root) (map[string]string, string, []string, error) {
	cfg, err := config.Load(root)
	if err == nil {
		return cfg.Vars, cfg.Arch, cfg.AcceptKeywords(), nil
	}

	vars, err := config.Vars(root)
	if err != nil {
		return map[string]string{}, "", []string{}, fmt.Errorf("read the configuration: %w", err)
	}

	return vars, vars[archVar], strings.Fields(vars[keywordsVar]), nil
}

// profile is the profile that make.profile selects, as eselect profile names it below the profiles of its
// repository, or where the link leads when it is not there.
func profile(root *fsroot.Root) string {
	for _, link := range config.ProfileLinks() {
		target, err := root.Realpath(link)
		if err == nil {
			return config.ProfileName(target)
		}

		target, err = root.Readlink(link)
		if err == nil {
			return config.ProfileName(target)
		}
	}

	return ""
}

// enabledFlags are the flags of IUSE that pkg was built with, sorted.
func enabledFlags(database *vdb.DB, pkg vdb.Package) []string {
	flags := []string{}

	for _, flag := range database.Flags(pkg) {
		if flag.Enabled {
			flags = append(flags, flag.Name)
		}
	}

	return flags
}

// text words the inventory as lines: the system, then a package per line.
func (i *inventory) text() string {
	lines := make([]string, 0, len(i.Packages)+inventoryFields)

	for _, field := range [][2]string{
		{"Host", i.Host},
		{"Kernel", i.Kernel},
		{"Profile", i.Profile},
		{chostVar, i.CHOST},
		{archVar, i.Arch},
		{cflagsVar, i.CFLAGS},
		{cxxflagsVar, i.CXXFLAGS},
		{ldflagsVar, i.LDFLAGS},
		{keywordsVar, strings.Join(i.AcceptKeywords, " ")},
		{"World", cli.Plural(len(i.World), "package", "packages") + ", " + cli.Plural(len(i.WorldSets), "set", "sets")},
		{"Packages", strconv.Itoa(len(i.Packages))},
	} {
		lines = append(lines, field[0]+": "+field[1]+"\n")
	}

	for _, pkg := range i.Packages {
		line := "  " + pkg.Package
		if pkg.Slot != "" {
			line += ":" + pkg.Slot
		}

		if pkg.Repository != "" {
			line += "::" + pkg.Repository
		}

		lines = append(lines, line+"\n")
	}

	return strings.Join(lines, "")
}
