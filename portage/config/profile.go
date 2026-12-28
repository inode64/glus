package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/repo"
)

const (
	makeProfile = "/etc/portage/make.profile"
	// legacyProfile is where Portage still finds the profile when /etc/portage has none.
	legacyProfile = "/etc/make.profile"
	userProfile   = "/etc/portage/profile"
	// maxProfileDepth bounds the parent chain, so a profile that is its own parent fails instead of looping.
	maxProfileDepth = 32
	// parentColonFormat is the profile format that allows "repo:path" parents.
	parentColonFormat = "portage-2"
)

// ErrProfile reports a profile that cannot be read.
var ErrProfile = errors.New("invalid profile")

var errNotDirectory = errors.New("not a directory")

// profileNode is one directory of the profile stack.
type profileNode struct {
	dir string
	// eapi is that of the eapi file of the directory; that of the profile of the user is empty without one, as
	// Portage reads it then with the syntax of /etc/portage: wildcards and "NAME:" in its package.use files.
	eapi    string
	formats []string
	user    bool
	// entry is set for the profile of a repository that make.profile, or a profile of another repository, names:
	// Portage warns of those that are deprecated, and not of the ones that they inherit within their repository.
	entry bool
}

// loadProfile lists the profile directories from the most general to make.profile, then /etc/portage/profile.
func loadProfile(root *fsroot.Root, repos *repo.Set) ([]profileNode, error) {
	return loadProfileAt(root, repos, "")
}

func loadProfileAt(root *fsroot.Root, repos *repo.Set, prefix string) ([]profileNode, error) {
	dir, err := profileDirAt(root, prefix)
	if err != nil {
		return nil, err
	}

	loader := profileLoader{root: root, repos: repos, nodes: nil}

	err = loader.add(dir, nil, 0)
	if err != nil {
		return nil, err
	}

	user, err := root.Realpath(path.Join(prefix, userProfile))
	if err == nil {
		// Portage gives the profile of the user the profile-set format: its packages file adds to @profile.
		loader.nodes = append(loader.nodes, profileNode{
			dir: user, eapi: firstWord(root, path.Join(user, "eapi")), formats: []string{profileSetFormat}, user: true,
			entry: false,
		})
	}

	return loader.nodes, nil
}

// EntryProfiles are the directories of the profiles whose deprecated file Portage reads, the most specific first:
// make.profile when a repository has it, and those that a profile of the administrator, or of another repository,
// inherits.
func (c *Config) EntryProfiles() []string {
	var dirs []string

	for _, node := range slices.Backward(c.nodes) {
		if node.entry {
			dirs = append(dirs, node.dir)
		}
	}

	return dirs
}

// ProfileLinks are the links that lead to the profile: make.profile, and the old /etc/make.profile that Portage
// still accepts.
func ProfileLinks() []string {
	return []string{makeProfile, legacyProfile}
}

// ProfileName is the profile at dir as eselect profile names it, below the profiles directory of its repository, or
// dir when it lies elsewhere.
func ProfileName(dir string) string {
	if _, below, found := strings.Cut(dir, "/profiles/"); found {
		return below
	}

	return dir
}

// ProfileDir is the directory of the profile, which /etc/portage/make.profile points to or, as Portage still
// accepts when that is no directory, /etc/make.profile.
func ProfileDir(root *fsroot.Root) (string, error) {
	return profileDirAt(root, "")
}

func profileDirAt(root *fsroot.Root, prefix string) (string, error) {
	var problem error

	for _, link := range ProfileLinks() {
		link = path.Join(prefix, link)

		dir, err := root.Realpath(link)
		if err == nil {
			var info fs.FileInfo

			info, err = root.Lstat(dir)
			if err == nil && info.IsDir() {
				return dir, nil
			}

			if err == nil {
				err = fmt.Errorf("%s: %w", dir, errNotDirectory)
			}
		}

		problem = cmp.Or(problem, err)
	}

	return "", fmt.Errorf("%w: %s: %w", ErrProfile, makeProfile, problem)
}

