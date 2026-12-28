package eclean

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// gitCheckouts is the directory of DISTDIR that holds the checkouts of git-r3.
const gitCheckouts = "git3-src"

// arrayElement is an element of a bash array, as ([0]="/path" [1]="/path") has two. bash escapes some characters with
// a backslash, such as $.
var arrayElement = regexp.MustCompile(`\[\d+\]="((?:[^"\\]|\\.)*)"`)

// Distfiles are the files of DISTDIR that no installed package fetches, nor any version of a package that excl
// keeps, and the checkouts of its git3-src that no installed live package keeps, as eclean --deep distfiles finds
// them. A file that a pattern of excl names, or that looks like one of a package that excl keeps, stays. It fails when
// it cannot tell what one of those packages needs: any file may be of it.
func (s *System) Distfiles(ctx context.Context, excl *Exclusions) ([]File, error) {
	distdir, err := s.dir("DISTDIR")
	if err != nil {
		return nil, err
	}

	entries, err := s.root.ReadDir(distdir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("list the distfiles: %w", err)
	}

	fetched, names, err := s.fetched(ctx, excl)
	if err != nil {
		return nil, err
	}

	var unneeded []File

	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || excl.KeepsFile(name) || keptByName(name, names) {
			continue
		}

		info, infoErr := entry.Info()
		if _, needed := fetched[name]; needed || infoErr != nil {
			continue
		}

		unneeded = append(unneeded, File{Base: distdir, Name: name, Package: "", Size: freed(info), Directory: false})
	}

	checkouts, err := s.oldCheckouts(distdir)
	if err != nil {
		return nil, err
	}

	return append(unneeded, checkouts...), nil
}

// fetched are the names of the distfiles that the installed packages fetch, and all the versions of the packages
// that excl keeps; and the names of those packages.
func (s *System) fetched(ctx context.Context, excl *Exclusions) (map[string]struct{}, map[string]struct{}, error) {
	files := map[string]struct{}{}
	ebuilds := map[string][]repo.Ebuild{}

	for _, pkg := range s.installed {
		err := ctx.Err()
		if err != nil {
			return nil, nil, fmt.Errorf("find the distfiles: %w", err)
		}

		srcURI, err := s.installedSrcURI(pkg, ebuilds)
		if err != nil {
			return nil, nil, err
		}

		addDistfiles(files, srcURI)
	}

	kept, names, err := excl.keptPackages(s.root, s.repos)
	if err != nil {
		return nil, nil, err
	}

	for cp := range kept {
		for _, ebuild := range s.ebuilds(cp, ebuilds) {
			addDistfiles(files, ebuild.SrcURI)
		}

		err = s.addManifests(files, cp)
		if err != nil {
			return nil, nil, err
		}
	}

	return files, names, nil
}

// addManifests adds to files the names of the distfiles that the Manifests of cp list: nothing else tells what an
// ebuild without metadata fetches, as those of a local overlay without a cache.
func (s *System) addManifests(files map[string]struct{}, cp string) error {
	for _, item := range s.repos.Repos() {
		data, err := s.root.ReadFile(path.Join(item.Location, cp, "Manifest"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("find the distfiles: %w", err)
		}

		for line := range strings.Lines(string(data)) {
			// DIST foo-1.tar.gz 1024 BLAKE2B ... SHA512 ...
			words := strings.Fields(line)
			if len(words) > 1 && words[0] == "DIST" {
				files[words[1]] = struct{}{}
			}
		}
	}

	return nil
}

// installedSrcURI is the SRC_URI of an installed package: that of its ebuild in the repository of highest
// priority that has one, else that of the environment that Portage saved when it installed it. When a repository has
// the version without metadata of its content, as a local overlay may, it is both: the entry of another content, or of
// another repository, does not tell what the installed one fetched.
func (s *System) installedSrcURI(pkg vdb.Package, ebuilds map[string][]repo.Ebuild) (string, error) {
	var uris []string

	stale := false

	for _, ebuild := range s.ebuilds(pkg.CPV.CP(), ebuilds) {
		if ebuild.CPV == pkg.CPV {
			uris = append(uris, ebuild.SrcURI)
			stale = stale || ebuild.Stale
		}
	}

	if len(uris) > 0 && !stale {
		return uris[0], nil
	}

	saved, err := s.saved(pkg, "SRC_URI")

	return strings.Join(append(uris, saved), " "), err
}

// saved is the variable name of the environment that Portage saved when it installed pkg: empty without one, as when
// the package was removed since.
func (s *System) saved(pkg vdb.Package, name string) (string, error) {
	values, err := s.db.Environment(pkg, name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("find the distfiles: %w", err)
	}

	return values[name], nil
}

// ebuilds are those of the package name in every repository, which read reads once. One without metadata comes last, as
// stale and without SRC_URI.
func (s *System) ebuilds(name string, read map[string][]repo.Ebuild) []repo.Ebuild {
	if found, ok := read[name]; ok {
		return found
	}

	found, errs := s.repos.Ebuilds(name)

	for _, err := range errs {
		if unread, isEbuild := errors.AsType[*repo.EbuildError](err); isEbuild {
			var ebuild repo.Ebuild

			ebuild.CPV, ebuild.Stale = unread.CPV, true
			found = append(found, ebuild)
		}
	}

	read[name] = found

	return found
}

// addDistfiles adds to files the names of those that srcURI fetches: the name after "->", else the last part of
// the URI. The words of USE conditionals add names of no file.
func addDistfiles(files map[string]struct{}, srcURI string) {
	words := strings.Fields(srcURI)
	for index := 0; index < len(words); index++ {
		name := words[index]
		if index+2 < len(words) && words[index+1] == "->" {
			name = words[index+2]
			index += 2
		}

		files[name[strings.LastIndex(name, "/")+1:]] = struct{}{}
	}
}

// oldCheckouts are the checkouts of DISTDIR/git3-src that no installed live package keeps.
func (s *System) oldCheckouts(distdir string) ([]File, error) {
	entries, err := s.root.ReadDir(path.Join(distdir, gitCheckouts))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("list the checkouts: %w", err)
	}

	kept, err := s.liveCheckouts()
	if err != nil {
		return nil, err
	}

	var old []File

	for _, entry := range entries {
		name := path.Join(gitCheckouts, entry.Name())
		if _, live := kept[entry.Name()]; entry.IsDir() && !live {
			old = append(old, File{
				Base: distdir, Name: name, Package: "", Size: s.treeSize(path.Join(distdir, name)), Directory: true,
			})
		}
	}

	return old, nil
}

// liveCheckouts are the names of the checkouts that the installed live packages keep, those of their EVCS_STORE_DIRS:
// Portage records them in DISTDIR as it was then, with its links resolved.
func (s *System) liveCheckouts() (map[string]struct{}, error) {
	kept := map[string]struct{}{}

	for _, pkg := range s.installed {
		if !slices.Contains(strings.Fields(s.db.Var(pkg, "PROPERTIES")), "live") {
			continue
		}

		dirs, err := s.saved(pkg, "EVCS_STORE_DIRS")
		if err != nil {
			return nil, err
		}

		for _, element := range arrayElement.FindAllStringSubmatch(dirs, -1) {
			kept[path.Base(strings.ReplaceAll(element[1], `\`, ""))] = struct{}{}
		}
	}

	return kept, nil
}
