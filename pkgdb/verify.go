package pkgdb

import (
	"context"
	"crypto/md5" //nolint:gosec // Portage and dpkg record MD5 checksums; they are compared, not trusted.
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/parallel"
)

// Change is how the tree differs from an entry.
type Change uint8

// Changes, each the first one that a check finds for an entry.
const (
	// Missing tells that nothing is at the path.
	Missing Change = iota + 1
	// WrongType tells that another kind of file is at the path, such as a directory where a file was recorded.
	WrongType
	// Checksum tells that the content of a file differs.
	Checksum
	// MTime tells that the content of a file is the recorded one, but not its modification time.
	MTime
	// Target tells that a symbolic link points elsewhere.
	Target
	// Unreadable tells that the path could not be checked.
	Unreadable
)

// String is the word that names the change.
func (c Change) String() string {
	switch c {
	case Missing:
		return "missing"
	case WrongType:
		return "type"
	case Checksum:
		return "checksum"
	case MTime:
		return "mtime"
	case Target:
		return "target"
	case Unreadable:
		return "unreadable"
	default:
		return "unknown"
	}
}

// Difference is an entry that the tree does not hold as recorded.
type Difference struct {
	// Found is what the tree holds instead, for messages: the kind of file, the link target or the error. It is
	// empty for a missing path and a changed checksum or modification time.
	Found string
	Entry Entry
	// Below counts, for a directory that is missing or another kind of file, the entries recorded below it, which
	// are missing with it and have no Difference of their own.
	Below  int
	Change Change
}

// VerifyOptions select what Verify compares.
type VerifyOptions struct {
	// Skip leaves an entry unchecked, such as one below CONFIG_PROTECT, or is nil.
	Skip func(Entry) bool
	// NoChecksum does not read files, and NoMTime does not compare their modification times.
	NoChecksum bool
	NoMTime    bool
}

// Verified is what Verify found in the entries of a package.
type Verified struct {
	Differences []Difference
	// Checked and Skipped count the entries, and Malformed the records that could not be read.
	Checked   int
	Skipped   int
	Malformed int
	// Unrecorded counts the regular files checked without a checksum, as the package manager recorded none for
	// them: dpkg records none for the packages built without md5sums.
	Unrecorded int
}

// Verifier compares the entries of the packages of a source with the tree.
type Verifier struct {
	source Source
	// reading holds a token for each entry that Verify is checking, which bounds the files read at once to the
	// processors, as many as qcheck checked one package at a time each.
	reading chan struct{}
}

// NewVerifier checks the packages of source.
func NewVerifier(source Source) *Verifier {
	return &Verifier{source: source, reading: make(chan struct{}, runtime.GOMAXPROCS(0))}
}

// Verify compares the entries that pkg recorded with the tree, as qcheck does: a path must exist, with the
// recorded kind; a file must keep its checksum and modification time, and a link its target. Unlike Portage's
// records of a file, those of a link keep a modification time that ldconfig and such tools change when they make
// it again, so only its target counts. A failure to read the records of pkg is an error; one to read an entry is
// a Difference.
func (v *Verifier) Verify(ctx context.Context, pkg Package, opts VerifyOptions) (Verified, error) {
	canceled := ctx.Err()
	if canceled != nil {
		return Verified{}, fmt.Errorf("verify %s: %w", pkg, canceled)
	}

	var (
		verified Verified
		entries  []Entry
	)

	malformed, err := v.source.Contents(pkg, func(entry Entry) error {
		if opts.Skip != nil && opts.Skip(entry) {
			verified.Skipped++
		} else {
			entries = append(entries, entry)
		}

		return nil
	})
	verified.Malformed = malformed

	checks := v.verifyEntries(ctx, entries, opts)

	canceled = ctx.Err()
	if canceled != nil {
		return Verified{}, fmt.Errorf("verify %s: %w", pkg, canceled)
	}

	verified.Unrecorded = unrecorded(entries, checks, opts)

	// Portage records a directory before what it holds; gone maps each recorded directory that is not one any
	// more to its Difference.
	gone := map[string]int{}

	for index, entry := range entries {
		verified.Checked++

		if below, isBelow := goneBelow(gone, entry.Path); isBelow {
			verified.Differences[below].Below++

			continue
		}

		if !checks[index].differs {
			continue
		}

		difference := checks[index].difference
		if entry.Type == Dir && (difference.Change == Missing || difference.Change == WrongType) {
			gone[entry.Path] = len(verified.Differences)
		}

		verified.Differences = append(verified.Differences, difference)
	}

	return verified, err
}

// entryCheck is what verifyEntry found for an entry.
type entryCheck struct {
	difference Difference
	differs    bool
}

