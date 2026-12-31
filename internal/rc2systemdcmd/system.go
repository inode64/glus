package rc2systemdcmd

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/conffile"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const (
	systemdFlag    = "systemd"
	systemdPackage = "sys-apps/systemd"
	packageUse     = "/etc/portage/package.use"
	inittab        = "/etc/inittab"
	// phpPackage installs the units of PHP-FPM; its script is of eselect-php.
	phpPackage = "dev-lang/php"
)

var (
	// virtualTerminal matches the terminals of the console, whose logins logind starts when they are used.
	virtualTerminal = regexp.MustCompile(`^tty\d+$`)
	// respawned matches a line of inittab that init runs again whenever it ends, with its identifier.
	respawned = regexp.MustCompile(`^(\w+):\w*:respawn:(\S+)(.*)$`)
	// terminalWord is a terminal among the arguments of agetty.
	terminalWord = regexp.MustCompile(`\b(tty\w+|hvc\d+|xvc\d+)\b`)
)

// useLine is a line of package.use: the packages it is for, its flags and where it is.
type useLine struct {
	where string
	flags []string
	atom  atom.Dep
}

// system is what the conversion reads of the system.
type system struct {
	root     *fsroot.Root
	opts     *options
	database *vdb.DB
	// owners are the packages that recorded the scripts and the settings of the services, by their path.
	owners map[string]pkgdb.Ownership
	// off are the installed packages with a flag systemd that they were built without, by name.
	off map[string]vdb.Package
	// makeUse are the flags of USE in make.conf.
	makeUse  []string
	useLines []useLine
	packages []vdb.Package
	tree     tree
	// items are the services of the runlevels, those that they need, and the logins of inittab on serial lines.
	items []service
	// extra are the services that run though no runlevel starts them and none of items needs them.
	extra []service
}

