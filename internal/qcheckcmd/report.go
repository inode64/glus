package qcheckcmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
)

// reporter writes the differences of each package as they come, and the summary at the end.
type reporter struct {
	out    *bufio.Writer
	stderr io.Writer
	// err is the first error writing the report.
	err error
	// leftOut tells which paths the skipped ones are.
	leftOut                                                      string
	packages, differing, checked, differences, skipped, expected int
	// unrecorded counts the files checked without a checksum, and unrecordedPackages the packages that have them.
	unrecorded, unrecordedPackages int
	incomplete, interrupted        bool
}

func newReporter(out *bufio.Writer, stderr io.Writer, packages int, leftOut string) *reporter {
	return &reporter{
		out: out, stderr: stderr, err: nil, leftOut: leftOut, packages: packages, differing: 0, checked: 0,
		differences: 0, skipped: 0, expected: 0, unrecorded: 0, unrecordedPackages: 0, incomplete: false,
		interrupted: false,
	}
}

func (r *reporter) add(checked result) {
	name := checked.pkg.ID
	r.checked += checked.verified.Checked
	r.skipped += checked.verified.Skipped
	r.expected += checked.expected

	if checked.verified.Unrecorded > 0 {
		r.unrecorded += checked.verified.Unrecorded
		r.unrecordedPackages++
	}

	differs := false

	for _, difference := range checked.verified.Differences {
		if difference.Change == pkgdb.Unreadable {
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
func describe(difference pkgdb.Difference) string {
	text := describeChange(difference)

	switch {
	case difference.Below == 0:
		return text
	case difference.Change == pkgdb.Missing:
		return text + ", with " + count(difference.Below, "path") + " recorded below it"
	default:
		return text + ", with " + count(difference.Below, "path") + " recorded below it missing"
	}
}

func describeChange(difference pkgdb.Difference) string {
	switch difference.Change {
	case pkgdb.Missing:
		return "missing"
	case pkgdb.WrongType:
		return difference.Found + ", not " + difference.Entry.Type.Kind()
	case pkgdb.Checksum:
		return "content changed"
	case pkgdb.MTime:
		return "modification time changed"
	case pkgdb.Target:
		return "links to " + cli.Quote(difference.Found) + ", not " + cli.Quote(difference.Entry.Target)
	case pkgdb.Unreadable:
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
		text += ", " + count(r.skipped, "path") + " " + r.leftOut + " left out"
	}

	if r.unrecorded > 0 {
		text += ", " + count(r.unrecorded, "file") + " of " + count(r.unrecordedPackages, "package") +
			" without a recorded checksum"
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
		_, r.err = io.WriteString(r.stderr, command+": "+text+"\n")
	}
}

// count is n with the noun, made plural when n is not 1.
func count(n int, noun string) string {
	return cli.Plural(n, noun, noun+"s")
}
