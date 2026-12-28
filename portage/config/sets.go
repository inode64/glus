package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

const (
	// WorldFile lists the packages that the administrator selected, which emerge --depclean keeps.
	WorldFile = "/var/lib/portage/world"
	// WorldSetsFile lists the sets that the administrator selected.
	WorldSetsFile = "/var/lib/portage/world_sets"
	userSetsDir   = "/etc/portage/sets"
	setPrefix     = "@"
	// profileSetFormat is the profile format whose packages file also defines @profile.
	profileSetFormat = "profile-set"
	// maxSetDepth bounds sets that name other sets, so a set that names itself fails instead of looping.
	maxSetDepth = 16
)

// ErrUnknownSet reports a set that is not defined, or whose kind glus does not read.
var ErrUnknownSet = errors.New("unknown package set")

// Sets that glus defines from the configuration, as Portage's sets.conf does.
const (
	SetWorld            = "world"
	SetSelected         = "selected"
	SetSelectedPackages = "selected-packages"
	SetSelectedSets     = "selected-sets"
	SetSystem           = "system"
	SetProfile          = "profile"
)

func (c *Config) loadSets(nodes []profileNode) {
	system := make([][]line, 0, len(nodes))

	var profile [][]line

	for _, node := range nodes {
		packages := readLines(c.root, path.Join(node.dir, "packages"))
		system = append(system, packages)

		if slices.Contains(node.formats, profileSetFormat) {
			profile = append(profile, packages)
		}
	}

	for _, item := range stack(system, false) {
		if member, isSystem := strings.CutPrefix(item.text, "*"); isSystem {
			c.systemSet = append(c.systemSet, line{text: member, source: item.source, number: item.number})
		}
	}

	for _, item := range stack(profile, false) {
		if !strings.HasPrefix(item.text, "*") {
			c.profileSet = append(c.profileSet, item)
		}
	}
}

// loadProvided stacks the package.provided files of the profile, which EAPI 7 takes away from it.
func (c *Config) loadProvided(nodes []profileNode) {
	var lists [][]line

	for _, node := range nodes {
		if !eapiAtLeast(node.eapi, minEAPINoProvided) {
			lists = append(lists, readLines(c.root, path.Join(node.dir, providedFile)))
		}
	}

	for _, item := range stack(lists, false) {
		cpv, err := atom.ParseCPV(item.text)
		if err != nil {
			c.warn(item, err)

			continue
		}

		c.provided = append(c.provided, cpv)
	}
}

// Provided reports whether package.provided lists a version that dep matches, which emerge takes for installed: it
// merges nothing for dep. The file tells neither a slot nor a repository, so those of dep do not count.
func (c *Config) Provided(dep atom.Dep) bool {
	dep.Slot, dep.SubSlot, dep.Repo = "", "", ""

	return slices.ContainsFunc(c.provided, func(cpv atom.CPV) bool {
		return dep.Matches(atom.Match{Slot: atom.Slot{Main: "", Sub: ""}, Repo: "", CPV: cpv})
	})
}

// Set lists the atoms of a package set, the sets it names resolved. Its name has no leading "@".
func (c *Config) Set(name string) ([]atom.Dep, error) {
	return c.resolveSet(name, 0)
}

func (c *Config) resolveSet(name string, depth int) ([]atom.Dep, error) {
	if depth > maxSetDepth {
		return nil, fmt.Errorf("%w: @%s nests too deep", ErrUnknownSet, name)
	}

	members, err := c.setMembers(name)
	if err != nil {
		return nil, err
	}

	var deps []atom.Dep

	for _, member := range members {
		if nested, isSet := strings.CutPrefix(member.text, setPrefix); isSet {
			nestedDeps, nestedErr := c.resolveSet(nested, depth+1)
			if nestedErr != nil {
				return nil, nestedErr
			}

			deps = append(deps, nestedDeps...)

			continue
		}

		dep, parseErr := atom.ParseDep(member.text, atom.DepOptions{Wildcards: false, Blockers: false})
		if parseErr != nil {
			c.warn(member, parseErr)

			continue
		}

		deps = append(deps, dep)
	}

	return deps, nil
}

// setMembers lists the atoms and set names of one set.
func (c *Config) setMembers(name string) ([]line, error) {
	switch name {
	case SetWorld:
		return []line{
			{text: setPrefix + SetProfile, source: "", number: 0},
			{text: setPrefix + SetSelected, source: "", number: 0},
			{text: setPrefix + SetSystem, source: "", number: 0},
		}, nil
	case SetSelected:
		packages, err := readWorldFile(c.root, WorldFile)
		if err != nil {
			return nil, err
		}

		sets, err := readWorldFile(c.root, WorldSetsFile)

		return append(packages, sets...), err
	case SetSelectedPackages:
		return readWorldFile(c.root, WorldFile)
	case SetSelectedSets:
		return readWorldFile(c.root, WorldSetsFile)
	case SetSystem:
		return c.systemSet, nil
	case SetProfile:
		return c.profileSet, nil
	}

	file := path.Join(userSetsDir, name)

	_, err := c.root.Lstat(file)
	if err != nil || strings.Contains(name, "/") {
		return nil, fmt.Errorf("%w: @%s", ErrUnknownSet, name)
	}

	return readSetFile(c.root, file)
}

// readSetFile reads a file of atoms and set names; a missing world file is an empty world, but one that cannot
// be read, as by a user other than root, or whose directory cannot be searched, is an error.
func readSetFile(root *fsroot.Root, name string) ([]line, error) {
	_, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err == nil {
		_, err = root.ReadFile(name)
	}

	if err != nil {
		return nil, fmt.Errorf("read package set: %w", err)
	}

	lines := readLines(root, name)
	for index := range lines {
		// Portage takes the first word of a line for the entry, and leaves the rest aside.
		lines[index].text, _, _ = strings.Cut(lines[index].text, " ")
	}

	return lines, nil
}

// InWorldFile reports whether Portage takes entry from the file name, WorldFile or WorldSetsFile: a set from the
// second alone, and a package from the first alone.
func InWorldFile(name, entry string) bool {
	return strings.HasPrefix(entry, setPrefix) == (name == WorldSetsFile)
}

// readWorldFile reads the entries of WorldFile or WorldSetsFile that Portage takes from it.
func readWorldFile(root *fsroot.Root, name string) ([]line, error) {
	lines, err := readSetFile(root, name)

	return slices.DeleteFunc(lines, func(item line) bool { return !InWorldFile(name, item.text) }), err
}

// Selected are the atoms and set names that the file name of root lists, as WorldFile and WorldSetsFile do, read
// as Set reads them.
func Selected(root *fsroot.Root, name string) ([]string, error) {
	lines, err := readWorldFile(root, name)

	selected := make([]string, 0, len(lines))
	for _, item := range lines {
		selected = append(selected, item.text)
	}

	return selected, err
}
