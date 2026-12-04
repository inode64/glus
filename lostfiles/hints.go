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

	if rules.PendingUpdate(base) {
		hints = append(hints, HintConfigPending)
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
	file, err := root.Open(name)
	if err != nil {
		return nil
	}

	ids := map[uint32]struct{}{}
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) <= idField {
			continue
		}

		id, parseErr := strconv.ParseUint(fields[idField], 10, 32)
		if parseErr == nil {
			ids[uint32(id)] = struct{}{}
		}
	}

	err = scanner.Err()
	closeErr := file.Close()

	if err != nil || closeErr != nil {
		return nil
	}

	return ids
}
