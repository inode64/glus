package historycmd

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/emergelog"
)

// recent is how many of the last actions like it an estimate goes by: the median of three leaves out one that ran
// on a busy machine or with a warm cache.
const recent = 3

// halves splits the sorted times at their median.
const halves = 2

// resumed is what emerge --keep-going tells after a failure, before it lists again what it goes on with: without
// the package that failed and those that need it.
const resumed = "*** Resuming merge..."

// pretendLine is a package that emerge --pretend lists to merge, built or binary, with its slot unless it is 0:
// "[ebuild  N    ] cat/pkg-1:2/2.4::gentoo  USE=...".
var pretendLine = regexp.MustCompile(`^(\[(ebuild|binary)[^\]]*\])\s+([^\s:]+)(?::([^\s:/]+))?`)

// build is how a package is to be merged.
type build uint8

const (
	// asLast is as its last merge was: built or binary.
	asLast build = iota
	fromEbuild
	fromBinary
)

// target is a package whose merge is predicted.
type target struct {
	label string
	// shown is how emerge shows what the merge is, and slot the slot it goes to, of a merge that emerge lists.
	shown, slot string
	// version is the version to merge, without its revision, or empty for any.
	version string
	// dep chooses the merges of the package, whatever their version, and versions, when its Op is not OpNone, the
	// versions to go by first, as >=cat/pkg-15 or =cat/pkg-15* take them.
	dep      atom.Dep
	versions atom.Dep
	build    build
}

// estimate is how long an action is expected to take, from the last ones like it.
type estimate struct {
	scope string
	// basis are the last actions like it: of the same version, without its revision, or else of older versions, or
	// else of any, as scope tells.
	basis   []emergelog.Action
	typical time.Duration
	longest time.Duration
}

// prediction is how long merging a target is expected to take.
type prediction struct {
	target   target
	cp       string
	missing  string
	estimate estimate
	binary   bool
}

type predictionReport struct {
	Seconds *int64 `json:"seconds,omitempty"`
	Package string `json:"package"`
	Basis   string `json:"basis"`
	Binary  bool   `json:"binary"`
}

type predictionsReport struct {
	Packages []predictionReport `json:"packages"`
	Total    int64              `json:"total_seconds"`
	Unknown  int                `json:"unknown"`
}

// predictTargets are the packages to predict: those of the arguments, then those that emerge --pretend lists.
func predictTargets(opts options, stdin io.Reader) ([]target, error) {
	targets := make([]target, 0, len(opts.packages))

	for index, dep := range opts.packages {
		version, _, _ := strings.Cut(dep.Version, "-")
		anyVersion := dep
		anyVersion.Op, anyVersion.Version = atom.OpNone, ""

		// = and ~ go by the version without its revision, as version does.
		versions := atom.Dep{}
		if dep.Op != atom.OpEqual && dep.Op != atom.OpTilde {
			versions = dep
		}

		targets = append(targets, target{
			dep: anyVersion, versions: versions, label: strings.TrimLeft(opts.names[index], "<>=~"), version: version,
			shown: "", slot: "", build: asLast,
		})
	}

	if !opts.pretend {
		return targets, nil
	}

	listed, err := readPretend(stdin)
	if err != nil {
		return nil, err
	}

	return append(targets, listed...), nil
}

// readPretend reads the packages that emerge --pretend lists to merge, or the last list of an emerge that lists
// again what it goes on with after a failure.
func readPretend(input io.Reader) ([]target, error) {
	var (
		targets []target
		again   bool
	)

	reader := bufio.NewReader(input)

	for {
		// The output of a build may hold lines of any length, such as those of a progress bar.
		line, err := reader.ReadString('\n')
		line = cli.Uncolored(line)
		again = again || strings.Contains(line, resumed)

		if wanted, listed := listedMerge(line); listed {
			if again {
				targets, again = nil, false
			}

			targets = append(targets, wanted)
		}

		if errors.Is(err, io.EOF) {
			return targets, nil
		}

		if err != nil {
			return nil, fmt.Errorf("read what emerge --pretend lists: %w", err)
		}
	}
}