// Dirs are the directories that Load reads of root: those of the repositories, where repos.conf and the PORTDIR
// and PORTDIR_OVERLAY of make.conf put them and where their links lead, and where the links of the profile point,
// whether they exist or not. A caller tells with them why Load cannot read a tree that is not there, such as one
// that is not mounted: Load leaves out a repository whose location is missing. Settings that cannot be read add
// nothing.
func Dirs(root *fsroot.Root) []string {
	vars, err := Vars(root)
	if err != nil {
		vars = map[string]string{}
	}

	dirs := append([]string{vars["PORTDIR"]}, strings.Fields(vars["PORTDIR_OVERLAY"])...)

	locations, err := repo.Locations(root, vars)
	if err == nil {
		dirs = append(dirs, locations...)
	}

	repos, err := repo.Load(root, vars)
	if err == nil {
		for _, item := range repos.Repos() {
			dirs = append(dirs, item.Location)
		}
	}

	// The links are read, not followed: their target may be missing.
	for _, link := range ProfileLinks() {
		target, err := root.Readlink(link)
		if err != nil {
			continue
		}

		if !path.IsAbs(target) {
			target = path.Join(path.Dir(link), target)
		}

		dirs = append(dirs, target)
	}

	dirs = slices.DeleteFunc(dirs, func(dir string) bool { return !path.IsAbs(dir) })
	for position, dir := range dirs {
		dirs[position] = fsroot.Clean(dir)
	}

	slices.Sort(dirs)

	return slices.Compact(dirs)
}

type profileLoader struct {
	root  *fsroot.Root
	repos *repo.Set
	nodes []profileNode
}

// add adds the profile at dir after those that it inherits. heir is the repository of the profile that inherits it, or
// nil.
func (l *profileLoader) add(dir string, heir *repo.Repo, depth int) error {
	if depth > maxProfileDepth {
		return fmt.Errorf("%w: parents of %s nest too deep", ErrProfile, dir)
	}

	owner := l.repoOf(dir)
	node := profileNode{dir: dir, eapi: "0", formats: nil, user: false, entry: owner != nil && owner != heir}

	if owner != nil {
		node.formats = owner.ProfileFormats
	}

	if eapi := firstWord(l.root, path.Join(dir, "eapi")); eapi != "" {
		node.eapi = eapi
	}

	parents := path.Join(dir, "parent")

	_, err := l.root.ReadFile(parents)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrProfile, err)
	}

	for _, parent := range readLines(l.root, parents) {
		parentDir, err := l.resolveParent(dir, parent.text, owner, node.formats)
		if err != nil {
			return err
		}

		err = l.add(parentDir, owner, depth+1)
		if err != nil {
			return err
		}
	}

	l.nodes = append(l.nodes, node)

	return nil
}

// resolveParent finds a parent directory: relative to dir, absolute, or "repo:path" below a repository's
// profiles directory when the repository of dir allows it, or dir is in none, as Portage's LocationsManager does.
func (l *profileLoader) resolveParent(dir, parent string, owner *repo.Repo, formats []string) (string, error) {
	target := parent

	if colon := strings.IndexByte(parent, ':'); colon >= 0 && !strings.HasPrefix(parent, "/") &&
		(owner == nil || slices.Contains(formats, parentColonFormat)) {
		location := ""
		if colon == 0 && owner != nil {
			location = owner.Location
		} else if named := l.repos.Get(parent[:colon]); named != nil {
			location = named.Location
		}

		if location == "" {
			return "", fmt.Errorf("%w: parent %q of %s not found", ErrProfile, parent, dir)
		}

		target = path.Join(location, profilesDir, parent[colon+1:])
	} else if !strings.HasPrefix(parent, "/") {
		target = path.Join(dir, parent)
	}

	resolved, err := l.root.Realpath(target)
	if err != nil {
		return "", fmt.Errorf("%w: parent %q of %s: %w", ErrProfile, parent, dir, err)
	}

	return resolved, nil
}

// repoOf is the repository whose location holds dir, the innermost one when they nest.
func (l *profileLoader) repoOf(dir string) *repo.Repo {
	var owner *repo.Repo

	for _, candidate := range l.repos.Repos() {
		if fsroot.Within(dir, candidate.Location) &&
			(owner == nil || len(candidate.Location) > len(owner.Location)) {
			owner = candidate
		}
	}

	return owner
}

func firstWord(root *fsroot.Root, name string) string {
	content, err := root.ReadFile(name)
	if err != nil {
		return ""
	}

	fields := strings.Fields(string(content))
	if len(fields) == 0 {
		return ""
	}

	return fields[0]
}
