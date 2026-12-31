package eclean

import (
	"context"
	"crypto/md5"  //nolint:gosec // Portage records MD5 and SHA1 of each binary package: they are checked, not trusted.
	"crypto/sha1" //nolint:gosec // See above.
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

// The problems that CheckPackages tells.
const (
	// ProblemMissing is an entry of the index whose binary package is gone.
	ProblemMissing = "missing"
	// ProblemUnindexed is a binary package that the index does not describe.
	ProblemUnindexed = "unindexed"
	// ProblemMisplaced is a binary package that the index does not describe, where Portage does not look for it:
	// emaint does not index it.
	ProblemMisplaced = "misplaced"
	// ProblemInvalid is a binary package that the index does not describe and that is not whole, such as one that a
	// full disk cut: emaint does not index it either.
	ProblemInvalid = "invalid"
	// ProblemOutdated is a binary package that the index describes with another size or time.
	ProblemOutdated = "outdated"
	// ProblemChecksum is a binary package whose checksum is not that of the index.
	ProblemChecksum = "checksum"
	// ProblemStray is a file of PKGDIR that is neither a binary package nor the index.
	ProblemStray = "stray"
	// ProblemIndex is an index that is missing, or compressed from another version.
	ProblemIndex = "index"
	// ProblemNested is a directory of PKGDIR with an index of its own, such as the tree of another binary host
	// copied there: Portage indexes none of its packages.
	ProblemNested = "nested"
)

// compressedIndex is the compressed copy of the index that FEATURES=compress-index keeps.
const compressedIndex = indexFile + ".gz"

// Problem is a file of PKGDIR, or an entry of its index, that is not as Portage keeps them.
type Problem struct {
	// Name is the path below PKGDIR.
	Name   string
	Kind   string
	Reason string
}

// PackageCheck is what CheckPackages found.
type PackageCheck struct {
	// Dir is PKGDIR.
	Dir      string
	Problems []Problem
	// Unread names the packages and directories that could not be checked.
	Unread []string
	// Packages counts the binary packages, and Entries the entries of the index.
	Packages int
	Entries  int
}

// CheckPackages checks the binary packages of PKGDIR against their index, as emaint binhost --check does: the
// entries of the index whose packages are gone, the packages that it does not describe or describes with another
// size or time, and the files that are neither; with checksums, also the checksums that the index records for
// each package, such as MD5 and SHA1.
func (s *System) CheckPackages(ctx context.Context, checksums bool) (PackageCheck, error) {
	pkgdir, err := s.dir("PKGDIR")
	if err != nil {
		return PackageCheck{}, err
	}

	check := PackageCheck{Dir: pkgdir, Problems: nil, Unread: nil, Packages: 0, Entries: 0}

	entries, err := s.root.ReadDir(pkgdir)
	if errors.Is(err, fs.ErrNotExist) {
		return check, nil
	}

	if err != nil {
		return check, fmt.Errorf("read the binary packages: %w", err)
	}

	// Without its entries, every package would seem not indexed.
	index, err := s.readIndex(pkgdir)
	if err != nil {
		return check, err
	}

	for _, records := range index {
		check.Entries += len(records)
	}

	nested := s.nestedTrees(pkgdir, entries)

	skipped, err := s.checkFiles(ctx, &check, index, nested, checksums)
	if err != nil {
		return check, err
	}

	err = s.checkIndex(&check)
	if err != nil {
		return check, err
	}

	s.checkMissing(&check, index, nested, skipped)

	slices.SortFunc(check.Problems, func(a, b Problem) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(check.Unread)

	return check, nil
}

// checkMissing checks the remaining entries against what the walk could not read. Name a skipped directory only
// when no package of the index already reports its error.
func (s *System) checkMissing(check *PackageCheck, index map[string][]map[string]string,
	nested map[string]bool, skipped map[string]error,
) {
	reported := map[string]bool{}

	for name := range index {
		top, _, below := strings.Cut(name, "/")
		if below && nested[top] {
			continue
		}

		dir, failure := skippedPath(name, skipped)
		if failure != nil {
			reported[dir] = true

			check.Unread = append(check.Unread, name+": "+failure.Error())

			continue
		}

		_, err := s.root.Lstat(path.Join(check.Dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			check.Unread = append(check.Unread, name+": "+err.Error())

			continue
		}

		check.Problems = append(check.Problems, Problem{
			Name: name, Kind: ProblemMissing, Reason: "the index names it, but there is no such file",
		})
	}

	for name, err := range skipped {
		if !reported[name] {
			check.Unread = append(check.Unread, name+": "+err.Error())
		}
	}
}

// A directory may allow looking up a known name even when it cannot be listed.
func skippedPath(name string, skipped map[string]error) (string, error) {
	for dir := range fsroot.Up(name) {
		err := skipped[dir]
		if err != nil {
			return dir, err
		}
	}

	return "", nil
}

// checkFiles removes the entries it checked from index and returns the paths it could not inspect.
func (s *System) checkFiles(ctx context.Context, check *PackageCheck, index map[string][]map[string]string,
	nested map[string]bool, checksums bool,
) (map[string]error, error) {
	skipped := map[string]error{}
	held := map[string]int{}

	files := s.root.FilesWithErrors(check.Dir, func(name string, err error) { skipped[name] = err })
	for name, info := range files {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("read the binary packages: %w", err)
		}

		top, _, below := strings.Cut(name, "/")

		switch {
		case below && nested[top]:
			if isBinary(name) {
				held[top]++
			}
		case name == indexFile || name == compressedIndex:
			continue
		case !isBinary(name):
			check.Problems = append(check.Problems, Problem{
				Name: name, Kind: ProblemStray, Reason: "neither a binary package nor the index",
			})
		default:
			check.Packages++
			s.checkPackage(check, binaryFile{name: name, size: info.Size(), mtime: info.ModTime().Unix(), freed: 0},
				index[name], checksums)
			delete(index, name)
		}
	}

	for dir := range nested {
		packages := strconv.Itoa(held[dir]) + " binary packages"
		if held[dir] == 1 {
			packages = "1 binary package"
		}

		check.Problems = append(check.Problems, Problem{
			Name: dir, Kind: ProblemNested, Reason: "a tree with its own index and " + packages + ", as another " +
				"binary host copied here: Portage indexes none of them, as they lie outside the directories of " +
				"their categories",
		})
	}

	return skipped, nil
}

// nestedTrees are the directories at the top of pkgdir, whose entries are given, that hold an index of their own:
// the trees of other binary hosts, copied there. Portage looks for a binary package in the directory of its
// category, and indexes none of theirs.
func (s *System) nestedTrees(pkgdir string, entries []fs.DirEntry) map[string]bool {
	nested := map[string]bool{}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		info, err := s.root.Lstat(path.Join(pkgdir, entry.Name(), indexFile))
		if err == nil && info.Mode().IsRegular() {
			nested[entry.Name()] = true
		}
	}

	return nested
}

// checkPackage checks a binary package against the entries of the index for its path.
func (s *System) checkPackage(check *PackageCheck, file binaryFile, entries []map[string]string, checksums bool) {
	if len(entries) == 0 {
		problem := Problem{Name: file.name, Kind: ProblemUnindexed, Reason: "the index does not describe it"}

		_, err := s.describe(check.Dir, file, nil)

		switch {
		case errors.Is(err, errMisplaced):
			problem.Kind, problem.Reason = ProblemMisplaced, err.Error()
		case errors.Is(err, errXpak), errors.Is(err, atom.ErrInvalid):
			problem.Kind = ProblemInvalid
			problem.Reason = "not a valid binary package, which Portage does not index: " + err.Error()
		case err != nil && !errors.Is(err, errUnread):
			check.Unread = append(check.Unread, file.name+": "+err.Error())

			return
		}

		check.Problems = append(check.Problems, problem)

		return
	}

	for _, entry := range entries {
		if !file.describedBy(entry) {
			continue
		}

		if checksums {
			s.checkSums(check, path.Join(check.Dir, file.name), file.name, entry)
		}

		return
	}

	check.Problems = append(check.Problems, Problem{
		Name: file.name, Kind: ProblemOutdated, Reason: "the index describes another file: of " + entries[0][sizeKey] +
			" bytes and time " + entries[0][mtimeKey] + ", where this one has " + strconv.FormatInt(file.size, 10) +
			" bytes and time " + strconv.FormatInt(file.mtime, 10),
	})
}

// checkSums computes the checksums of the binary package at name, whose path below PKGDIR is short, that its
// entry of the index records.
func (s *System) checkSums(check *PackageCheck, name, short string, entry map[string]string) {
	type checksum struct {
		sum hash.Hash
		key string
	}

	// Keep the report in key order even when the index lists the checksums in a different order.
	algorithms := [...]struct {
		newHash func() hash.Hash
		key     string
	}{
		{md5.New, "MD5"},
		{sha1.New, "SHA1"},
		{sha256.New, "SHA256"},
		{sha512.New, "SHA512"},
	}

	sums := make([]checksum, 0, len(algorithms))
	writers := make([]io.Writer, 0, len(algorithms))

	for _, algorithm := range algorithms {
		if entry[algorithm.key] != "" {
			sum := algorithm.newHash()
			sums = append(sums, checksum{sum: sum, key: algorithm.key})
			writers = append(writers, sum)
		}
	}

	if len(sums) == 0 {
		return
	}

	file, err := s.root.Open(name)
	if err != nil {
		check.Unread = append(check.Unread, short+": "+err.Error())

		return
	}

	_, err = io.Copy(io.MultiWriter(writers...), file)

	err = errors.Join(err, file.Close())
	if err != nil {
		check.Unread = append(check.Unread, short+": "+err.Error())

		return
	}

	for _, item := range sums {
		if got := hex.EncodeToString(item.sum.Sum(nil)); !strings.EqualFold(got, entry[item.key]) {
			check.Problems = append(check.Problems, Problem{
				Name: short, Kind: ProblemChecksum, Reason: "its " + item.key + " is " + got +
					", where the index records " + entry[item.key],
			})
		}
	}
}

// Portage follows links to the two indexes, even though it skips links to binary packages.
func (s *System) checkIndex(check *PackageCheck) error {
	index, err := s.root.Stat(path.Join(check.Dir, indexFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check the index: %w", err)
	}

	compressed, err := s.root.Stat(path.Join(check.Dir, compressedIndex))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check the compressed index: %w", err)
	}

	switch {
	case index == nil && (check.Packages > 0 || compressed != nil):
		check.Problems = append(check.Problems, Problem{
			Name: indexFile, Kind: ProblemIndex, Reason: "there is no index of the binary packages",
		})
	// Portage sets the time of both to the same second, as emaint binhost --check expects.
	case index != nil && compressed != nil && index.ModTime().Unix() != compressed.ModTime().Unix():
		check.Problems = append(check.Problems, Problem{
			Name: compressedIndex, Kind: ProblemIndex, Reason: "it was not written with " + indexFile +
				": binary hosts that read it get another index",
		})
	}

	return nil
}
