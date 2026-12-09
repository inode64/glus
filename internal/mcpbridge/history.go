package mcpbridge

import (
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/historycmd"
)

const (
	packagesParam = "packages"
	dateParam     = "date"
	dateEndParam  = "date_end"
	limitParam    = "limit"
	runningParam  = "running"
	untilParam    = "until"
)

// historyFlags is the read-only allowlist; path overrides and stdin prediction are not delegated to clients.
func historyFlags() []string {
	return []string{"last", "reverse", "autoclean", "average", runningParam, "predict", "t", "c", "ct", "tc"}
}

func historyDefinition() Definition {
	parameters := map[string][]string{
		packagesParam: nil, sinceParam: nil, untilParam: nil, dateParam: nil, dateEndParam: nil, limitParam: nil,
	}
	for _, name := range historyFlags() {
		parameters[name] = []string{"true", "false"}
	}

	return Definition{
		Name: historyTool, Description: "Read what emerge or dpkg installed and removed; on Gentoo also current " +
			"builds, averages or predicted build times.",
		Parameters: parameters, Required: nil, Level: LevelRead,
		Descriptions: map[string]string{
			packagesParam: "Packages separated by spaces, as the CLI matches them: Gentoo atoms, or Debian names with " +
				"wildcards and :ARCH; omit for all packages.",
			sinceParam:   "Inclusive start: CLI date or relative time, such as 2026-12-01, yesterday or 3 days ago.",
			untilParam:   "Exclusive end: CLI date or relative time. No implicit date bounds when dates are omitted.",
			dateParam:    "First --date: inclusive start; defaults its end to now. Cannot combine with since or until.",
			dateEndParam: "Second --date: exclusive end; requires date.",
			limitParam:   "Maximum completed actions after filtering and ordering, as a decimal integer; 0 means no limit.",
			"reverse":    "Newest completed actions first. Cannot combine with average, running or predict.",
			"last":       "Only actions from the last emerge or dpkg run that installed or removed packages.",
			"autoclean":  "Gentoo only: include removal of replaced versions.",
			"average":    "Gentoo only: per-package merge averages; mutually exclusive with running and predict.",
			runningParam: "Gentoo only: current builds and estimated time remaining; mutually exclusive with " +
				"average and predict.",
			"predict": "Gentoo only: predict merge times; requires packages; mutually exclusive with average and " +
				"running.",
			"t":  "CLI -t: elapsed seconds are already included by default.",
			"c":  "Alias of running, like CLI -c.",
			"ct": "Alias of running, like CLI -ct.",
			"tc": "Alias of running, like CLI -tc.",
		},
	}
}

func historyCommand(args map[string]string, root string) ([]string, error) {
	if args[dateEndParam] != "" && args[dateParam] == "" {
		return nil, fmt.Errorf("%w: date_end requires date", errRequest)
	}

	err := runningAliases(args)
	if err != nil {
		return nil, err
	}

	command := []string{historyTool, jsonFlag}

	for _, name := range append([]string{sinceParam, untilParam, dateParam, dateEndParam, limitParam}, historyFlags()...) {
		if value := args[name]; value != "" {
			flag := name
			if name == dateEndParam {
				flag = dateParam
			}

			command = append(command, "--"+flag+"="+value)
		}
	}

	packages, err := packageArguments(args[packagesParam])
	if err != nil {
		return nil, err
	}

	if len(packages) > 0 {
		command = append(command, "--")
		command = append(command, packages...)
	}

	err = historycmd.Validate(slices.Concat([]string{"--root=" + root}, command[1:]))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRequest, err)
	}

	return command, nil
}

func runningAliases(args map[string]string) error {
	value := ""

	for _, name := range []string{runningParam, "c", "ct", "tc"} {
		if next := args[name]; next != "" {
			if value != "" && value != next {
				return fmt.Errorf("%w: running, c, ct and tc must agree", errRequest)
			}

			value = next
		}
	}

	return nil
}

// packageArguments splits the packages of a request; the command that takes them reads them as the distribution
// names its packages.
func packageArguments(value string) ([]string, error) {
	packages := strings.Fields(value)
	if value != "" && len(packages) == 0 {
		return nil, fmt.Errorf("%w: no packages", errRequest)
	}

	for _, target := range packages {
		if strings.HasPrefix(target, "-") || !packageReference.MatchString(target) {
			return nil, fmt.Errorf("%w: invalid package", errRequest)
		}
	}

	return packages, nil
}
