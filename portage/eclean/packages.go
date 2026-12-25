package eclean

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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

// errMisplaced reports a binary package that the index does not describe, where Portage does not look for it: it
// leaves the package out of the index, and eclean out of what it removes.
var errMisplaced = errors.New("the index does not describe it, and Portage does not index it there, outside the " +
	"directory of its category or under another name than its version")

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

	files, nested, err := s.binaryFiles(ctx, pkgdir)
	if err != nil {
		return nil, nil, err
	}

	var (
		unneeded []File
		warnings []string
	)

	// Without an index that can be read, each package is read itself, and one of the gpkg format kept.
	index, err := s.readIndex(pkgdir)
	if err != nil {
		warnings = append(warnings, err.Error()+": each binary package is read itself")
	}

	built := map[atom.CPV]string{}

	for _, pkg := range s.installed {
		built[pkg.CPV] = s.db.Var(pkg, "BUILD_TIME")
	}

	for _, dir := range nested {
		warnings = append(warnings, path.Join(pkgdir, dir)+" kept: a tree with its own index, as another binary "+
			"host copied here")
	}

	for _, file := range files {
		err = ctx.Err()
		if err != nil {
			return nil, nil, fmt.Errorf("read the binary packages: %w", err)
		}

		found, err := s.describe(pkgdir, file, index)

		switch {
		case errors.Is(err, errXpak), errors.Is(err, atom.ErrInvalid):
			warnings = append(warnings, path.Join(pkgdir, file.name)+" is not a valid binary package: "+err.Error())
			unneeded = append(unneeded, File{
				Base: pkgdir, Name: file.name, Package: "", Size: file.freed, Directory: false,
			})
		case err != nil:
			warnings = append(warnings, path.Join(pkgdir, file.name)+" kept: "+err.Error())
		case excl.Keeps(found.cpv.CP()):
		case found.isBuildOf(built):
		default:
			unneeded = append(unneeded, File{
				Base: pkgdir, Name: file.name, Package: found.cpv.CP(), Size: file.freed, Directory: false,
			})
			unneeded = append(unneeded, s.debugTarball(found)...)
		}
	}

	return unneeded, warnings, nil
}

// isBuildOf tells whether the package is, or may be, the build of an installed version: built at the same time, or at
// any when the database of installed packages does not tell that of the version.
func (b binpkg) isBuildOf(built map[atom.CPV]string) bool {
	buildTime, installed := built[b.cpv]

	return installed && (buildTime == "" || buildTime == b.buildTime)
}

// binaryFiles are the binary packages below pkgdir, sorted by their paths below it, without following links to
// directories; and the nested trees, whose packages it leaves out: eclean sees the packages that Portage indexes,
// and Portage indexes none of theirs.
func (s *System) binaryFiles(ctx context.Context, pkgdir string) ([]binaryFile, []string, error) {
	// Without PKGDIR there is nothing to clean; a directory below it that cannot be read is left out.
	entries, err := s.root.ReadDir(pkgdir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, fmt.Errorf("find the binary packages: %w", err)
	}

	nested := s.nestedTrees(pkgdir, entries)

	var found []binaryFile

	for name, info := range s.root.Files(pkgdir) {
		err = ctx.Err()
		if err != nil {
			return nil, nil, fmt.Errorf("find the binary packages: %w", err)
		}

		if top, _, below := strings.Cut(name, "/"); isBinary(name) && (!below || !nested[top]) {
			found = append(found, binaryFile{
				name: name, size: info.Size(), mtime: info.ModTime().Unix(), freed: freed(info),
			})
		}
	}

	slices.SortFunc(found, func(a, b binaryFile) int { return strings.Compare(a.name, b.name) })

	return found, slices.Sorted(maps.Keys(nested)), nil
}

// describedBy tells whether entry of the index was written for the file: of its size and time, which Portage
// compares as numbers.
func (f binaryFile) describedBy(entry map[string]string) bool {
	mtime, mtimeErr := strconv.ParseInt(entry[mtimeKey], 10, 64)
	size, sizeErr := strconv.ParseInt(entry[sizeKey], 10, 64)

	return mtimeErr == nil && sizeErr == nil && mtime == f.mtime && size == f.size
}

// The names of the files of binary packages: xpak, in a .tbz2 or, with a build id, a .xpak, and gpkg.
const (
	tbz2Suffix = ".tbz2"
	xpakSuffix = ".xpak"
	gpkgSuffix = ".gpkg.tar"
)

// BinaryStem is the name of a binary package file without its suffix, as foo-1.2 for foo-1.2.gpkg.tar, and whether
// the name is one of a binary package. .gpkg.tar is tried first, as it ends in .tar.
func BinaryStem(name string) (string, bool) {
	for _, suffix := range []string{gpkgSuffix, tbz2Suffix, xpakSuffix} {
		if stem, cut := strings.CutSuffix(name, suffix); cut {
			return stem, true
		}
	}

	return "", false
}

// isBinary tells whether a file is named as a binary package.
func isBinary(name string) bool {
	_, binary := BinaryStem(name)

	return binary
}

// describe reads the version and the build of the binary package file, below pkgdir: from the entry of the index
// for its path, if it was written for this file, of this size and time, as Portage trusts it; else from the file.
func (s *System) describe(pkgdir string, file binaryFile, index map[string][]map[string]string) (binpkg, error) {
	for _, entry := range index[file.name] {
		if !file.describedBy(entry) {
			continue
		}

		cpv, err := atom.ParseCPV(entry[cpvKey])
		if err == nil {
			return builtAs(cpv, entry), nil
		}
	}

	if strings.HasSuffix(file.name, gpkgSuffix) {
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

	if !placed(file.name, cpv) {
		return binpkg{}, errMisplaced
	}

	return builtAs(cpv, metadata), nil
}

// builtAs is the binary package of cpv, built as fields tell: those of its entry in the index, or its own metadata.
func builtAs(cpv atom.CPV, fields map[string]string) binpkg {
	return binpkg{cpv: cpv, buildTime: fields[buildTimeKey], buildID: fields[buildIDKey]}
}

// placed tells whether Portage looks for the binary package of cpv at name, below PKGDIR, when the index does not
// describe it, as its _populate_local does: cat/pkg-1.tbz2, or All/pkg-1.tbz2 of old, and cat/pkg/pkg-1-2.xpak
// with a build id.
func placed(name string, cpv atom.CPV) bool {
	dir, base := path.Split(name)

	if build, found := strings.CutSuffix(base, xpakSuffix); found {
		build, found = strings.CutPrefix(build, cpv.PF()+"-")
		id, err := strconv.Atoi(build)

		return found && err == nil && id > 0 && strconv.Itoa(id) == build && dir == cpv.CP()+"/"
	}

	return base == cpv.PF()+tbz2Suffix && (dir == cpv.Category+"/" || dir == "All/")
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

	return []File{{Base: debugTarballs, Name: name, Package: found.cpv.CP(), Size: freed(info), Directory: false}}
}
