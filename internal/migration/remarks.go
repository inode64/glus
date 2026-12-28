package migration

import (
	"slices"

	"github.com/inode64/glus/internal/cli"
)

// Remark is something to tell, with what it is about.
type Remark struct {
	Text  string
	Items []string
}

// Remarks are the remarks of list that are about something.
func Remarks(list ...Remark) []Remark {
	return slices.DeleteFunc(list, func(item Remark) bool { return len(item.Items) == 0 })
}

// Lines word the remarks of list, each after head.
func Lines(head string, list []Remark) []string {
	lines := make([]string, 0, len(list))

	for _, item := range list {
		lines = append(lines, head+item.Text+":")
		lines = append(lines, Indented(item.Items)...)
	}

	return lines
}

// Indented are the items as the lines below a remark.
func Indented(items []string) []string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, "  "+cli.Quote(item))
	}

	return lines
}