// listedMerge is the merge that line, one of emerge --pretend, lists, and whether it lists one.
func listedMerge(line string) (target, bool) {
	parts := pretendLine.FindStringSubmatch(line)
	if parts == nil {
		return target{}, false
	}

	shown, kind, name, slot := parts[1], parts[2], parts[3], parts[4]

	how := fromEbuild
	if kind == "binary" {
		how = fromBinary
	}

	cpv, err := atom.ParseCPV(name)
	if err != nil && how == fromBinary {
		cpv, err = atom.ParseCPV(atom.WithoutBuildID(name))
	}

	if err != nil {
		return target{}, false
	}

	wanted, valid := mergeOf(cpv, how)
	wanted.shown, wanted.slot = shown, cmp.Or(slot, "0")

	return wanted, valid
}

// mergeOf is the merge of cpv to predict, and whether its name is one of a package.
func mergeOf(cpv atom.CPV, how build) (target, bool) {
	dep, err := atom.ParseDep(cpv.CP(), atom.DepOptions{Wildcards: false, Blockers: false})

	return target{
		dep: dep, versions: atom.Dep{}, label: cpv.String(), version: cpv.Version, shown: "", slot: "", build: how,
	}, err == nil
}

// showPredictions writes how long merging each target is expected to take, from actions.
func showPredictions(actions []emergelog.Action, targets []target, asJSON bool, stdout, stderr io.Writer) int {
	// JSON reports nothing to merge as an empty list: a reader of it gets no text to parse.
	if len(targets) == 0 && !asJSON {
		return cli.Write(stderr, command+": emerge --pretend lists nothing to merge\n", cli.ExitOK)
	}

	predictions := make([]prediction, 0, len(targets))
	status := cli.ExitOK

	for _, wanted := range targets {
		predicted := predict(actions, wanted)
		if predicted.missing != "" {
			status = cli.ExitFound
		}

		predictions = append(predictions, predicted)
	}

	report := reportPredictions(predictions)
	if !asJSON {
		return cli.Write(stdout, describePredictions(report), status)
	}

	return cli.WriteJSON(stdout, stderr, command, report, status)
}

// predict estimates how long merging wanted takes from actions, in the order they finished.
func predict(actions []emergelog.Action, wanted target) prediction {
	result := prediction{target: wanted, cp: "", missing: "", estimate: estimate{}, binary: wanted.build == fromBinary}

	var own []emergelog.Action

	for _, action := range actions {
		if action.Kind == emergelog.Merge && wanted.dep.Matches(action.CPV.Match()) {
			own = append(own, action)
		}
	}

	if len(own) == 0 {
		result.missing = "it never merged"

		return result
	}

	// A name without its category may match several packages: the one that merged last is meant.
	last := own[len(own)-1]
	result.cp = last.CPV.CP()

	if wanted.build == asLast {
		result.binary = last.Binary
	}

	own = slices.DeleteFunc(own, func(action emergelog.Action) bool {
		return action.CPV.CP() != result.cp || action.Binary != result.binary
	})
	if len(own) == 0 {
		how := "built from its ebuild"
		if result.binary {
			how = "as a binary package"
		}

		result.missing = "it never merged " + how

		return result
	}

	if wanted.versions.Op != atom.OpNone {
		bounded := slices.DeleteFunc(slices.Clone(own), func(action emergelog.Action) bool {
			return !wanted.versions.Matches(action.CPV.Match())
		})
		if len(bounded) > 0 {
			result.estimate = estimateFrom(bounded, "")
			result.estimate.scope = "of " + bound(wanted.versions)

			return result
		}
	}

	result.estimate = estimateFrom(own, wanted.version)

	return result
}

// bound is how versions, with an operator, writes the versions it takes: "1.2*" or ">=1.2".
func bound(versions atom.Dep) string {
	if versions.Op == atom.OpGlob {
		return versions.Version + "*"
	}

	return strings.TrimSuffix(versions.Text, strings.TrimLeft(versions.Text, "<>=")) + versions.Version
}

