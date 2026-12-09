package dpkg

import "strings"

// LockBusy tells whether dpkg, by its output, failed because another program held its lock, as apt does while it
// installs: the same command succeeds once that program ends.
func LockBusy(output string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		text, found := strings.CutPrefix(line, "dpkg: error: ")
		// dpkg 1.22 tells who holds the lock, 1.19 does not, and those before the frontend lock name the database.
		if found && (strings.HasPrefix(text, "dpkg frontend lock was locked") ||
			strings.HasPrefix(text, "dpkg frontend is locked") ||
			strings.HasPrefix(text, "dpkg status database is locked")) {
			return true
		}
	}

	return false
}
