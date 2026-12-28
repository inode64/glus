// Package repo reads the ebuild repositories that Portage uses, as repos.conf configures them, and the metadata of
// their ebuilds from the metadata caches, without running any ebuild.
package repo

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/conffile"
)

const (
	// mainPriority is the priority of the main repository when repos.conf gives none, as in Portage: every other
	// repository then wins between equal versions.
	mainPriority   = -1000
	defaultConfig  = "/usr/share/portage/config/repos.conf"
	userConfig     = "/etc/portage/repos.conf"
	userCategories = "/etc/portage/categories"
	defaultSect    = "DEFAULT"
	// locationKey and priorityKey are the keys of repos.conf for where a repository is, and which of two wins.
	locationKey = "location"
	priorityKey = "priority"
	// DefaultDepCacheDir is where Portage caches the metadata of repositories without their own cache.
	DefaultDepCacheDir = "/var/cache/edb/dep"
)

// ErrNoRepositories reports a configuration without any usable repository.
var ErrNoRepositories = errors.New("no ebuild repository is configured")

var errEmpty = errors.New("the directory is empty")

// Repo is an ebuild repository.
type Repo struct {
	// Name is the name the repository gives itself, which installed packages record.
	Name     string
	Location string
	// Masters are the names of the repositories it inherits from.
	Masters []string
	// ProfileFormats are the profile-formats of its layout.conf.
	ProfileFormats []string
	Priority       int
	// implicitMaster is set when layout.conf names no masters: the main repository is then one, as in old Portage.
	implicitMaster bool
}

// Set holds the configured repositories.
type Set struct {
	root   *fsroot.Root
	byName map[string]*Repo
	// Main is the name of the main repository, or empty.
	Main        string
	depCacheDir string
	repos       []*Repo
	absent      []error
}

// section is a section of repos.conf, with its keys.
type section struct {
	values map[string]string
	name   string
	// legacy is set for one that PORTDIR or PORTDIR_OVERLAY names, whatever the name of its section.
	legacy bool
}

// reposConf is what repos.conf and make.conf say of the repositories.
type reposConf struct {
	sections map[string]*section
	// mainSection is the name of the section of the main repository, and order those of all, as they were read.
	mainSection string
	order       []string
}

// readSections reads repos.conf within root, with the PORTDIR and PORTDIR_OVERLAY of vars.
func readSections(root *fsroot.Root, vars map[string]string) (reposConf, error) {
	read := reposConf{sections: map[string]*section{}, mainSection: "", order: nil}

	for _, name := range []string{defaultConfig, path.Join(vars["PORTAGE_CONFIGROOT"], userConfig)} {
		err := readConfig(root, name, read.sections, &read.order)
		if err != nil {
			return reposConf{}, err
		}
	}

	if defaults, found := read.sections[defaultSect]; found {
		read.mainSection = defaults.values["main-repo"]

		// As Python's ConfigParser, with which Portage reads the files, does.
		for _, sect := range read.sections {
			values := maps.Clone(defaults.values)
			maps.Copy(values, sect.values)
			sect.values = values
		}
	}

	addLegacy(root, vars, read.mainSection, read.sections, &read.order)

	return read, nil
}

// Locations are where repos.conf and the PORTDIR and PORTDIR_OVERLAY of vars put the repositories, whether they are
// there or not: Load leaves out those that are not, as Portage does, though one may be below a mount point that is
// not mounted.
func Locations(root *fsroot.Root, vars map[string]string) ([]string, error) {
	read, err := readSections(root, vars)
	if err != nil {
		return nil, err
	}

	var locations []string

	for _, name := range read.order {
		if sect := read.sections[name]; sect != nil && name != defaultSect && sect.values[locationKey] != "" {
			locations = append(locations, sect.values[locationKey])
		}
	}

	return locations, nil
}

// Location finds a configured repository by its name, including a tree that is not mounted yet.
// An unknown name returns an empty path. Existing symbolic links resolve within root.
func Location(root *fsroot.Root, vars map[string]string, name string) (string, error) {
	read, err := readSections(root, vars)
	if err != nil {
		return "", err
	}

	named, _ := namedSections(root, read.sections, read.order)

	sect := named[name]
	if sect == nil {
		return "", nil
	}

	location := sect.values[locationKey]

	resolved, resolveErr := root.Realpath(location)
	if resolveErr == nil {
		location = resolved
	}

	return location, nil
}

