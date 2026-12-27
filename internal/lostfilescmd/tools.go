package lostfilescmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/atom"
)

// explain prints why a scan reports name or not, and exits with ExitFound when it would.
func explain(ctx context.Context, scanner *lostfiles.Scanner, name string, out *bufio.Writer, stderr io.Writer) int {
	explanation, err := scanner.Explain(ctx, name)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	lines := []string{"path: " + cli.Quote(explanation.Path)}
	if !explanation.Exists {
		lines = append(lines, "exists: no")
	}

	if explanation.Broken {
		lines = append(lines, "broken link to: "+cli.Quote(explanation.Target))
	}

	for _, owner := range explanation.Owners {
		lines = append(lines, "recorded by: "+owner.Package.String()+" ("+cli.Claim(owner)+")")
	}

	if explanation.Covered {
		lines = append(lines, "rule: "+explanation.Rule.String()+" at "+cli.Quote(explanation.RuleAt))
	}

	if explanation.Pruned != "" {
		lines = append(lines, "covered: "+explanation.Pruned+" at "+cli.Quote(explanation.PrunedAt))
	}

	if explanation.Expected != "" {
		lines = append(lines, "expected: "+cli.Quote(explanation.Expected))
	}

	lines = append(lines, reach(explanation)...)

	if merge := explanation.Merge; merge != nil {
		installed := merge.CPV.CP() + " not installed"
		if len(merge.Installed) > 0 {
			installed = merge.CPV.CP() + " " + strings.Join(merge.Installed, ", ") + " installed"
		}

		lines = append(lines, "interrupted merge: "+merge.CPV.String()+", left "+
			merge.Changed.Format(time.DateTime)+", "+installed)
	}

	for _, holder := range explanation.OpenBy {
		lines = append(lines, "open by: "+describeProcess(holder))
	}

	verdict, status := "verdict: not reported", cli.ExitOK
	if explanation.Lost() {
		verdict, status = "verdict: lost", cli.ExitFound
	}

	return cli.Write(out, strings.Join(append(lines, verdict), "\n")+"\n", status)
}

// reach tells what keeps a scan from the path, or makes it report the path as a whole.
func reach(explanation lostfiles.Explanation) []string {
	var lines []string

	if explanation.Mount != "" {
		lines = append(lines, "not scanned: "+explanation.MountType+" mount at "+cli.Quote(explanation.Mount))
	}

	if explanation.Unscanned != "" {
		lines = append(lines, "not scanned: "+cli.Quote(explanation.Unscanned)+" is outside the paths of the scan")
	}

	if explanation.BuildOutputs {
		lines = append(lines, "kernel build outputs: no installed kernel builds from this tree")
	}

	return lines
}

func describeProcess(holder lostfiles.Process) string {
	text := strconv.Itoa(holder.PID) + " " + cli.Quote(holder.Comm) + " (" + cli.Quote(holder.Exe)
	if holder.Script != "" {
		text += " " + cli.Quote(holder.Script)
	}

	text += ")"
	if len(holder.Packages) > 0 {
		text += " of " + strings.Join(holder.Packages, ", ")
	}

	return text
}

func listRules(set *rules.Set, out *bufio.Writer) int {
	for _, rule := range set.Rules() {
		state := "inactive"
		if rule.Active {
			state = "active"
		}

		_, err := fmt.Fprintf(out, "%-8s [%s] %s\n", state, rule.Condition, rule)
		if err != nil {
			return cli.ExitIncomplete
		}
	}

	return cli.ExitOK
}

// rulesTest prints the rule that covers each path of a list, and exits with ExitFound when one does: a list of
// paths that must stay visible passes when no rule covers any of them.
func rulesTest(set *rules.Set, list string, out *bufio.Writer, stderr io.Writer) int {
	paths, err := readLines(list)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	status := cli.ExitOK

	for _, name := range paths {
		rule, matchedAt, covered := set.Explain(name, strings.HasSuffix(name, "/"))

		line := "visible  " + cli.Quote(name)

		switch {
		case covered && !rule.Known:
			line = "covered  " + cli.Quote(name) + commentMark + rule.String() + " at " + cli.Quote(matchedAt)
			status = cli.ExitFound
		case covered:
			// A "dir" line: the directory itself is not reported, and what it holds still is.
			line = "expected " + cli.Quote(name) + commentMark + rule.String()
		}

		_, err = out.WriteString(line + "\n")
		if err != nil {
			return cli.ExitIncomplete
		}
	}

	return status
}

// readLines reads the non-empty lines of a file that are not comments.
func readLines(name string) ([]string, error) {
	content, err := os.ReadFile(name) //nolint:gosec // The operator names this list on the command line.
	if err != nil {
		return nil, fmt.Errorf("read list: %w", err)
	}

	var lines []string

	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}

	return lines, nil
}

// installedList reads the lines of an installed package list, each "category/name" or "category/name-version",
// into what rules.Env asks: whether a package is installed, and its versions.
func installedList(lines []string) (func(string) bool, func(string) []string) {
	installed := map[string]bool{}
	versions := map[string][]string{}

	for _, line := range lines {
		cpv, err := atom.ParseCPV(line)
		if err != nil {
			installed[line] = true

			continue
		}

		installed[cpv.CP()] = true
		versions[cpv.CP()] = append(versions[cpv.CP()], cpv.Version)
	}

	return func(cp string) bool { return installed[cp] }, func(cp string) []string { return versions[cp] }
}
