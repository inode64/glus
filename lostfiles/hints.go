package lostfiles

import (
	"bufio"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
)

const (
	keepPrefix = ".keep_"
	// idField is the position of the numeric id in /etc/passwd and /etc/group lines.
	idField = 2
)

func (s *Scanner) hints(name string, info fs.FileInfo) []string {
	var hints []string

	base := path.Base(name)

	switch {
	case rules.PendingUpdate(base) || rules.PendingDpkgUpdate(base):
		hints = append(hints, HintConfigPending)
	case configBackup(base):
		hints = append(hints, HintConfigBackup)
	}

	if strings.HasPrefix(base, keepPrefix) {
		hints = append(hints, HintOrphanKeepFile)
	}

	stat, isStat := info.Sys().(*syscall.Stat_t)
	if isStat && (unknownID(s.users, stat.Uid) || unknownID(s.groups, stat.Gid)) {
		hints = append(hints, HintUnknownOwner)
	}

	return hints
}

// configBackup tells whether name is that of a configuration that dpkg or ucf kept when an update replaced it.
func configBackup(name string) bool {
	for _, suffix := range []string{".dpkg-old", ".dpkg-bak", ".ucf-old"} {
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return true
		}
	}

	return false
}

// unknownID reports whether id is missing from known; an unreadable account file makes no id unknown.
func unknownID(known map[uint32]struct{}, id uint32) bool {
	if known == nil {
		return false
	}

	_, defined := known[id]

	return !defined
}

// readIDs collects the numeric ids that an account file of the tree defines, or nil when it cannot be read.
func readIDs(root *fsroot.Root, name string) map[uint32]struct{} {
	ids := map[uint32]struct{}{}

	read := eachLine(root, name, func(_ int, text string) {
		fields := strings.Split(text, ":")
		if len(fields) <= idField {
			return
		}

		id, err := strconv.ParseUint(fields[idField], 10, 32)
		if err == nil {
			ids[uint32(id)] = struct{}{}
		}
	})
	if !read {
		return nil
	}

	return ids
}

// eachLine calls visit with each line of the file name and its number, from 1, and tells whether it read the whole
// file: a file that cannot be read, or that has a line longer than bufio.MaxScanTokenSize, is not.
func eachLine(root *fsroot.Root, name string, visit func(number int, text string)) bool {
	file, err := root.Open(name)
	if err != nil {
		return false
	}

	lines := bufio.NewScanner(file)

	for number := 1; lines.Scan(); number++ {
		visit(number, lines.Text())
	}

	err = lines.Err()
	closeErr := file.Close()

	return err == nil && closeErr == nil
}