// Load reads repos.conf within root. PORTDIR and PORTDIR_OVERLAY of make.conf, given in vars, add repositories as
// Portage still does, and PORTAGE_DEPCACHEDIR moves Portage's metadata cache.
func Load(root *fsroot.Root, vars map[string]string) (*Set, error) {
	read, err := readSections(root, vars)
	if err != nil {
		return nil, err
	}

	set := &Set{
		root: root, byName: map[string]*Repo{}, Main: "", repos: nil, absent: nil,
		depCacheDir: cmp.Or(vars["PORTAGE_DEPCACHEDIR"], DefaultDepCacheDir),
	}

	for _, name := range read.order {
		if sect := read.sections[name]; sect != nil {
			set.add(sect, name == read.mainSection)
		}
	}

	if len(set.repos) == 0 {
		return nil, ErrNoRepositories
	}

	set.sortByPriority()

	return set, nil
}

// addLegacy adds the repositories of PORTDIR and PORTDIR_OVERLAY. As in Portage, each one moves the repository of
// repos.conf with its name, PORTDIR the main repository when it gives none, and the others are added: the PORTDIR
// of make.conf wins over the location that repos.conf gives the main repository.
func addLegacy(root *fsroot.Root, vars map[string]string, mainSection string, sections map[string]*section,
	order *[]string,
) {
	named, locations := namedSections(root, sections, *order)

	for position, location := range append([]string{vars["PORTDIR"]}, strings.Fields(vars["PORTDIR_OVERLAY"])...) {
		if location == "" {
			continue
		}

		fallback := ""
		if position == 0 {
			fallback = mainSection
		}

		sect := named[nameAt(root, location, fallback)]
		if sect == nil {
			if locations[location] {
				continue
			}

			name := "legacy-" + strconv.Itoa(position)
			sect = &section{name: name, values: map[string]string{}, legacy: false}
			sections[name] = sect
			*order = append(*order, name)
		}

		sect.values[locationKey], sect.legacy = location, true
		locations[location] = true

		// As in Portage, each overlay of PORTDIR_OVERLAY wins over the ones before it, whatever their names, unless
		// repos.conf gives its priority.
		if _, given := sect.values[priorityKey]; !given && position > 0 {
			sect.values[priorityKey] = strconv.Itoa(position - 1)
		}
	}
}

// namedSections are the sections with a location, by the name of their repository, the first one for each name,
// and the locations that they give.
func namedSections(root *fsroot.Root, sections map[string]*section, order []string) (map[string]*section,
	map[string]bool,
) {
	named := map[string]*section{}
	locations := map[string]bool{}

	for _, name := range order {
		sect := sections[name]
		if sect == nil || sect.values[locationKey] == "" {
			continue
		}

		location := sect.values[locationKey]

		locations[location] = true

		if key := nameAt(root, location, name); named[key] == nil {
			named[key] = sect
		}
	}

	return named, locations
}

// Repos are the repositories, from the highest priority to the lowest.
func (s *Set) Repos() []*Repo {
	return s.repos
}

// Get finds a repository by name, or returns nil.
func (s *Set) Get(name string) *Repo {
	return s.byName[name]
}

// Absent tells the repositories that repos.conf names and that are not there, or hold nothing, as one whose sync
// failed or below a mount point that is not mounted. Portage does without them, but which ebuilds they have, and what
// those declare, is unknown.
func (s *Set) Absent() []error {
	return s.absent
}

func (s *Set) add(sect *section, isMain bool) {
	if sect.name == defaultSect || sect.values[locationKey] == "" {
		return
	}

	entries, err := s.root.ReadDir(sect.values[locationKey])
	if err == nil && len(entries) == 0 {
		err = fmt.Errorf("%s: %w", sect.values[locationKey], errEmpty)
	}

	if err != nil {
		s.absent = append(s.absent, fmt.Errorf("repository %s: %w", sect.name, err))
	}

	location, err := s.root.Realpath(sect.values[locationKey])
	if err != nil {
		return
	}

	layout := Layout(s.root, location)
	name := nameAt(s.root, location, sect.name)

	// Portage leaves out a repository whose section has neither its name nor an alias of it.
	aliases := strings.Fields(layout["aliases"] + " " + sect.values["aliases"])
	if name != sect.name && !sect.legacy && !slices.Contains(aliases, sect.name) {
		return
	}

	priority, err := strconv.Atoi(sect.values[priorityKey])
	if err != nil {
		priority = 0
		if isMain {
			priority = mainPriority
		}
	}

	masters, namesMasters := mastersOf(sect, layout)
	repo := &Repo{
		Name: name, Location: location, Masters: masters,
		ProfileFormats: strings.Fields(layout["profile-formats"]), Priority: priority,
		implicitMaster: !namesMasters && !isMain,
	}

	if isMain {
		s.Main = name
	}

	if _, duplicate := s.byName[name]; !duplicate {
		s.byName[name] = repo
		s.repos = append(s.repos, repo)
	}
}

