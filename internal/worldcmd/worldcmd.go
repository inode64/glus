// Package worldcmd implements "glus world" without calling emaint.
package worldcmd

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/world"
)

const command = "glus world"

const usage = `usage: glus world [--check | --fix] [--root DIR] [--json]

Check selected packages and sets in world and world_sets. The default is --check.
--fix removes invalid atoms and selections without an installed match, under Portage's locks.
Installed selections with missing or masked ebuilds are reported and retained. Unknown sets and unreadable
or stale metadata prevent repairs. Comments and the order of retained lines are preserved.

Options:
  --check         report findings without writing anything
  --fix           remove entries that can be repaired
  --root DIR      examine the system mounted at DIR instead of /
  --json          write findings and incomplete checks as JSON

Exit status: 0 clean or repaired, 1 entries still need review, 2 usage errors, 3 incomplete or repair failed.
`

var errModes = errors.New("--check and --fix cannot be combined")

// Run runs glus world with args after its command name.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var (
		fix, check, asJSON bool
		dir                string
	)

	flags := cli.Flags(command)
	flags.BoolVar(&fix, "fix", false, "")
	flags.BoolVar(&check, "check", false, "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.StringVar(&dir, "root", "/", "")

	err := cli.ParseNoArgs(flags, args)
	if err == nil && fix && check {
		err = errModes
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	report, err := review(ctx, dir, fix)
	if err != nil {
		report.Problems = append(report.Problems, err.Error())
	}

	return output(stdout, stderr, report, asJSON)
}

func review(ctx context.Context, dir string, fix bool) (world.Report, error) {
	root, err := fsroot.New(dir)
	if err != nil {
		return world.Report{}, err
	}

	err = fstab.Check(root, fstab.MountInfo, config.Dirs(root)...)
	if err != nil {
		return world.Report{}, err
	}

	return world.Review(ctx, root, fix)
}

func output(stdout, stderr io.Writer, report world.Report, asJSON bool) int {
	text := make([]string, 0, len(report.Findings))
	pending := false

	for _, finding := range report.Findings {
		action := ""
		if finding.Removed {
			action = "removed: "
		} else {
			pending = true
		}

		text = append(
			text,
			finding.File+":"+strconv.Itoa(finding.Line)+": "+action+finding.Entry+": "+finding.Reason+"\n",
		)
	}

	status := cli.CheckStatus(len(report.Problems) > 0, pending)
	if asJSON {
		return cli.WriteJSON(stdout, stderr, command, report, status)
	}

	notes := make([]string, 0, len(report.Problems))
	for _, problem := range report.Problems {
		notes = append(notes, command+": "+problem+"\n")
	}

	return cli.Report(stdout, stderr, strings.Join(text, ""), strings.Join(notes, ""), status)
}
