package repo

import (
	"crypto/md5" //nolint:gosec // The metadata caches identify ebuilds by MD5; it is not used for security.
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

const (
	ebuildSuffix = ".ebuild"
	md5Key       = "_md5_"
)

// ErrNoMetadata reports an ebuild whose metadata no cache holds: only running the ebuild, which glus does not do,
// could tell its slot and keywords.
var ErrNoMetadata = errors.New("no metadata cache entry; run egencache or emerge --regen")

// Ebuild is a package version in a repository, with the metadata that decides whether it can be installed.
type Ebuild struct {
	// Dependencies are the dependency metadata, before USE conditionals are evaluated.
	Dependencies map[string]string
	CPV          atom.CPV
	Slot         atom.Slot
	EAPI         string
	License      string
	Repo         *Repo
	// SrcURI is SRC_URI as the cache holds it, with its USE conditionals: what the ebuild may fetch.
	SrcURI string
	// Keywords are the entries of KEYWORDS, such as "amd64" and "~arm64".
	Keywords []string
	// IUSE are the USE flags that the ebuild and its eclasses declare, without the sign of their default.
	IUSE []string
	// IUSEDefaults are the flags of IUSE that carry a default, with its sign, such as "+ssl" and "-doc": what
	// Portage takes as the lowest of the package's own USE.
	IUSEDefaults []string
	// Stale is set when the only cache entry was written for another content of the ebuild.
	Stale bool
}

// Match describes the ebuild for atom matching.
func (e Ebuild) Match() atom.Match {
	return atom.Match{CPV: e.CPV, Slot: e.Slot, Repo: e.Repo.Name}
}

// Ebuilds lists the versions of the package "category/name" in every repository, from the highest repository
// priority to the lowest, with an error for each one whose metadata could not be read.
func (s *Set) Ebuilds(cp string) ([]Ebuild, []error) {
	category, name, err := atom.ParseCP(cp)
	if err != nil {
		return nil, []error{err}
	}

	var dep atom.Dep

	dep.Category, dep.Name = category, name

	return s.MatchingEbuilds(dep)
}

// MatchingEbuilds lists matching versions of a concrete category/name, in repository priority order.
// Repository and version constraints are applied before reading metadata; slot constraints require metadata.
// Missing metadata is reported only for versions that could match. Wildcard package names are not supported.
func (s *Set) MatchingEbuilds(dep atom.Dep) ([]Ebuild, []error) {
	category, name, err := atom.ParseCP(dep.CP())
	if err != nil {
		return nil, []error{err}
	}

	version := dep
	version.Slot, version.SubSlot = "", ""

	var (
		ebuilds []Ebuild
		errs    []error
	)

	for _, repo := range s.repos {
		if dep.Repo != "" && dep.Repo != repo.Name {
			continue
		}

		versions, readErr := s.versions(repo, category, name)
		if readErr != nil {
			errs = append(errs, readErr)
		}

		versions = slices.DeleteFunc(versions, func(cpv atom.CPV) bool {
			match := cpv.Match()
			match.Repo = repo.Name

			return !version.Matches(match)
		})
		for _, cpv := range versions {
			ebuild, metaErr := s.ebuild(repo, cpv)
			if metaErr != nil {
				errs = append(errs, &EbuildError{Repo: repo, Err: metaErr, CPV: cpv})

				continue
			}

			if dep.Matches(ebuild.Match()) {
				ebuilds = append(ebuilds, ebuild)
			}
		}
	}

	return ebuilds, errs
}

// versions lists the ebuilds of a package in one repository; files that are not ebuilds of it are ignored.
func (s *Set) versions(repo *Repo, category, name string) ([]atom.CPV, error) {
	entries, err := s.readDir(repo, category, name)
	if err != nil {
		return nil, err
	}

	var versions []atom.CPV

	for _, entry := range entries {
		pf, isEbuild := strings.CutSuffix(entry.Name(), ebuildSuffix)
		if !isEbuild || entry.IsDir() {
			continue
		}

		cpv, parseErr := atom.ParsePF(category, pf)
		if parseErr == nil && cpv.Name == name {
			versions = append(versions, cpv)
		}
	}

	return versions, nil
}

// readDir reads a directory of categories or packages of a repository, which has none when it is not there. Another
// error, as of a network file system, leaves unknown what it holds.
func (s *Set) readDir(repo *Repo, name ...string) ([]fs.DirEntry, error) {
	entries, err := s.root.ReadDir(path.Join(append([]string{repo.Location}, name...)...))
	if err == nil || fsroot.Absent(err) {
		return entries, nil
	}

	return nil, fmt.Errorf("repository %s: %w", repo.Name, err)
}

// ebuild reads the metadata of one ebuild: from the repository's md5-cache, else from Portage's own cache, as long
// as the entry belongs to the current ebuild, and else from a stale entry.
func (s *Set) ebuild(repo *Repo, cpv atom.CPV) (Ebuild, error) {
	ebuildPath := path.Join(repo.Location, cpv.Category, cpv.Name, cpv.PF()+ebuildSuffix)

	content, err := s.root.ReadFile(ebuildPath)
	if err != nil {
		return Ebuild{}, fmt.Errorf("read ebuild: %w", err)
	}

	sum := md5.Sum(content) //nolint:gosec // See the import.
	digest := hex.EncodeToString(sum[:])

	var stale map[string]string

	for _, entry := range []string{
		path.Join(repo.Location, "metadata", "md5-cache", cpv.Category, cpv.PF()),
		path.Join(s.depCacheDir, repo.Location, cpv.Category, cpv.PF()),
	} {
		values := KeyValues(s.root, entry)
		if len(values) == 0 {
			continue
		}

		if values[md5Key] == digest {
			return newEbuild(repo, cpv, values, false)
		}

		if stale == nil {
			stale = values
		}
	}

	if stale == nil {
		return Ebuild{}, ErrNoMetadata
	}

	return newEbuild(repo, cpv, stale, true)
}

func newEbuild(repo *Repo, cpv atom.CPV, values map[string]string, stale bool) (Ebuild, error) {
	slot, err := atom.ParseSlot(values["SLOT"])
	if err != nil {
		return Ebuild{}, fmt.Errorf("metadata: %w", err)
	}

	eapi := values["EAPI"]
	if eapi == "" {
		eapi = "0"
	}

	iuse, defaults := SplitIUSE(values["IUSE"])

	return Ebuild{
		Repo: repo, Keywords: strings.Fields(values["KEYWORDS"]), EAPI: eapi, License: values["LICENSE"],
		Slot: slot, CPV: cpv, Stale: stale, SrcURI: values["SRC_URI"], IUSE: iuse, IUSEDefaults: defaults,
		Dependencies: map[string]string{
			"DEPEND": values["DEPEND"], "RDEPEND": values["RDEPEND"], "PDEPEND": values["PDEPEND"],
			"BDEPEND": values["BDEPEND"], "IDEPEND": values["IDEPEND"],
		},
	}, nil
}

// SplitIUSE splits the value of IUSE into its flags, without their signs, and the flags that carry a default, with
// theirs, as Ebuild.IUSE and Ebuild.IUSEDefaults hold them.
func SplitIUSE(value string) ([]string, []string) {
	flags := strings.Fields(value)

	var defaults []string

	for index, flag := range flags {
		if strings.HasPrefix(flag, "+") || strings.HasPrefix(flag, "-") {
			defaults = append(defaults, flag)
		}

		flags[index] = strings.TrimLeft(flag, "+-")
	}

	return flags, defaults
}

// Packages are the packages of the repositories, as "category/name", sorted: the directories of each category that
// the profiles/categories of any repository or /etc/portage/categories names. Portage passes over a directory whose
// name no package can have, as a copy that someone keeps in foo.old. It fails when one cannot be read.
func (s *Set) Packages() ([]string, error) {
	packages := map[string]bool{}

	locations := make([]string, len(s.repos))
	for index, item := range s.repos {
		locations[index] = item.Location
	}

	categories := Categories(s.root, locations)

	for _, item := range s.repos {
		for category := range categories {
			entries, err := s.readDir(item, category)
			if err != nil {
				return nil, err
			}

			for _, entry := range entries {
				if entry.IsDir() && atom.ValidName(entry.Name()) {
					packages[category+"/"+entry.Name()] = true
				}
			}
		}
	}

	return slices.Sorted(maps.Keys(packages)), nil
}

// Categories returns the shared set of package categories declared in profiles/categories
// across the given repositories, and in /etc/portage/categories, as Portage takes them. An
// overlay can use categories from its master.
func Categories(root *fsroot.Root, locations []string) map[string]bool {
	categories := map[string]bool{}

	files := append(make([]string, 0, len(locations)+1), userCategories)
	for _, location := range locations {
		files = append(files, path.Join(location, "profiles", "categories"))
	}

	for _, file := range files {
		content, err := root.ReadFile(file)
		if err != nil {
			continue
		}

		for line := range strings.Lines(string(content)) {
			if category := strings.TrimSpace(line); category != "" && !strings.HasPrefix(category, "#") {
				categories[category] = true
			}
		}
	}

	return categories
}
