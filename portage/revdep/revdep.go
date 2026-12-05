// Package revdep finds the installed programs and libraries that need a library the system no longer has, as
// revdep-rebuild of gentoolkit does, and the packages that installed them, to build them again.
package revdep

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
)

// ConfDir holds the settings of revdep-rebuild that packages install, such as the directories of /opt to search.
const ConfDir = "/etc/revdep-rebuild"

var (
	// dependencyLibs is the line of a libtool archive that names the libraries it links to.
	dependencyLibs = regexp.MustCompile(`^dependency_libs='([^']+)'`)
	// libraryName is the name by which libtool links to a library: "libfoo" of /usr/lib64/libfoo.so.1.
	libraryName = regexp.MustCompile(`^.+/(.+)\.(?:so|la|a)(?:\..+)?`)
)

// Options add to the settings that the system keeps in ConfDir, as the variables of revdep-rebuild do.
type Options struct {
	// SearchDirs, SearchDirsMask and LibraryMask are SEARCH_DIRS, SEARCH_DIRS_MASK and LD_LIBRARY_MASK: directories
	// to search, directories to leave out, and libraries and files that need not be found.
	SearchDirs     string
	SearchDirsMask string
	LibraryMask    string
}

// Broken is a file that needs what the system does not have.
type Broken struct {
	// Path is the file, spelled like vdb.Canonical.
	Path string
	// Missing are the libraries that a program or library needs and no library of its class, 32 or 64 bits,
	// provides, or what a libtool archive links to and is not on the system, sorted.
	Missing []string
}

// Find finds the broken programs, libraries and libtool archives of the tree, sorted by path.
func Find(ctx context.Context, root *fsroot.Root, opts Options) ([]Broken, error) {
	search := newSearch(root, opts)

	found, err := search.collect(ctx)
	if err != nil {
		return nil, err
	}

	// Each file once, however many directories lead to it.
	reals := map[string]struct{}{}
	for name := range found.files {
		reals[vdb.Canonical(root, name)] = struct{}{}
	}

	objects, err := search.scan(ctx, slices.Sorted(maps.Keys(reals)))
	if err != nil {
		return nil, err
	}

	missing := search.brokenObjects(objects)
	for name, needs := range search.brokenArchives(found) {
		missing[name] = append(missing[name], needs...)
	}

	broken := make([]Broken, 0, len(missing))
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		needs := slices.Sorted(slices.Values(missing[name]))
		broken = append(broken, Broken{Path: name, Missing: slices.Compact(needs)})
	}

	return broken, nil
}

// brokenArchives are what each libtool archive links to and is not on the system, by its path: a library linked
// with -l, a library or an archive linked by its path.
func (s *search) brokenArchives(found *collected) map[string][]string {
	names := map[string]struct{}{}

	for name := range found.libraries {
		if match := libraryName.FindStringSubmatch(name); match != nil {
			names[match[1]] = struct{}{}
		}
	}

	broken := map[string][]string{}

	for archive := range found.archives {
		for _, dependency := range s.dependencies(archive) {
			_, named := names["lib"+strings.TrimPrefix(dependency, "-l")]
			_, library := found.libraries[dependency]
			_, other := found.archives[dependency]

			if strings.HasPrefix(dependency, "-l") && named || library || other {
				continue
			}

			name := vdb.Canonical(s.root, archive)
			broken[name] = append(broken[name], dependency)
		}
	}

	return broken
}

// dependencies are the words of the dependency_libs of a libtool archive, but for the directories that it adds to
// the search.
func (s *search) dependencies(archive string) []string {
	data, err := s.root.ReadFile(archive)
	if err != nil {
		return nil
	}

	var words []string

	for line := range strings.Lines(string(data)) {
		match := dependencyLibs.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}

		for word := range strings.FieldsSeq(match[1]) {
			if !strings.HasPrefix(word, "-L") && !strings.HasPrefix(word, "-R") {
				words = append(words, word)
			}
		}
	}

	return words
}
