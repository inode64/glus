// Package systemd2croncmd implements "glus systemd2cron".
package systemd2croncmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
)

const command = "glus systemd2cron"

const usage = `usage: glus systemd2cron [options] [TIMER...]

Converts timers of systemd to jobs of cron: those of TIMER, or else the enabled ones of /etc/systemd/system. It finds
the cron of the system, fcron, cronie, the cron of Debian, dcron or systemd-cron, and writes a table in /etc/cron.d for
each timer, as that cron reads it. Then it disables the timers, and has the cron start with the system. The units stay.

Before it changes anything, it looks for what the cron cannot do. With anything in the way, it tells it and changes
nothing.

Options:
  -p, --pretend, --dry-run
                        tell what it would do and what is in the way, and change nothing
      --cron NAME       write the tables for this cron, and not for the one that starts with the system: fcron, cronie,
                        cron, dcron or systemd-cron
      --skip TIMER      leave a timer to systemd

--skip can be repeated.

Exit status: 0 done, or nothing is in the way with --pretend; 1 something is in the way, or could not be changed;
2 usage errors; 3 incomplete: the system could not be read.
`

// exitBlocked tells that something is in the way of the conversion, or that a change failed.
const exitBlocked = 1

var (
	errCron    = errors.New("--cron takes " + strings.Join(crontab.Names(), ", "))
	errTimer   = errors.New("is no name of a timer")
	errNone    = errors.New("no cron that glus knows is installed")
	errMissing = errors.New("is not installed")
	errSystemd = errors.New("systemd-cron needs that systemd runs the system")
	errSeveral = errors.New("tell with --cron which cron runs the jobs, of")
)

type options struct {
	skip map[string]bool
	cron string
	root string
	// systemctl is the program that talks to systemd, and builder the one that has fcron read the tables of the system.
	systemctl, builder string
	timers             []string
	pretend            bool
}

// Run runs "glus systemd2cron" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := &options{
		skip: map[string]bool{}, timers: nil, cron: "", root: "", systemctl: "systemctl",
		builder: "/usr/libexec/check_system_crontabs", pretend: false,
	}

	flags := cli.Flags(command)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.pretend, "dry-run", false, "")
	flags.Func("cron", "", func(value string) error {
		opts.cron = value
		if !slices.Contains(crontab.Names(), value) {
			return errCron
		}

		return nil
	})
	flags.Func("skip", "", func(value string) error {
		name, err := timerName(value)
		opts.skip[name] = true

		return err
	})

	words, err := cli.ParseWords(flags, args)
	if err != nil {
		return opts, err
	}

	for _, word := range words {
		name, err := timerName(word)
		if err != nil {
			return opts, err
		}

		opts.timers = append(opts.timers, name)
	}

	return opts, nil
}

// timerName is the name of the unit of a timer, whose suffix may be missing.
func timerName(word string) (string, error) {
	name := strings.TrimSuffix(word, timerSuffix) + timerSuffix
	if !unitfile.Name.MatchString(name) {
		return name, fmt.Errorf("%q %w", word, errTimer)
	}

	return name, nil
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	cron, err := choose(crontab.Installed(root), opts.cron, initsys.Systemd(root))
	if err != nil {
		return cli.Fail(stderr, command, err, exitBlocked)
	}

	work := &conversion{root: root, opts: opts, stdout: stdout, stderr: stderr, cron: cron}

	return work.run(ctx)
}

// choose is the cron that runs the jobs from now on: the one asked for, the one that starts with the system, or else
// the only one that is installed.
func choose(installed []crontab.Cron, asked string, systemd bool) (crontab.Cron, error) {
	none := crontab.Cron{Name: "", Starts: false}

	if asked == crontab.SystemdCron && !systemd {
		return none, errSystemd
	}

	candidates := slices.DeleteFunc(slices.Clone(installed), func(item crontab.Cron) bool {
		return asked != "" && item.Name != asked || item.Name == crontab.SystemdCron && !systemd
	})

	if asked != "" && len(candidates) == 0 {
		return none, fmt.Errorf("%s %w", asked, errMissing)
	}

	starting := slices.DeleteFunc(slices.Clone(candidates), func(item crontab.Cron) bool { return !item.Starts })
	if len(starting) > 1 {
		// Next to a daemon, systemd-cron only runs what the daemon does not.
		starting = slices.DeleteFunc(starting, func(item crontab.Cron) bool { return item.Name == crontab.SystemdCron })
	}

	if len(starting) > 0 {
		candidates = starting
	}

	switch len(candidates) {
	case 0:
		return none, errNone
	case 1:
		return candidates[0], nil
	default:
		names := make([]string, 0, len(candidates))
		for _, item := range candidates {
			names = append(names, item.Name)
		}

		return none, fmt.Errorf("%w %s", errSeveral, strings.Join(names, ", "))
	}
}
