package revdep

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// executable is any of the execute bits.
const executable = 0o111

// collected are the files that Find checks, by the paths it found them at.
type collected struct {
	// files are the programs and libraries, regular files, of both kinds of directories.
	files map[string]struct{}
	// libraries are those of the library directories, with the links to libraries: what libtool archives name.
	libraries map[string]struct{}
	// archives are the libtool archives.
	archives map[string]struct{}
}

// collect finds the programs of the program directories, and the programs, libraries and libtool archives of the
// library directories, as revdep-rebuild does: below them too, but not through a link to a directory.
func (s *search) collect(ctx context.Context) (*collected, error) {
	found := &collected{files: map[string]struct{}{}, libraries: map[string]struct{}{}, archives: map[string]struct{}{}}

	err := s.walk(ctx, s.libDirs, func(name string, info fs.FileInfo, link bool) {
		switch {
		case strings.HasSuffix(name, ".so") || strings.HasSuffix(name, ".a") || strings.Contains(name, ".so."):
			found.libraries[name] = struct{}{}
			if !link {
				found.files[name] = struct{}{}
			}
		case strings.HasSuffix(name, ".la"):
			found.archives[name] = struct{}{}
		case !link && info.Mode()&executable != 0:
			found.libraries[name] = struct{}{}
			found.files[name] = struct{}{}
		}
	})
	if err != nil {
		return nil, err
	}

	err = s.walk(ctx, s.binDirs, func(name string, info fs.FileInfo, link bool) {
		if !link && info.Mode()&executable != 0 {
			found.files[name] = struct{}{}
		}
	})

	return found, err
}

// walk calls visit for each regular file below dirs, or link to one, but for those that are masked. A directory
// that cannot be read is left out, as revdep-rebuild leaves it.
func (s *search) walk(ctx context.Context, dirs []string, visit func(name string, info fs.FileInfo, link bool)) error {
	pending := slices.Clone(dirs)
	seen := map[string]bool{}

	for len(pending) > 0 {
		err := ctx.Err()
		if err != nil {
			return fmt.Errorf("find broken files: %w", err)
		}

		dir := path.Clean(pending[len(pending)-1])
		pending = pending[:len(pending)-1]

		if !seen[dir] && !s.masked(dir) {
			seen[dir] = true
			pending = append(pending, s.visitDir(dir, visit)...)
		}
	}

	return nil
}

// visitDir calls visit for each regular file of dir, or link to one, but for those that are masked, and returns
// its directories, but for links to them.
func (s *search) visitDir(dir string, visit func(name string, info fs.FileInfo, link bool)) []string {
	entries, err := s.root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var subdirs []string

	for _, entry := range entries {
		name := path.Join(dir, entry.Name())
		if s.masked(name) || s.masked(entry.Name()) {
			continue
		}

		info, link := s.follow(name, entry)

		switch {
		case info == nil:
		case info.IsDir():
			if !link {
				subdirs = append(subdirs, name)
			}
		case info.Mode().IsRegular():
			visit(name, info, link)
		}
	}

	return subdirs
}