// readSystem reads the packages, the configuration of Portage and the services of root.
func readSystem(ctx context.Context, root *fsroot.Root, opts *options) (*system, error) {
	database, err := vdb.Open(root)
	if err != nil {
		return nil, fmt.Errorf("open the installed packages: %w", err)
	}

	packages, err := database.Packages(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	vars, err := config.Vars(root)
	if err != nil {
		return nil, fmt.Errorf("read make.conf: %w", err)
	}

	result := &system{
		root: root, opts: opts, database: database, owners: nil, off: map[string]vdb.Package{},
		makeUse: strings.Fields(vars["USE"]), useLines: readUseLines(root), packages: packages, tree: readTree(root),
		items: nil, extra: nil,
	}

	for _, pkg := range packages {
		if slices.Contains(database.Flags(pkg), vdb.Flag{Name: systemdFlag, Enabled: false}) {
			result.off[pkg.CPV.CP()] = pkg
		}
	}

	enabled := services(root)
	active, extra := running(root), needed(root, enabled, result.tree)

	err = result.findOwners(ctx, slices.Concat(enabled, active))
	if err != nil {
		return nil, err
	}

	for _, name := range enabled {
		// OpenRC skips a service whose script is gone.
		if _, exists := scriptOf(root, name); exists {
			result.items = append(result.items, result.resolve(ctx, name, ""))
		}
	}

	for _, name := range sortedKeys(extra) {
		result.items = append(result.items, result.resolve(ctx, name, extra[name]))
	}

	serial, _ := respawns(root)
	for _, terminal := range serial {
		result.items = append(result.items, result.resolve(ctx, "agetty."+terminal, ""))
	}

	result.readSettings(ctx)
	result.arrange()

	for _, name := range active {
		if !result.starts(name) {
			result.extra = append(result.extra, result.resolve(ctx, name, ""))
		}
	}

	return result, nil
}

// findOwners finds the packages that recorded the scripts of the services names and their settings.
func (s *system) findOwners(ctx context.Context, names []string) error {
	var targets []string

	for _, name := range names {
		script, _ := scriptOf(s.root, name)
		targets = append(append(targets, path.Join(initsys.Scripts, script)), settingsFiles(name)...)
	}

	slices.Sort(targets)
	targets = slices.Compact(targets)

	canonical := make([]string, 0, len(targets))
	for _, target := range targets {
		canonical = append(canonical, pkgdb.Canonical(s.root, target))
	}

	found, _, err := pkgdb.FindOwnersOf(ctx, s.database.Source(), canonical)
	if err != nil {
		return fmt.Errorf("find the packages of the services: %w", err)
	}

	s.owners = map[string]pkgdb.Ownership{}

	for index, owners := range found {
		if len(owners) > 0 {
			s.owners[targets[index]] = owners[0]
		}
	}

	return nil
}

// ownerOf is the package that recorded the path, or empty.
func (s *system) ownerOf(name string) string {
	return s.owners[name].Package.Name
}

// readUseLines reads the lines of package.use of /etc/portage, in the order in which Portage applies them.
func readUseLines(root *fsroot.Root) []useLine {
	var lines []useLine

	for file, err := range conffile.Files(root, packageUse) {
		if err != nil {
			continue
		}

		number := 0

		for text := range strings.Lines(unitfile.Text(root, file)) {
			number++

			words := strings.Fields(config.WithoutComment(text))
			if len(words) == 0 {
				continue
			}

			parsed, err := atom.ParseDep(words[0], atom.DepOptions{Wildcards: true, Blockers: false})
			if err == nil {
				lines = append(lines, useLine{
					where: file + ":" + strconv.Itoa(number), flags: plainFlags(words[1:]), atom: parsed,
				})
			}
		}
	}

	return lines
}

// plainFlags are the flags before the first "NAME:", which begins those of a variable of USE_EXPAND.
func plainFlags(words []string) []string {
	end := slices.IndexFunc(words, func(word string) bool { return strings.HasSuffix(word, ":") })
	if end < 0 {
		return words
	}

	return words[:end]
}

// turnedOff tells where the configuration of the user turns flag off for pkg, whatever the profile says, or is
// empty when it does not.
func (s *system) turnedOff(pkg vdb.Package, flag string) string {
	where := ""
	apply := func(flags []string, source string) {
		for _, word := range flags {
			switch word {
			case "-" + flag, "-*":
				where = source
			case flag:
				where = ""
			}
		}
	}

	apply(s.makeUse, "USE of make.conf")

	for _, line := range s.useLines {
		if line.atom.Matches(pkg.Match()) {
			apply(line.flags, line.where)
		}
	}

	return where
}

// unmatched gives the service the unit that its package installs once it is built with USE=systemd, or else the one
// that glus writes from its script, or tells why it has none.
func (s *system) unmatched(ctx context.Context, item *service) {
	if item.script == openVPN {
		name, err := s.takeOpenVPN(ctx, item)
		if err != nil {
			item.why = cmp.Or(name, "its unit") + " does not do as OpenRC: its script " + err.Error()
		}

		if err != nil || name != "" {
			return
		}
	}

	if item.script == dcc && s.takeDCC(item) {
		return
	}

	owner := item.owner
	if item.script == phpFPM && phpVersion.MatchString(item.name) {
		owner = phpPackage
	}

	if _, off := s.off[owner]; off {
		item.kind, item.provider = awaited, owner
		item.why = "the unit comes with " + owner + " built with USE=systemd"

		return
	}

	others := s.unitsOf(item.owner)

	switch {
	case item.why != "":
	case item.owner == "":
		item.why = "no unit has its name, and no package installed its script"
	case len(others) > 0:
		item.why = "no unit has its name; those of " + item.owner + ": " + strings.Join(others, ", ")
	default:
		item.why = item.owner + " installs no unit for it"
	}

	err := s.generate(ctx, item)
	if err != nil {
		item.why += "; its script " + err.Error()
	}
}

// unitsOf are the services of systemd that the package called name installed, sorted.
func (s *system) unitsOf(name string) []string {
	var names []string

	for _, pkg := range s.packages {
		if pkg.CPV.CP() != name {
			continue
		}

		// The records that cannot be read name no unit: the list only helps to choose one.
		_, err := s.database.Contents(pkg, func(entry pkgdb.Entry) error {
			if path.Ext(entry.Path) == unitfile.ServiceSuffix &&
				slices.Contains(lostfiles.UnitDirs(), path.Dir(entry.Path)) {
				names = append(names, path.Base(entry.Path))
			}

			return nil
		})
		if err != nil {
			continue
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// installed tells whether a package called name is installed.
func (s *system) installed(name string) bool {
	return slices.ContainsFunc(s.packages, func(pkg vdb.Package) bool { return pkg.CPV.CP() == name })
}

// respawns are the serial terminals where inittab offers a login, and the other programs that it keeps running,
// with their identifiers, which systemd does not start.
func respawns(root *fsroot.Root) ([]string, []string) {
	var terminals, programs []string

	for line := range strings.Lines(unitfile.Text(root, inittab)) {
		match := respawned.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}

		terminal := terminalWord.FindString(match[3])

		switch {
		case !strings.HasSuffix(match[2], "getty") || terminal == "":
			programs = append(programs, match[1]+": "+match[2])
		case !virtualTerminal.MatchString(terminal):
			terminals = append(terminals, terminal)
		}
	}

	return terminals, programs
}

func sortedKeys[V any](items map[string]V) []string {
	return slices.Sorted(maps.Keys(items))
}
