package vdb

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// EntryType is the kind of path a CONTENTS line records.
type EntryType uint8

// Entry types of a CONTENTS file.
const (
	Dir EntryType = iota + 1
	Obj
	Sym
	Dev
	Fif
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

// Entry is one line of a CONTENTS file. Paths are bytes as Portage recorded them, which need not be UTF-8.
type Entry struct {
	Path string
	// Target is the target of a symbolic link as recorded.
	Target string
	// MD5 is the checksum of a regular file.
	MD5 string
	// MTime is the modification time of a regular file or a symbolic link, in seconds.
	MTime int64
	Type  EntryType
}

// String is the keyword of the entry type.
func (t EntryType) String() string {
	keyword, _ := t.names()

	return keyword
}

// Kind names the kind of file that the entry type records, such as "a directory".
func (t EntryType) Kind() string {
	_, kind := t.names()

	return kind
}

// names are the keyword of the entry type and the kind of file that it records.
func (t EntryType) names() (string, string) {
	switch t {
	case Dir:
		return "dir", "a directory"
	case Obj:
		return "obj", "a file"
	case Sym:
		return "sym", "a symbolic link"
	case Dev:
		return "dev", "a device"
	case Fif:
		return "fif", "a FIFO"
	default:
		return "unknown", "an unknown kind of file"
	}
}

// ParseContentsLine parses one CONTENTS line, without its newline:
//
//	dir|dev|fif <path>
//	obj <path> <md5> <mtime>
//	sym <path> -> <target> <mtime>
//
// Paths may contain spaces, so the fields at the end of a line are taken first. A symbolic link written by old
// Portage versions ends in a stat tuple instead of the modification time.
func ParseContentsLine(line string) (Entry, error) {
	keyword, rest, found := strings.Cut(line, " ")
	if !found {
		return Entry{}, malformed(line)
	}

	var (
		entry Entry
		err   error
	)

	switch keyword {
	case "dir":
		entry = Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: Dir}
	case "dev":
		entry = Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: Dev}
	case "fif":
		entry = Entry{Path: rest, Target: "", MD5: "", MTime: 0, Type: Fif}
	case "obj":
		entry, err = parseObj(rest)
	case "sym":
		entry, err = parseSym(rest)
	default:
		err = ErrMalformed
	}

	if err != nil || !strings.HasPrefix(entry.Path, "/") {
		return Entry{}, malformed(line)
	}

	return entry, nil
}

func parseObj(rest string) (Entry, error) {
	withMD5, mtimeText, found := strings.CutLast(rest, " ")
	if !found {
		return Entry{}, ErrMalformed
	}

	objPath, md5, found := strings.CutLast(withMD5, " ")
	if !found || md5 == "" {
		return Entry{}, ErrMalformed
	}

	mtime, err := parseMTime(mtimeText)
	if err != nil {
		return Entry{}, err
	}

	return Entry{Path: objPath, Target: "", MD5: md5, MTime: mtime, Type: Obj}, nil
}

func parseSym(rest string) (Entry, error) {
	link, mtime, err := cutSymMTime(rest)
	if err != nil {
		return Entry{}, err
	}

	// Like Portage, a name that itself contains " -> " belongs to the link, not to its target.
	linkPath, target, found := strings.CutLast(link, symArrow)
	if !found || target == "" {
		return Entry{}, ErrMalformed
	}

	return Entry{Path: linkPath, Target: target, MD5: "", MTime: mtime, Type: Sym}, nil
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
func AppendContentsLine(dst []byte, entry Entry) []byte {
	dst = append(dst, entry.Type.String()...)
	dst = append(dst, ' ')
	dst = append(dst, entry.Path...)

	switch entry.Type {
	case Obj:
		dst = append(dst, ' ')
		dst = append(dst, entry.MD5...)
		dst = append(dst, ' ')
		dst = strconv.AppendInt(dst, entry.MTime, decimal)
	case Sym:
		dst = append(dst, symArrow...)
		dst = append(dst, entry.Target...)
		dst = append(dst, ' ')
		dst = strconv.AppendInt(dst, entry.MTime, decimal)
	case Dir, Dev, Fif:
	}

	return dst
}

// ReadContents calls visit for every well-formed entry of a CONTENTS file and returns how many lines it skipped
// as malformed. Empty lines are ignored. A read error, a line longer than 1 MiB or an error from visit stops it.
func ReadContents(r io.Reader, visit func(Entry) error) (int, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineSize)

	skipped := 0

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		entry, err := ParseContentsLine(line)
		if err != nil {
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