// verifyEntries checks the entries at once, for the biggest packages spend their time in reading a few large
// files: one at a time, those of a single package would keep the rest of a run waiting. The reads of every package
// together stay within v.reading.
func (v *Verifier) verifyEntries(ctx context.Context, entries []Entry, opts VerifyOptions) []entryCheck {
	checks := make([]entryCheck, len(entries))

	parallel.Each(ctx, cap(v.reading), len(entries), func(index int) {
		v.reading <- struct{}{}

		checks[index].difference, checks[index].differs = v.verifyEntry(entries[index], opts)

		<-v.reading
	})

	return checks
}

// goneBelow returns the index of the Difference of the gone directory that name is below, if any.
func goneBelow(gone map[string]int, name string) (int, bool) {
	if len(gone) == 0 {
		return 0, false
	}

	for dir := path.Dir(name); dir != "/" && dir != "."; dir = path.Dir(dir) {
		index, found := gone[dir]
		if found {
			return index, true
		}
	}

	return 0, false
}

func (v *Verifier) verifyEntry(entry Entry, opts VerifyOptions) (Difference, bool) {
	root := v.source.Root()
	name := entryPath(root, entry)

	info, err := root.Lstat(name)

	switch {
	// A file where a directory of the path was recorded leaves nothing at the path either.
	case fsroot.Absent(err):
		return Difference{Found: "", Entry: entry, Below: 0, Change: Missing}, true
	case err != nil:
		return Difference{Found: err.Error(), Entry: entry, Below: 0, Change: Unreadable}, true
	case TypeOf(info.Mode()) != entry.Type:
		return Difference{Found: describeMode(info.Mode()), Entry: entry, Below: 0, Change: WrongType}, true
	}

	switch entry.Type {
	case Obj:
		return v.verifyFile(name, entry, info.ModTime().Unix(), opts)
	case Sym:
		target, err := root.Readlink(name)

		switch {
		case err != nil:
			return Difference{Found: err.Error(), Entry: entry, Below: 0, Change: Unreadable}, true
		case target != entry.Target:
			return Difference{Found: target, Entry: entry, Below: 0, Change: Target}, true
		}
	case Dir, Dev, Fif:
	}

	return Difference{}, false
}

// unrecorded counts the regular files that Verify compared with no checksum, as none was recorded. One that the
// checks did not find, as dpkg's list names an empty directory that is gone, was not compared.
func unrecorded(entries []Entry, checks []entryCheck, opts VerifyOptions) int {
	if opts.NoChecksum {
		return 0
	}

	files := 0

	for index, entry := range entries {
		check := checks[index]
		if entry.Type == Obj && entry.MD5 == "" &&
			(!check.differs || !slices.Contains([]Change{Missing, WrongType, Unreadable}, check.difference.Change)) {
			files++
		}
	}

	return files
}

// verifyFile compares a regular file: a changed content says more than a changed time, so it alone is told. A
// file whose checksum the package manager did not record, as dpkg records none for some packages, keeps whatever
// content it has.
func (v *Verifier) verifyFile(name string, entry Entry, mtime int64, opts VerifyOptions) (Difference, bool) {
	if !opts.NoChecksum && entry.MD5 != "" {
		sum, err := v.checksum(name)

		switch {
		case err != nil:
			return Difference{Found: err.Error(), Entry: entry, Below: 0, Change: Unreadable}, true
		case !strings.EqualFold(sum, entry.MD5):
			return Difference{Found: "", Entry: entry, Below: 0, Change: Checksum}, true
		}
	}

	if !opts.NoMTime && mtime != entry.MTime {
		return Difference{Found: "", Entry: entry, Below: 0, Change: MTime}, true
	}

	return Difference{}, false
}

func (v *Verifier) checksum(name string) (string, error) {
	return MD5(v.source.Root(), name)
}

// MD5 is the checksum of the file name of root, in hexadecimal, as the package managers record it.
func MD5(root *fsroot.Root, name string) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}

	hash := md5.New() //nolint:gosec // The checksum that Portage and dpkg record.

	_, err = io.Copy(hash, file)

	err = errors.Join(err, file.Close())
	if err != nil {
		return "", fmt.Errorf("read %s: %w", name, err)
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

// TypeOf is the entry type of a file of mode, or 0 for a kind that no entry records, a socket.
func TypeOf(mode fs.FileMode) EntryType {
	switch {
	case mode.IsDir():
		return Dir
	case mode.IsRegular():
		return Obj
	case mode&fs.ModeSymlink != 0:
		return Sym
	case mode&fs.ModeNamedPipe != 0:
		return Fif
	case mode&fs.ModeDevice != 0:
		return Dev
	default:
		return 0
	}
}

// describeMode names the kind of a file of mode.
func describeMode(mode fs.FileMode) string {
	kind := TypeOf(mode)
	if kind == 0 {
		return "a socket"
	}

	return kind.Kind()
}
