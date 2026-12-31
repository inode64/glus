package historycmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/debian/dpkglog"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

// errOnDebian refuses what dpkg.log cannot tell.
var errOnDebian = errors.New("--time, --average, --running, --predict and --autoclean are only for Gentoo: dpkg.log " +
	"tells neither how long an action took nor what dpkg does now, and an upgrade replaces its version in one action")

type dpkgReport struct {
	Action       string `json:"action"`
	Package      string `json:"package"`
	Architecture string `json:"architecture"`
	Previous     string `json:"previous,omitempty"`
	Version      string `json:"version,omitempty"`
	Started      string `json:"started"`
}

// runDpkg tells what dpkg installed, upgraded, removed and purged in root.
func runDpkg(ctx context.Context, root *fsroot.Root, opts options, location *time.Location,
	stdout, stderr io.Writer,
) int {
	err := checkDpkg(opts)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	log, err := readDpkg(root, opts.log, location)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitUsage)
	}

	actions, unmatched, err := chooseDpkg(log.Actions, opts)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	actions = opts.arrange(actions)
	messages, status := unmatchedNotes(opts.names, unmatched, "nothing installed, upgraded or removed matches ")

	// Only the text needs the native architecture, which takes reading the status of dpkg.
	return answer(stdout, stderr, opts.asJSON,
		func() any { return map[string][]dpkgReport{"actions": dpkgReports(actions, location)} },
		func() string { return describeDpkg(actions, nativeArchitecture(ctx, root), location) }, messages, status)
}

// readDpkg reads the log name of root, or without one, dpkg.log and the older logs that logrotate kept beside it.
func readDpkg(root *fsroot.Root, name string, location *time.Location) (dpkglog.Log, error) {
	if name != "" {
		return dpkglog.ReadFile(root, name, location)
	}

	return dpkglog.ReadAll(root, location)
}

// chooseDpkg keeps the actions that the options ask for, and returns the indexes of the packages that none matches.
func chooseDpkg(actions []dpkglog.Action, opts options) ([]dpkglog.Action, []int, error) {
	matched := make([]bool, len(opts.names))

	if len(actions) > 0 {
		opts.lastRun = actions[len(actions)-1].Run
	}

	actions = opts.within(actions, func(action dpkglog.Action) (time.Time, time.Time) {
		return action.Run, action.When
	})
	chosen := actions[:0]

	for _, action := range actions {
		found := len(opts.names) == 0

		for index, name := range opts.names {
			chooses, err := dpkg.Chooses(name, action.Name, action.Architecture)
			if err != nil {
				return nil, nil, fmt.Errorf("parse arguments: %w", err)
			}

			if chooses {
				matched[index], found = true, true
			}
		}

		if found {
			chosen = append(chosen, action)
		}
	}

	return chosen, unmatchedIndexes(matched), nil
}

// nativeArchitecture is the architecture of the system at root, or "" when its packages cannot be read: the names
// of the packages of every architecture then tell it.
func nativeArchitecture(ctx context.Context, root *fsroot.Root) string {
	packages, err := dpkg.OpenPackages(ctx, root)
	if err != nil {
		return ""
	}

	return dpkg.NativeArchitecture(packages)
}

// describeDpkg writes one line per action. A package of another architecture than native and "all" is named with
// it, as dpkg-query names it.
func describeDpkg(actions []dpkglog.Action, native string, location *time.Location) string {
	lines := make([]string, 0, len(actions))

	for _, action := range actions {
		name := action.Name
		if action.Architecture != native && action.Architecture != "all" {
			name += ":" + action.Architecture
		}

		next := action.Version
		if action.Kind == dpkglog.Remove || action.Kind == dpkglog.Purge {
			next = string(action.Kind)
		}

		lines = append(lines, fmt.Sprintf("%s %s %s -> %s\n", action.When.In(location).Format(time.ANSIC), name,
			cmp.Or(action.Previous, "-"), next))
	}

	return strings.Join(lines, "")
}

func dpkgReports(actions []dpkglog.Action, location *time.Location) []dpkgReport {
	reports := make([]dpkgReport, 0, len(actions))
	for _, action := range actions {
		reports = append(reports, dpkgReport{
			Action: string(action.Kind), Package: action.Name, Architecture: action.Architecture,
			Previous: action.Previous, Version: action.Version, Started: action.When.In(location).Format(time.RFC3339),
		})
	}

	return reports
}

// checkDpkg checks the options and package patterns before reading dpkg.log.
func checkDpkg(opts options) error {
	if opts.times || opts.average || opts.running || opts.predict || opts.autoclean {
		return errOnDebian
	}

	err := dpkg.CheckPatterns(opts.names)
	if err != nil {
		return fmt.Errorf("parse arguments: %w", err)
	}

	return nil
}
