package eclean

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

// debugTarballs holds the debug information that FEATURES=packdebug keeps of each binary package.
const debugTarballs = "/usr/lib/debug/.tarball"

// errUnread reports a package of the gpkg format that the index does not describe: its metadata is compressed,
// with zstd by default, which glus does not read.
var errUnread = errors.New("the index does not describe it; emaint binhost --fix adds it")

// binaryFile is a binary package below PKGDIR: its path below it, its size and time, and what removing it frees.
type binaryFile struct {
	name  string
	size  int64
	mtime int64
	freed int64
}

// binpkg is what the cleaning reads of a binary package.
type binpkg struct {
	cpv       atom.CPV
	buildTime string
	buildID   string
}

// Packages are the binary packages of PKGDIR that are not the build of an installed version, but those of the
// packages that excl keeps, with their debug tarballs, and those that are not valid, as eclean --deep packages
// finds them. The warnings tell those that are not valid, and those that it cannot read and keeps.
func (s *System) Packages(ctx context.Context, excl *Exclusions) ([]File, []string, error) {
	pkgdir, err := s.dir("PKGDIR")
	if err != nil {
		return nil, nil, err
	}

	files, err := s.binaryFiles(ctx, pkgdir)
	if err != nil {
		return nil, nil, err
	}

	index := s.readIndex(pkgdir)
	built := map[atom.CPV]string{}

	for _, pkg := range s.installed {
		built[pkg.CPV] = s.db.Var(pkg, "BUILD_TIME")
	}

	var (
		unneeded []File
		warnings []string
	)

	for _, file := range files {
		found, err := s.describe(pkgdir, file, index)

		switch {
		case errors.Is(err, errUnread):
			warnings = append(warnings, path.Join(pkgdir, file.name)+" kept: "+err.Error())
		case err != nil:
			warnings = append(warnings, path.Join(pkgdir, file.name)+" is not a valid binary package: "+err.Error())
			unneeded = append(unneeded, File{Base: pkgdir, Name: file.name, Size: file.freed, Directory: false})
		case excl.Keeps(found.cpv.CP()):
		case found.isBuildOf(built):
		default:
			unneeded = append(unneeded, File{Base: pkgdir, Name: file.name, Size: file.freed, Directory: false})
			unneeded = append(unneeded, s.debugTarball(found)...)
		}
	}

	return unneeded, warnings, nil
}

// isBuildOf tells whether the package is the build of an installed version: built at the same time.
func (b binpkg) isBuildOf(built map[atom.CPV]string) bool {
	buildTime, installed := built[b.cpv]

	return installed && buildTime == b.buildTime
}

// binaryFiles are the binary packages below pkgdir, sorted by their paths below it, without following links to
// directories.
func (s *System) binaryFiles(ctx context.Context, pkgdir string) ([]binaryFile, error) {
	var found []binaryFile

	for pending := []string{"."}; len(pending) > 0; {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find the binary packages: %w", err)
		}

		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		entries, err := s.root.ReadDir(path.Join(pkgdir, dir))

		switch {
		case err == nil:
		case dir == "." && !errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("find the binary packages: %w", err)
		default:
			// Without PKGDIR there is nothing to clean; a directory below it that cannot be read is left out.
			continue
		}

		for _, entry := range entries {
			name := path.Join(dir, entry.Name())
			info, err := entry.Info()

			switch {
			case err != nil:
			case entry.IsDir():
				pending = append(pending, name)
			case info.Mode().IsRegular() && isBinary(name):
				found = append(found, binaryFile{
					name: name, size: info.Size(), mtime: info.ModTime().Unix(), freed: freed(info),
				})
			}
		}
	}

	slices.SortFunc(found, func(a, b binaryFile) int { return strings.Compare(a.name, b.name) })

	return found, nil
}

// isBinary tells whether a file is named as a binary package: xpak, in a .tbz2 or a .xpak, or gpkg.
func isBinary(name string) bool {
	return strings.HasSuffix(name, ".tbz2") || strings.HasSuffix(name, ".xpak") || strings.HasSuffix(name, ".gpkg.tar")
}

// describe reads the version and the build of the binary package file, below pkgdir: from the entry of the index
// for its path, if it was written for this file, of this size and time, as Portage trusts it; else from the file.
func (s *System) describe(pkgdir string, file binaryFile, index map[string][]map[string]string) (binpkg, error) {
	for _, entry := range index[file.name] {
		mtime, mtimeErr := strconv.ParseInt(entry["MTIME"], 10, 64)
		size, sizeErr := strconv.ParseInt(entry["SIZE"], 10, 64)

		if mtimeErr != nil || sizeErr != nil || mtime != file.mtime || size != file.size {
			continue
		}

		cpv, err := atom.ParseCPV(entry["CPV"])
		if err == nil {
			return binpkg{cpv: cpv, buildTime: entry["BUILD_TIME"], buildID: entry["BUILD_ID"]}, nil
		}
	}

	if strings.HasSuffix(file.name, ".gpkg.tar") {
		return binpkg{}, errUnread
	}

	metadata, err := s.readXpak(path.Join(pkgdir, file.name))
	if err != nil {
		return binpkg{}, err
	}

	cpv, err := atom.ParsePF(metadata["CATEGORY"], metadata["PF"])
	if err != nil {
		return binpkg{}, fmt.Errorf("%w", err)
	}

	return binpkg{cpv: cpv, buildTime: metadata["BUILD_TIME"], buildID: metadata["BUILD_ID"]}, nil
}

// debugTarball is the debug tarball of the package found, when there is one.
func (s *System) debugTarball(found binpkg) []File {
	name := found.cpv.PF()
	if found.buildID != "" {
		name += "-" + found.buildID
	}

	name = path.Join(found.cpv.CP(), name+"-debug.tar.xz")

	info, err := s.root.Lstat(path.Join(debugTarballs, name))
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}

	return []File{{Base: debugTarballs, Name: name, Size: freed(info), Directory: false}}
}
