package vdb

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/inode64/glus/pkgdb"
)

const (
	// maxLineSize bounds one CONTENTS line, so a corrupt file cannot grow the buffer without limit.
	maxLineSize = 1 << 20
	// oldMTimeField is the position of the modification time in the stat tuple old Portage versions wrote.
	oldMTimeField = 8
	symArrow      = " -> "
	decimal       = 10
)

// ErrMalformed reports a CONTENTS line that does not follow the format.
var ErrMalformed = errors.New("malformed CONTENTS line")

// ParseContentsLine parses one CONTENTS line, without its newline:
//
//	dir|dev|fif <path>
//	obj <path> <md5> <mtime>
//	sym <path> -> <target> <mtime>
//
// Paths may contain spaces, so the fields at the end of a line are taken first. A symbolic link written by old
// Portage versions ends in a stat tuple instead of the modification time.
func ParseContentsLine(line string) (pkgdb.Entry, error) {
	keyword, rest, found := strings.Cut(line, " ")
	// Portage takes a NUL byte for corruption too: a write that did not end may leave a run of them.
	if !found || strings.Contains(rest, "\x00") {
		return pkgdb.Entry{}, malformed(line)
	}

	var (
		entry pkgdb.Entry
		err   error
	)

	switch keyword {
	case "dir":
		entry = pkgdb.Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: pkgdb.Dir}
	case "dev":
		entry = pkgdb.Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: pkgdb.Dev}
	case "fif":
		entry = pkgdb.Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: pkgdb.Fif}
	case "obj":
		entry, err = parseObj(rest)
	case "sym":
		entry, err = parseSym(rest)
	default:
		err = ErrMalformed
	}

	if err != nil || !strings.HasPrefix(entry.Path, "/") {
		return pkgdb.Entry{}, malformed(line)
	}

	return entry, nil
}

func parseObj(rest string) (pkgdb.Entry, error) {
	withMD5, mtimeText, found := strings.CutLast(rest, " ")
	if !found {
		return pkgdb.Entry{}, ErrMalformed
	}

	objPath, md5, found := strings.CutLast(withMD5, " ")
	if !found || md5 == "" {
		return pkgdb.Entry{}, ErrMalformed
	}

	mtime, err := parseMTime(mtimeText)
	if err != nil {
		return pkgdb.Entry{}, err
	}

	return pkgdb.Entry{Path: objPath, Target: "", MD5: md5, MTime: mtime, Type: pkgdb.Obj}, nil
}

func parseSym(rest string) (pkgdb.Entry, error) {
	link, mtime, err := cutSymMTime(rest)
	if err != nil {
		return pkgdb.Entry{}, err
	}

	// Like Portage, a name that itself contains " -> " belongs to the link, not to its target.
	linkPath, target, found := strings.CutLast(link, symArrow)
	if !found || target == "" {
		return pkgdb.Entry{}, ErrMalformed
	}

	return pkgdb.Entry{Path: linkPath, Target: target, MD5: "", MTime: mtime, Type: pkgdb.Sym}, nil
}

// cutSymMTime separates the modification time, or the stat tuple of old Portage versions, from a sym entry.
func cutSymMTime(rest string) (string, int64, error) {
	link, mtimeText, found := strings.CutLast(rest, " ")
	if !found {
		return "", 0, ErrMalformed
	}

	mtime, err := parseMTime(mtimeText)
	if err == nil {
		return link, mtime, nil
	}

	if !strings.HasSuffix(rest, ")") {
		return "", 0, ErrMalformed
	}

	link, tuple, found := strings.CutLast(rest, " (")
	if !found {
		return "", 0, ErrMalformed
	}

	fields := strings.Split(strings.TrimSuffix(tuple, ")"), ", ")
	if len(fields) <= oldMTimeField {
		return "", 0, ErrMalformed
	}

	mtime, err = parseMTime(strings.TrimSuffix(fields[oldMTimeField], "L"))

	return link, mtime, err
}

func parseMTime(text string) (int64, error) {
	if text == "" || strings.Trim(text, "0123456789") != "" {
		return 0, ErrMalformed
	}

	mtime, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, ErrMalformed
	}

	return mtime, nil
}

func malformed(line string) error {
	return fmt.Errorf("%w: %q", ErrMalformed, line)
}

// AppendContentsLine appends entry as a CONTENTS line, without a newline, in the format Portage writes today.
func AppendContentsLine(dst []byte, entry pkgdb.Entry) []byte {
	dst = append(dst, entry.Type.String()...)
	dst = append(dst, ' ')
	dst = append(dst, entry.Path...)

	switch entry.Type {
	case pkgdb.Obj:
		dst = append(dst, ' ')
		dst = append(dst, entry.MD5...)
		dst = append(dst, ' ')
		dst = strconv.AppendInt(dst, entry.MTime, decimal)
	case pkgdb.Sym:
		dst = append(dst, symArrow...)
		dst = append(dst, entry.Target...)
		dst = append(dst, ' ')
		dst = strconv.AppendInt(dst, entry.MTime, decimal)
	case pkgdb.Dir, pkgdb.Dev, pkgdb.Fif:
	}

	return dst
}

// ReadContents calls visit for every well-formed entry of a CONTENTS file and returns how many lines it skipped
// as malformed, a last line without its newline among them: Portage ends every line with one, so that line is cut,
// however it reads, and those after it are missing. Empty lines are ignored. A read error, a line longer than 1 MiB
// or an error from visit stops it.
func ReadContents(r io.Reader, visit func(pkgdb.Entry) error) (int, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineSize)
	scanner.Split(scanWholeLines)

	skipped := 0

	for scanner.Scan() {
		line, whole := strings.CutSuffix(scanner.Text(), "\n")

		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}

		entry, err := ParseContentsLine(line)
		if err != nil || !whole {
			skipped++

			continue
		}

		err = visit(entry)
		if err != nil {
			return skipped, err
		}
	}

	err := scanner.Err()
	if err != nil {
		return skipped, fmt.Errorf("read CONTENTS: %w", err)
	}

	return skipped, nil
}

// scanWholeLines is bufio.ScanLines, but keeps the newline of each line, which tells a last line that lacks it.
func scanWholeLines(data []byte, atEOF bool) (int, []byte, error) {
	end := bytes.IndexByte(data, '\n') + 1

	switch {
	case end > 0:
		return end, data[:end], nil
	case atEOF && len(data) > 0:
		return len(data), data, nil
	default:
		return 0, nil, nil
	}
}