// mastersOf are the masters of the repository of sect, whose layout.conf has the keys of layout, and whether any of
// them names some: those of repos.conf win.
func mastersOf(sect *section, layout map[string]string) ([]string, bool) {
	masters, named := sect.values["masters"]
	if !named {
		masters, named = layout["masters"]
	}

	return strings.Fields(masters), named
}

func (s *Set) sortByPriority() {
	for _, repo := range s.repos {
		if repo.implicitMaster && s.Main != "" && s.Main != repo.Name {
			repo.Masters = []string{s.Main}
		}
	}

	// Highest priority first; between equal ones the name that sorts last wins, as in Portage.
	slices.SortStableFunc(s.repos, func(a, b *Repo) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), strings.Compare(b.Name, a.Name))
	})
}

// readConfig reads a repos.conf file, or the files of a repos.conf directory and of its subdirectories, sorted by
// name, as Portage does. A missing repos.conf is the absence of configuration.
func readConfig(root *fsroot.Root, name string, sections map[string]*section, order *[]string) error {
	for file, err := range conffile.Files(root, name) {
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}

		err = readConfigFile(root, file, sections, order)
		if err != nil {
			return err
		}
	}

	return nil
}

// readConfigFile reads an INI file as Python's configparser does for repos.conf: a later file adds keys to the
// sections of an earlier one.
func readConfigFile(root *fsroot.Root, name string, sections map[string]*section, order *[]string) error {
	content, err := root.ReadFile(name)
	if err != nil {
		return fmt.Errorf("read repository configuration: %w", err)
	}

	var current *section

	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)

		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
		case line[0] == '[' && strings.HasSuffix(line, "]"):
			current = sectionNamed(strings.TrimSpace(line[1:len(line)-1]), sections, order)
		case current != nil:
			key, value, found := strings.Cut(line, "=")
			if !found {
				key, value, _ = strings.Cut(line, ":")
			}

			current.values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
		}
	}

	return nil
}

func sectionNamed(name string, sections map[string]*section, order *[]string) *section {
	if sect, found := sections[name]; found {
		return sect
	}

	sect := &section{name: name, values: map[string]string{}, legacy: false}
	sections[name] = sect

	if name != defaultSect {
		*order = append(*order, name)
	}

	return sect
}

// Layout are the keys of the metadata/layout.conf of the repository at location, such as its masters and the EAPIs
// that it bans; none when it has none.
func Layout(root *fsroot.Root, location string) map[string]string {
	return KeyValues(root, path.Join(location, "metadata", "layout.conf"))
}

// KeyValues reads "key = value" lines, such as layout.conf and the entries of the metadata caches; a missing file
// has none.
func KeyValues(root *fsroot.Root, name string) map[string]string {
	values := map[string]string{}

	content, err := root.ReadFile(name)
	if err != nil {
		return values
	}

	for line := range strings.Lines(string(content)) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}

		key, value, found := strings.Cut(line, "=")
		if found {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}

	return values
}

// nameAt is the name that the repository at location gives itself, or fallback. The repo-name of layout.conf
// comes first, as in Portage, which lets it tell apart two copies of a repository with the same repo_name.
func nameAt(root *fsroot.Root, location, fallback string) string {
	return cmp.Or(
		validName(Layout(root, location)["repo-name"]),
		validName(firstLine(root, path.Join(location, "profiles", "repo_name"))),
		fallback,
	)
}

// validName is text as Portage makes of it the name of a repository: a hyphen in place of what a name cannot hold.
func validName(text string) string {
	words := strings.FieldsFunc(text, func(char rune) bool {
		return char != '-' && char != '_' && !unicode.IsLetter(char) && !unicode.IsDigit(char)
	})

	return strings.TrimLeft(strings.Join(words, "-"), "-")
}

func firstLine(root *fsroot.Root, name string) string {
	content, err := root.ReadFile(name)
	if err != nil {
		return ""
	}

	line, _, _ := strings.Cut(string(content), "\n")

	return strings.TrimSpace(line)
}
