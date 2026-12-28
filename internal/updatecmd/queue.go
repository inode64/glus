package updatecmd

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/tui"
)

// mergesTotal is how many packages emerge -v merges, which it tells after its list.
var mergesTotal = regexp.MustCompile(`^Total: (\d+) package`)

// errUnreadList is a list of emerge that glus cannot read, or reads in part.
var errUnreadList = errors.New("emerge lists them in another form, such as that of --columns")

// chooseBuilds shows on the full-screen list of -i what emerge would merge with args, and leaves out of the rest of
// the run what the user leaves out there. The list comes back as emerge calculates it without that, since leaving a
// package out may bring others in or out, until e accepts it as it is.
func (j *job) chooseBuilds(emerge string, args []string) int {
	if j.set.interactive != yes || j.run.dryRun || j.set.debug == yes {
		return 0
	}

	accepted, note := j.excludeArgs, ""

	for {
		queue, status := j.wouldMerge(emerge, args)

		switch {
		case status != 0 && len(j.excludeArgs) > len(accepted) && !j.run.isStopped():
			// Another package needs what was left out: emerge would build nothing.
			note = "choose again: " + j.refusal()
			j.excludeArgs = accepted

			continue
		case status != 0 || len(queue) == 0:
			return status
		}

		left, status := j.pickBuilds(queue, note)
		if status != 0 || len(left) == 0 {
			return status
		}

		accepted, note = j.excludeArgs, ""
		j.excludeArgs = concat(accepted, excludeOptions(left))
	}
}

// wouldMerge is what emerge would merge with args.
func (j *job) wouldMerge(emerge string, args []string) ([]historycmd.Merge, int) {
	// A quiet list, which EMERGE_DEFAULT_OPTS may ask for, tells no slots.
	status := j.run.command(commandFlags{pretendSafe: true, discard: true},
		concat([]string{emerge, "-p", "-v", "-1", "--quiet=n"}, j.emergeArgs(), args), nil)
	if status != 0 {
		return nil, status
	}

	queue, err := readQueue(j.sys, j.lastCommand())
	if err == nil {
		err = wholeList(j.lastCommand(), len(queue))
	}

	if err != nil {
		j.run.error("Unable to tell what emerge would merge: " + err.Error())

		return nil, refused
	}

	return queue, 0
}

// wholeList refuses the list of command, an emerge -p -v, when glus read fewer merges in it than emerge counts: the
// others would be built without asking.
func wholeList(command commandRecord, read int) error {
	total := "0"

	err := eachLine(command, func(line string) {
		if match := mergesTotal.FindStringSubmatch(line); match != nil {
			total = match[1]
		}
	})
	if err != nil {
		return err
	}

	count, err := strconv.Atoi(total)
	if err != nil || read < count {
		return fmt.Errorf("%w: %d of %s can be read", errUnreadList, read, total)
	}

	return nil
}

// lastCommand is the command that ran last, for who reads its output.
func (j *job) lastCommand() commandRecord {
	var last commandRecord

	last.log = j.run.currentLog()

	return last
}

// readQueue are the merges that the output of emerge, the command, lists.
func readQueue(sys *system, command commandRecord) ([]historycmd.Merge, error) {
	root, err := fsroot.New(sys.root)
	if err != nil {
		return nil, err
	}

	listed, err := os.Open(command.log)
	if err != nil {
		return nil, fmt.Errorf("open the output of emerge: %w", err)
	}

	queue, err := historycmd.Queue(root, listed)

	return queue, errors.Join(err, listed.Close())
}

// refusal is why the last emerge stopped before it built anything.
func (j *job) refusal() string {
	found, err := readFailures(j.lastCommand())
	if err != nil || len(found) == 0 || len(found[0].lines) == 0 {
		return "emerge refuses the rest without what you left out"
	}

	return tui.Printable(strings.TrimLeft(found[0].lines[0], "! "))
}

// pickBuilds shows queue on the full-screen list, with note on its status line, and returns the slots left out of it.
func (j *job) pickBuilds(queue []historycmd.Merge, note string) ([]string, int) {
	list := queueList("glus "+j.set.command, queue)
	list.Status = note

	err := j.sys.show(list)
	if err != nil {
		j.run.error("Unable to show the list: " + err.Error())

		return nil, refused
	}

	if !list.Acted {
		j.run.error("The list was closed without e: nothing is built")

		return nil, interruptStatus
	}

	var left []string

	for index := range queue {
		if list.Choices[index].Out {
			left = append(left, queue[index].Slot)
		}
	}

	return left, 0
}

// queueList is the full-screen list of queue, under title, with how long each merge and those in it are expected to
// take.
func queueList(title string, queue []historycmd.Merge) *tui.Picker {
	width := 0
	for _, merge := range queue {
		width = max(width, utf8.RuneCountInString(merge.Package))
	}

	choices := make([]tui.Choice, 0, len(queue))

	for _, merge := range queue {
		took := "time unknown"

		switch {
		case merge.Running != "":
			took = merge.Running
		case merge.Known:
			took = "about " + merge.Time.String()
		}

		choices = append(choices, tui.Choice{
			Name: merge.Slot, Row: fmt.Sprintf("%s %-*s  %s", merge.Shown, width, merge.Package, took),
			Locked: "", Why: "", Out: false,
		})
	}

	list := tui.NewEmerge(choices, "build")
	list.Empty = "nothing to build: every package is left out"
	list.Header = func() string { return title + "  " + leftToMerge(list, queue) }

	return list
}

// leftToMerge tells how long those of queue that list does not leave out are expected to take.
func leftToMerge(list *tui.Picker, queue []historycmd.Merge) string {
	left := make([]historycmd.Merge, 0, len(queue))

	for index, merge := range queue {
		if !list.Choices[index].Out {
			left = append(left, merge)
		}
	}

	if len(left) == 0 {
		return "nothing to build"
	}

	return historycmd.Total(left).String()
}