// estimateFrom estimates an action of version, without its revision, or of any version when it is empty, from
// actions like it, in the order they finished; there is one at least.
func estimateFrom(actions []emergelog.Action, version string) estimate {
	chosen, scope := actions, ""

	if version != "" {
		ofVersion := func(keep func(int) bool) []emergelog.Action {
			return slices.DeleteFunc(slices.Clone(actions), func(action emergelog.Action) bool {
				return !keep(atom.CompareVersions(action.CPV.Version, version))
			})
		}

		same := ofVersion(func(order int) bool { return order == 0 })
		older := ofVersion(func(order int) bool { return order < 0 })

		switch {
		case len(same) > 0:
			chosen, scope = same, "of "+version
		case len(older) > 0:
			chosen, scope = older, "of older versions"
		}
	}

	basis := chosen[max(0, len(chosen)-recent):]
	elapsed := make([]time.Duration, 0, len(basis))

	for _, action := range basis {
		elapsed = append(elapsed, action.Elapsed)
	}

	slices.Sort(elapsed)

	// The median is the time in the middle, or the mean of the two in the middle.
	low, high := elapsed[(len(elapsed)-1)/halves], elapsed[len(elapsed)/halves]

	return estimate{
		basis: basis, scope: scope, typical: ((low + high) / halves).Round(time.Second),
		longest: elapsed[len(elapsed)-1],
	}
}

// phrase tells which actions measure goes by, as "the median of its last 3 merges of 14.3.0", where noun names
// one of them.
func (e estimate) phrase(measure, noun string) string {
	scope := ""
	if e.scope != "" {
		scope = " " + e.scope
	}

	if len(e.basis) == 1 {
		return "its last " + noun + scope
	}

	return "the " + measure + " of its last " + strconv.Itoa(len(e.basis)) + " " + noun + "s" + scope
}

// mergeNoun names a merge, built or binary.
func mergeNoun(binary bool) string {
	if binary {
		return "binary merge"
	}

	return "merge"
}

func actionNoun(action emergelog.Action) string {
	if action.Kind != emergelog.Merge {
		return "unmerge"
	}

	return mergeNoun(action.Binary)
}

func reportPredictions(predictions []prediction) predictionsReport {
	report := predictionsReport{Packages: make([]predictionReport, 0, len(predictions)), Total: 0, Unknown: 0}

	for _, predicted := range predictions {
		label := predicted.target.label
		if predicted.cp != "" && !strings.Contains(label, "/") {
			category, _, _ := strings.Cut(predicted.cp, "/")
			label = category + "/" + label
		}

		item := predictionReport{Package: label, Basis: predicted.missing, Seconds: nil, Binary: predicted.binary}

		if predicted.missing == "" {
			seconds := int64(predicted.estimate.typical / time.Second)
			item.Seconds = &seconds
			item.Basis = predicted.estimate.phrase("median", mergeNoun(predicted.binary))
			report.Total += seconds
		} else {
			report.Unknown++
		}

		report.Packages = append(report.Packages, item)
	}

	return report
}

// describePredictions is a line for each package, and one for all of them when there are several.
func describePredictions(report predictionsReport) string {
	lines := make([]string, 0, len(report.Packages)+1)

	for _, item := range report.Packages {
		label := item.Package
		if item.Binary {
			label += " (binary)"
		}

		if item.Seconds == nil {
			lines = append(lines, label+": unknown, "+item.Basis+"\n")

			continue
		}

		lines = append(lines, label+": about "+(time.Duration(*item.Seconds)*time.Second).String()+", "+item.Basis+"\n")
	}

	if len(report.Packages) > 1 {
		total := Forecast{
			Total: time.Duration(report.Total) * time.Second, Known: len(report.Packages) - report.Unknown,
			Packages: len(report.Packages),
		}

		lines = append(lines, "total: "+total.String()+"\n")
	}

	return strings.Join(lines, "")
}
