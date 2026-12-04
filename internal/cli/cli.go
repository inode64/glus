// Package cli holds what every glus command shares: exit statuses and output helpers.
package cli

import (
	"io"
)

// Exit statuses. 2 matches glus.sh, which reserves it for invocation errors.
const (
	ExitOK = 0
	// ExitFound tells that a report command found something to report.
	ExitFound = 1
	ExitUsage = 2
	// ExitIncomplete tells that a command could not look at everything it was asked to.
	ExitIncomplete = 3
)

// Write writes text and turns a failed write, such as to a closed pipe, into ExitIncomplete.
func Write(out io.Writer, text string, status int) int {
	_, err := io.WriteString(out, text)
	if err != nil {
		return ExitIncomplete
	}

	return status
}
