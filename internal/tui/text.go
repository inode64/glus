package tui

import (
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

// Escape sequences that style a line.
const (
	Reverse = "\x1b[7m"
	Bold    = "\x1b[1m"
	Red     = "\x1b[31m"
	Green   = "\x1b[32m"
	Yellow  = "\x1b[33m"
	Cyan    = "\x1b[36m"
	Plain   = "\x1b[0m"
)

const (
	// accountID is the field of the id in /etc/passwd and /etc/group.
	accountID = 2
	permBits  = 9
	ownerExec = 3
	groupExec = 6
	otherExec = 9
)

// Fit cuts text to width characters, and marks the cut, so that no line wraps on the terminal.
func Fit(text string, width int) string {
	if utf8.RuneCountInString(text) <= width {
		return text
	}

	if width < 1 {
		return ""
	}

	return string([]rune(text)[:width-1]) + "…"
}

// Header is the first line of a screen: text in reverse video, cut to width.
func Header(text string, width int) string {
	return Reverse + Fit(text, width) + Plain
}

// Highlight is the row of a list under the cursor: text cut to width, in reverse video and in style, a colour or
// nothing, across the whole width.
func Highlight(style, text string, width int) string {
	text = Fit(text, width)

	return Reverse + style + text + strings.Repeat(" ", max(width-utf8.RuneCountInString(text), 0)) + Plain
}

// LsMode writes a mode as ls -l does, rather than as fs.FileMode.String: "lrwxrwxrwx", "-rwsr-xr-x", "drwxrwxrwt".
func LsMode(mode fs.FileMode) string {
	kind := byte('-')

	switch {
	case mode&fs.ModeDir != 0:
		kind = 'd'
	case mode&fs.ModeSymlink != 0:
		kind = 'l'
	case mode&fs.ModeNamedPipe != 0:
		kind = 'p'
	case mode&fs.ModeSocket != 0:
		kind = 's'
	case mode&fs.ModeCharDevice != 0:
		kind = 'c'
	case mode&fs.ModeDevice != 0:
		kind = 'b'
	}

	text := make([]byte, 0, permBits+1)
	text = append(text, kind)

	for bit, letter := range []byte("rwxrwxrwx") {
		if mode&(1<<(permBits-1-bit)) == 0 {
			letter = '-'
		}

		text = append(text, letter)
	}

	special(text, mode&fs.ModeSetuid != 0, ownerExec, 's')
	special(text, mode&fs.ModeSetgid != 0, groupExec, 's')
	special(text, mode&fs.ModeSticky != 0, otherExec, 't')

	return string(text)
}

// special writes a set-id or sticky bit over the execute letter at position: lower case when it is executable.
func special(text []byte, set bool, position int, letter byte) {
	switch {
	case !set:
	case text[position] == 'x':
		text[position] = letter
	default:
		text[position] = letter - 'a' + 'A'
	}
}

// Owners names the users and groups of a tree, from its /etc/passwd and /etc/group.
type Owners struct {
	users  map[uint32]string
	groups map[uint32]string
}

// ReadOwners reads the account names of the tree at root.
func ReadOwners(root *fsroot.Root) Owners {
	return Owners{users: readNames(root, "/etc/passwd"), groups: readNames(root, "/etc/group")}
}

// readNames maps the ids of an account file, "name:password:id:…" per line, to their names; a missing file
// names none.
func readNames(root *fsroot.Root, file string) map[uint32]string {
	names := map[uint32]string{}

	content, err := root.ReadFile(file)
	if err != nil {
		return names
	}

	for account := range strings.Lines(string(content)) {
		fields := strings.Split(strings.TrimSpace(account), ":")
		if len(fields) <= accountID {
			continue
		}

		id, err := strconv.ParseUint(fields[accountID], 10, 32)
		if err == nil {
			if _, taken := names[uint32(id)]; !taken {
				names[uint32(id)] = fields[0]
			}
		}
	}

	return names
}

// Of is "user:group" for a file, with the number of an id the tree does not name.
func (o Owners) Of(info fs.FileInfo) string {
	stat, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return "?"
	}

	return nameOf(o.users, stat.Uid) + ":" + nameOf(o.groups, stat.Gid)
}

func nameOf(names map[uint32]string, id uint32) string {
	if name, found := names[id]; found {
		return cli.Quote(name)
	}

	return strconv.FormatUint(uint64(id), 10)
}

// Draw writes the screen in place of the previous one.
func Draw(out io.Writer, lines []string) error {
	_, err := io.WriteString(out, "\x1b[H"+strings.Join(lines, "\x1b[K\r\n")+"\x1b[K\x1b[J")
	if err != nil {
		return fmt.Errorf("draw: %w", err)
	}

	return nil
}
