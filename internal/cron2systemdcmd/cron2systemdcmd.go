// Package cron2systemdcmd implements "glus cron2systemd".
package cron2systemdcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
)

const command = "glus cron2systemd"

const usage = `usage: glus cron2systemd [options]

Converts the jobs of cron to timers of systemd. It finds the cron that starts with the system, fcron, cronie, the cron
of Debian or dcron, reads its tables as that cron does, and writes a service and a timer for each job in
/etc/systemd/system. The tables stay as they are.

When systemd runs the system, it starts the timers and stops the cron, which does not start again. Under OpenRC, the
timers wait for systemd to start the system, and the cron goes on until then.

Before it changes anything, it looks for lines that it cannot follow and for what a timer cannot do. With any of them,
it tells them and changes nothing.

Options:
  -p, --pretend, --dry-run
                        tell what it would do and what is in the way, and change nothing
      --cron NAME       convert the tables of this cron, and not those of the one that starts with the system: fcron,
                        cronie, cron or dcron
      --skip FILE:LINE  leave the job of that line without a timer: systemd will not run it

--skip can be repeated.

Exit status: 0 done, or nothing is in the way with --pretend; 1 something is in the way, or could not be changed;
2 usage errors; 3 incomplete: the system could not be read.
`

// exitBlocked tells that something is in the way of the conversion, or that a change failed.
const exitBlocked = 1

var (
	errCron = errors.New("--cron takes " + crontab.Fcron + ", " + crontab.Cronie + ", " + crontab.Vixie + " or " +
		crontab.Dcron)
	errSkip    = errors.New("--skip takes the file and the line of a job, as /etc/crontab:12")
	errNone    = errors.New("no cron that glus knows is installed")
	errIdle    = errors.New("no cron starts with the system: tell with --cron whose tables to convert, of")
	errSeveral = errors.New("several crons start with the system: tell with --cron which one to convert, of")
)

// place matches the place of a job, as --skip takes it.
var place = regexp.MustCompile(`^/.+:\d+$`)

type options struct {
	skip map[string]bool
	cron string
	root string
	// systemctl is the program that talks to systemd.
	systemctl string
	pretend   bool
}

// Run runs "glus cron2systemd" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := &options{skip: map[string]bool{}, cron: "", root: "", systemctl: "systemctl", pretend: false}

	flags := cli.Flags(command)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.pretend, "dry-run", false, "")
	flags.Func("cron", "", func(value string) error {
		opts.cron = value
		if value == crontab.SystemdCron || !slices.Contains(crontab.Names(), value) {
			return errCron
		}

		return nil
	})
	flags.Func("skip", "", func(value string) error {
		opts.skip[value] = true
		if !place.MatchString(value) {
			return errSkip
		}

		return nil
	})

	return opts, cli.ParseNoArgs(flags, args)
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return cli.Fail(stderr, command, err, cli.ExitIncomplete)
	}

	installed := crontab.Installed(root)

	name, err := choose(installed, opts.cron)
	if err != nil {
		return cli.Fail(stderr, command, err, exitBlocked)
	}

	if name == crontab.SystemdCron {
		return cli.Write(stdout, "systemd-cron makes timers of the tables of cron already: nothing to convert\n"+
			hint(installed), cli.ExitOK)
	}

	work := &conversion{root: root, opts: opts, stdout: stdout, stderr: stderr, cron: name}

	return work.run(ctx)
}

// choose is the cron to convert: the one asked for, or else the only one that starts with the system.
func choose(installed []crontab.Cron, asked string) (string, error) {
	if asked != "" {
		return asked, nil
	}

	var starting, idle []string

	for _, item := range installed {
		if item.Starts {
			starting = append(starting, item.Name)
		} else {
			idle = append(idle, item.Name)
		}
	}

	// systemd-cron and a daemon may start together, and only the daemon has jobs to convert.
	daemons := slices.DeleteFunc(slices.Clone(starting), func(name string) bool { return name == crontab.SystemdCron })

	switch {
	case len(daemons) == 1:
		return daemons[0], nil
	case len(daemons) > 1:
		return "", fmt.Errorf("%w %s", errSeveral, strings.Join(daemons, ", "))
	case len(starting) > 0:
		return crontab.SystemdCron, nil
	case len(idle) > 0:
		return "", fmt.Errorf("%w %s", errIdle, strings.Join(idle, ", "))
	default:
		return "", errNone
	}
}

// hint tells how to convert the tables of the crons that are installed and do not start.
func hint(installed []crontab.Cron) string {
	var lines []string

	for _, item := range installed {
		if !item.Starts {
			lines = append(
				lines,
				item.Name+" is installed and does not start; --cron "+item.Name+" converts its tables\n",
			)
		}
	}

	return strings.Join(lines, "")
}
