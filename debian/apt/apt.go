// Package apt reads what apt-get tells: the actions of a simulated run, the archive each new version comes from,
// and the errors of a failed one; and what apt records: the packages that it installed as dependencies.
package apt

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/debian/dpkg"
)

// maxLineSize bounds one line of the output of apt-get.
const maxLineSize = 1 << 20

// The kinds of actions of a simulated run, as apt-get -s words them.
const (
	Install   = "Inst"
	Configure = "Conf"
	Remove    = "Remv"
	Purge     = "Purg"
)

// ErrMalformed reports an action line that does not follow the format.
var ErrMalformed = errors.New("malformed apt-get action")

// Action is a line of a simulated run: "Inst name [old] (new archive, archive [arch])", "Remv name [old]".
type Action struct {
	Kind string
	// Name is the package, with ":arch" when apt-get adds it, as for the packages of another architecture.
	Name string
	// Old is the installed version, empty for a new package; New is the version installed, empty for a removal.
	Old          string
	New          string
	Architecture string
	// Archives are the archives that offer New, as "origin:version/suite", such as
	// "Debian-Security:13/stable-security".
	Archives []string
}

// Plan is what a simulated run would do.
type Plan struct {
	Actions []Action
	// KeptBack are the packages that apt-get would not upgrade, as their new versions need others installed or
	// removed; Deferred are those whose upgrades Ubuntu phases in, which this system does not take yet.
	KeptBack []string
	Deferred []string
}

// Security tells whether one of the archives that offer the new version is a security archive.
func (a Action) Security() bool {
	_, found := a.SecurityArchive()

	return found
}

// SecurityArchive is the first of the archives that offer the new version that is a security archive: its suite
// ends in "-security", such as Debian's "trixie-security" or Ubuntu's "noble-security", or its origin is
// Debian-Security.
func (a Action) SecurityArchive() (string, bool) {
	for _, archive := range a.Archives {
		origin, rest, _ := strings.Cut(archive, ":")
		_, suite, _ := strings.Cut(rest, "/")

		if origin == "Debian-Security" || strings.HasSuffix(suite, "-security") {
			return archive, true
		}
	}

	return "", false
}

// Upgrades are the packages that the plan installs, upgrades or downgrades, in its order.
func (p Plan) Upgrades() []Action {
	var upgrades []Action

	for _, action := range p.Actions {
		if action.Kind == Install {
			upgrades = append(upgrades, action)
		}
	}

	return upgrades
}

// ReadSimulation reads the output of apt-get -s: the actions, and the lists of packages that it kept back or
// deferred. The other lines are left out.
func ReadSimulation(r io.Reader) (Plan, error) {
	plan := Plan{Actions: nil, KeptBack: nil, Deferred: nil}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineSize)

	// list is the list that the lines indented below its heading extend, or nil.
	var list *[]string

	for scanner.Scan() {
		line := scanner.Text()

		if list != nil && strings.HasPrefix(line, " ") {
			*list = append(*list, strings.Fields(line)...)

			continue
		}

		list = heading(&plan, line)
		if list != nil {
			continue
		}

		kind, _, _ := strings.Cut(line, " ")
		if kind != Install && kind != Configure && kind != Remove && kind != Purge {
			continue
		}

		action, err := ParseAction(line)
		if err != nil {
			return plan, err
		}

		plan.Actions = append(plan.Actions, action)
	}

	err := scanner.Err()
	if err != nil {
		return plan, fmt.Errorf("read the output of apt-get: %w", err)
	}

	return plan, nil
}

// heading is the list of plan that line introduces, or nil.
func heading(plan *Plan, line string) *[]string {
	switch {
	case strings.HasPrefix(line, "The following packages have been kept back:"):
		return &plan.KeptBack
	case strings.HasPrefix(line, "The following upgrades have been deferred due to phasing:"):
		return &plan.Deferred
	default:
		return nil
	}
}

// ParseAction parses one action line of apt-get -s.
func ParseAction(line string) (Action, error) {
	kind, rest, found := strings.Cut(line, " ")
	if !found {
		return Action{}, fmt.Errorf("%w: %q", ErrMalformed, line)
	}

	name, rest, _ := strings.Cut(rest, " ")
	action := Action{Kind: kind, Name: name, Old: "", New: "", Architecture: "", Archives: nil}

	if old, bracketed := strings.CutPrefix(rest, "["); bracketed {
		action.Old, rest, bracketed = strings.Cut(old, "]")
		if !bracketed {
			return Action{}, fmt.Errorf("%w: %q", ErrMalformed, line)
		}

		rest = strings.TrimPrefix(rest, " ")
	}

	candidate, found := strings.CutPrefix(rest, "(")
	if !found {
		return action, nil
	}

	candidate, _, found = strings.Cut(candidate, ")")
	if !found {
		return Action{}, fmt.Errorf("%w: %q", ErrMalformed, line)
	}

	// "version archive, archive [arch]": the archives are separated by commas, the architecture comes last.
	candidate, architecture, _ := strings.Cut(candidate, " [")
	action.Architecture = strings.TrimSuffix(architecture, "]")

	action.New, candidate, _ = strings.Cut(candidate, " ")
	for archive := range strings.SplitSeq(candidate, ",") {
		if archive = strings.TrimSpace(archive); archive != "" {
			action.Archives = append(action.Archives, archive)
		}
	}

	return action, nil
}

// Errors are the errors that apt-get reported in output, without their "E: ".
func Errors(output string) []string {
	var errs []string

	for line := range strings.SplitSeq(output, "\n") {
		if text, found := strings.CutPrefix(line, "E: "); found {
			errs = append(errs, strings.TrimSpace(text))
		}
	}

	return errs
}

// ListsFailed tells whether apt-get update could not download some package lists: when a mirror does not answer,
// it keeps the lists that it had, warns and exits 0.
func ListsFailed(output string) bool {
	for line := range strings.SplitSeq(output, "\n") {
		if strings.HasPrefix(line, "W: Some index files failed to download") {
			return true
		}
	}

	return false
}

// LockBusy tells whether apt-get failed because another program held the lock of dpkg or of the package lists,
// as apt's daily jobs and unattended-upgrades do for minutes: the same run succeeds once they end. The dpkg that
// apt-get runs may tell it too. apt-get tells a lock that it may not take, without root, with the same words, and
// why it could not.
func LockBusy(output string) bool {
	errs := Errors(output)
	if slices.ContainsFunc(errs, func(text string) bool {
		return strings.Contains(text, "Permission denied") || strings.HasSuffix(text, "are you root?")
	}) {
		return false
	}

	return dpkg.LockBusy(output) || slices.ContainsFunc(errs, func(text string) bool {
		return strings.HasPrefix(text, "Could not get lock") ||
			strings.HasPrefix(text, "Unable to acquire the dpkg frontend lock") ||
			strings.HasPrefix(text, "Unable to lock the administration directory") ||
			strings.HasPrefix(text, "Unable to lock directory")
	})
}
