package qcheckcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb"
)

// reporter writes the differences of each package as they come, and the summary at the end.
type reporter struct {
	out    *bufio.Writer
	stderr io.Writer
	// err is the first error writing the report.
	err                                                          error
	packages, differing, checked, differences, skipped, expected int
	incomplete, interrupted                                      bool
}

func newReporter(out *bufio.Writer, stderr io.Writer, packages int) *reporter {
	return &reporter{
		out: out, stderr: stderr, err: nil, packages: packages, differing: 0, checked: 0, differences: 0, skipped: 0,
		expected: 0, incomplete: false, interrupted: false,
	}
}

func (r *reporter) add(checked result) {
	name := checked.pkg.CPV.String()
	r.checked += checked.verified.Checked
	r.skipped += checked.verified.Skipped
	r.expected += checked.expected

	differs := false

	for _, difference := range checked.verified.Differences {
		if difference.Change == vdb.Unreadable {
			r.problem(name + ": " + difference.Found)

			continue
		}

		differs = true
		r.differences += 1 + difference.Below
		r.write(name + ": " + cli.Quote(difference.Entry.Path) + ": " + describe(difference) + "\n")
	}

	if differs {
		r.differing++
	}

	if checked.verified.Malformed > 0 {
		r.problem(fmt.Sprintf("%s: %s of CONTENTS could not be read", name, count(checked.verified.Malformed, "line")))
	}

	switch {
	case checked.err == nil:
	case errors.Is(checked.err, context.Canceled) || errors.Is(checked.err, context.DeadlineExceeded):
		// Every package left reports the interruption; once is enough.
		if !r.interrupted {
			r.interrupted = true
			r.problem("interrupted")
		}
	default:
		r.problem(checked.err.Error())
	}
}

// describe tells what differs at the path of a difference, and what is missing below it.
func describe(difference vdb.Difference) string {
	text := describeChange(difference)

	switch {
	case difference.Below == 0:
		return text
	case difference.Change == vdb.Missing:
		return text + ", with " + count(difference.Below, "path") + " recorded below it"
	default:
		return text + ", with " + count(difference.Below, "path") + " recorded below it missing"
	}
}

func describeChange(difference vdb.Difference) string {
	switch difference.Change {
	case vdb.Missing:
		return "missing"
	case vdb.WrongType:
		return difference.Found + ", not " + difference.Entry.Type.Kind()
	case vdb.Checksum:
		return "content changed"
	case vdb.MTime:
		return "modification time changed"
	case vdb.Target:
		return "links to " + cli.Quote(difference.Found) + ", not " + cli.Quote(difference.Entry.Target)
	case vdb.Unreadable:
		return difference.Found
	default:
		return difference.Change.String()
	}
}

// finish writes the summary and returns the exit status.
func (r *reporter) finish() int {
	text := count(r.checked, "path") + " of " + count(r.packages, "package") + " checked"
	switch {
	case r.differences == 1:
		text += ", 1 path of 1 package differs"
	case r.differences > 1:
		text += ", " + count(r.differences, "path") + " of " + count(r.differing, "package") + " differ"
	}

	if r.skipped > 0 {
		text += ", " + count(r.skipped, "path") + " below CONFIG_PROTECT left out"
	}

	if r.expected > 0 {
		text += ", " + count(r.expected, "changed file") + " that rules expect left out"
	}

	if r.incomplete {
		text += "; incomplete"
	}

	r.note(text)

	switch {
	case r.err != nil || r.incomplete:
		return cli.ExitIncomplete
	case r.differences > 0:
		return cli.ExitFound
	default:
		return cli.ExitOK
	}
}

func (r *reporter) write(text string) {
	if r.err == nil {
		_, r.err = r.out.WriteString(text)
	}
}

// problem tells of something that could not be checked.
func (r *reporter) problem(text string) {
	r.incomplete = true
	r.note(text)
}

// note writes a message after the differences written so far.
func (r *reporter) note(text string) {
	if r.err == nil {
		r.err = r.out.Flush()
	}

	if r.err == nil {
		_, r.err = io.WriteString(r.stderr, "glus qcheck: "+text+"\n")
	}
}

// count is n with the noun, made plural when n is not 1.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}

	return strconv.Itoa(n) + " " + noun + "s"
}
