// Package inventorycmd implements "glus inventory".
package inventorycmd

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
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

Options:
  --json  write one JSON object instead of lines

Exit status: 0 done; 2 usage errors; 3 incomplete: the database of installed packages or the world file could not
be read.
`

const (
	releaseFile = "/proc/sys/kernel/osrelease"
	worldFile   = "/var/lib/portage/world"
	setsFile    = "/var/lib/portage/world_sets"
	// fileLimit bounds what is read of a file of the system.
	fileLimit = 16 << 20
	// inventoryFields are the lines of text that tell the system.
	inventoryFields = 11
)

// profileLinks point to the profile: make.profile and, as Portage still accepts it, the old /etc/make.profile.
func profileLinks() []string {
	return []string{"/etc/portage/make.profile", "/etc/make.profile"}
}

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

	database, err := vdb.Open(root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	found := describe(root, database, packages)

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
func describe(root *fsroot.Root, database *vdb.DB, packages []vdb.Package) *inventory {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}

	vars, arch, keywords := configuration(root)

	world, worldErr := lines(root, worldFile)
	sets, setsErr := lines(root, setsFile)

	found := &inventory{
		Host: host, Kernel: firstLine(root, releaseFile), Profile: profile(root), CHOST: vars["CHOST"],
		Arch: arch, CFLAGS: vars["CFLAGS"], CXXFLAGS: vars["CXXFLAGS"], LDFLAGS: vars["LDFLAGS"],
		AcceptKeywords: keywords, World: world, WorldSets: sets, Packages: make([]installed, 0, len(packages)),
		problems: slices.DeleteFunc([]error{worldErr, setsErr}, func(err error) bool { return err == nil }),
	}

	for _, pkg := range packages {
		built, err := strconv.ParseInt(strings.TrimSpace(database.Var(pkg, "BUILD_TIME")), 10, 64)
		if err != nil {
			built = 0
		}

		found.Packages = append(found.Packages, installed{
			Package: pkg.CPV.String(), Slot: pkg.Slot.String(), Repository: pkg.Repo, USE: enabledFlags(database, pkg),
			BuildTime: built,
		})

		// Each package records the CHOST it was built for, which a profile out of reach does not tell.
		found.CHOST = cmp.Or(found.CHOST, strings.TrimSpace(database.Var(pkg, "CHOST")))
	}

	return found
}

// configuration are the variables of Portage, the ARCH of the profile and ACCEPT_KEYWORDS: with the profile when
// it can be read, else those of make.globals and make.conf alone.
func configuration(root *fsroot.Root) (map[string]string, string, []string) {
	cfg, err := config.Load(root)
	if err == nil {
		return cfg.Vars, cfg.Arch, cfg.AcceptKeywords()
	}

	vars, err := config.Vars(root)
	if err != nil {
		return map[string]string{}, "", nil
	}

	return vars, vars["ARCH"], strings.Fields(vars["ACCEPT_KEYWORDS"])
}

// profile is the profile that make.profile selects, as eselect profile names it below the profiles of its
// repository, or where the link leads when it is not there.
func profile(root *fsroot.Root) string {
	for _, link := range profileLinks() {
		target, err := root.Readlink(link)
		if err != nil {
			continue
		}

		_, below, found := strings.Cut(target, "/profiles/")
		if found {
			return below
		}

		return target
	}

	return ""
}

// enabledFlags are the flags of IUSE that pkg was built with, sorted.
func enabledFlags(database *vdb.DB, pkg vdb.Package) []string {
	enabled := strings.Fields(database.Var(pkg, "USE"))
	flags := []string{}

	for flag := range strings.FieldsSeq(database.Var(pkg, "IUSE")) {
		name := strings.TrimLeft(flag, "+-")
		if slices.Contains(enabled, name) {
			flags = append(flags, name)
		}
	}

	slices.Sort(flags)

	return slices.Compact(flags)
}

// lines are the lines of the file name that are not empty or comments; none when it does not exist.
func lines(root *fsroot.Root, name string) ([]string, error) {
	content, err := root.ReadFileLimit(name, fileLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}

	if err != nil {
		return []string{}, err
	}

	found := []string{}

	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			found = append(found, line)
		}
	}

	return found, nil
}

func firstLine(root *fsroot.Root, name string) string {
	content, err := root.ReadFileLimit(name, fileLimit)
	if err != nil {
		return ""
	}

	line, _, _ := strings.Cut(string(content), "\n")

	return strings.TrimSpace(line)
}

// text words the inventory as lines: the system, then a package per line.
func (i *inventory) text() string {
	lines := make([]string, 0, len(i.Packages)+inventoryFields)

	for _, field := range [][2]string{
		{"Host", i.Host},
		{"Kernel", i.Kernel},
		{"Profile", i.Profile},
		{"CHOST", i.CHOST},
		{"ARCH", i.Arch},
		{"CFLAGS", i.CFLAGS},
		{"CXXFLAGS", i.CXXFLAGS},
		{"LDFLAGS", i.LDFLAGS},
		{"ACCEPT_KEYWORDS", strings.Join(i.AcceptKeywords, " ")},
		{"World", cli.Plural(len(i.World), "package", "packages") + ", " + cli.Plural(len(i.WorldSets), "set", "sets")},
		{"Packages", strconv.Itoa(len(i.Packages))},
	} {
		lines = append(lines, field[0]+": "+field[1]+"\n")
	}

	for _, pkg := range i.Packages {
		lines = append(lines, "  "+pkg.Package+":"+pkg.Slot+"::"+pkg.Repository+"\n")
	}

	return strings.Join(lines, "")
}
