// Package rc2systemdcmd implements "glus rc2systemd".
package rc2systemdcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
)

const command = "glus rc2systemd"

const usage = `usage: glus rc2systemd [options] [-- EMERGE_OPTION...]

Converts a system that starts with OpenRC to start with systemd. It writes the settings of /etc/conf.d that systemd
reads elsewhere, such as the name of the host, the console, the clock and the modules to load; selects the systemd
variant of the profile; updates @world with it, with emerge --keep-going --update --deep --newuse; and enables the
units of the services in the runlevels sysinit, boot and default, and of those that OpenRC starts because they need
them. A service without a unit gets one, written from its script, when that only starts a daemon.

OpenRC goes on running, and starting the system: glus neither changes the boot loader nor restarts. It ends telling
how to start systemd, with init= on the command line of the kernel; without it, OpenRC starts the system again.

Before it changes anything, it looks for what would keep systemd from starting the system, or the system from being
reached: a profile without a systemd variant, options that the kernel lacks, file systems of fstab whose devices
systemd would wait for in vain, and services without a unit, whose scripts glus cannot follow to write one. With any
of them, it tells them and changes nothing.

Options:
  -p, --pretend, --dry-run
                        tell what it would do and what is in the way, and change nothing
      --unit SERVICE=UNIT[,UNIT...]
                        enable these units for a service of OpenRC, where glus finds none or another one
      --skip SERVICE    leave a service of OpenRC without a unit: systemd will not start it

--unit and --skip can be repeated. Put --dry-run before --. The options after -- go to emerge.

Exit status: 0 done, or nothing is in the way with --pretend; 1 something is in the way, or could not be changed;
2 usage errors; 3 incomplete: the system could not be read; else the status of emerge.
`

const (
	// exitBlocked tells that something is in the way of the conversion, or that a change failed.
	exitBlocked = 1
)

var (
	errUnit    = errors.New("--unit takes SERVICE=UNIT[,UNIT...], with the suffix of the units, such as .service")
	errSkip    = errors.New("--skip takes the name of a service")
	errInit    = errors.New("no runlevels in " + initsys.Runlevels + ": it converts a system that starts with OpenRC")
	errPretend = errors.New("put --dry-run before -- to simulate the whole conversion")
	// With -p in a group such as -pv, emerge alone would pretend, after glus had already changed the system.
	emergePretend = regexp.MustCompile(`^(-[a-zA-Z]*p[a-zA-Z0-9]*|--(pretend|dry-run)(=.*)?)$`)
)

type options struct {
	// units are the units given for a service, by its name, and skip the services left without one.
	units map[string][]string
	skip  map[string]bool
	// device is the number of the block device at a path of the system, "major:minor", and whether there is one.
	device func(root *fsroot.Root, name string) (string, bool)
	root   string
	// program is the emerge that updates @world.
	program string
	emerge  []string
	pretend bool
}

// Run runs "glus rc2systemd" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := &options{
		units: map[string][]string{}, skip: map[string]bool{}, device: blockDevice, root: "", program: "emerge",
		emerge: nil, pretend: false,
	}

	flags := cli.Flags(command)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.pretend, "dry-run", false, "")
	flags.Func("unit", "", opts.addUnit)
	flags.Func("skip", "", opts.addSkip)

	emerge, err := cli.EmergeArgs(flags, args)
	if err != nil {
		return nil, err
	}

	if slices.ContainsFunc(emerge, emergePretend.MatchString) {
		return nil, errPretend
	}

	opts.emerge = emerge

	return opts, nil
}

// addUnit takes the value of --unit.
func (o *options) addUnit(value string) error {
	service, list, found := strings.Cut(value, "=")
	names := strings.Split(list, ",")

	if !found || !serviceName(service) ||
		slices.ContainsFunc(names, func(name string) bool { return !unitfile.Name.MatchString(name) }) {
		return errUnit
	}

	o.units[service] = append(o.units[service], names...)

	return nil
}

// addSkip takes the value of --skip.
func (o *options) addSkip(value string) error {
	if !serviceName(value) {
		return errSkip
	}

	o.skip[value] = true

	return nil
}

// A missing argument to --skip must not swallow a following --dry-run and turn the plan into a conversion.
func serviceName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.Contains(name, "/")
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	// The profiles are in the tree of Portage, which may be mounted on demand.
	root, err := fstab.OpenPortage(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if initsys.Systemd(root) {
		return cli.Write(stdout, "systemd runs this system: nothing to convert\n", cli.ExitOK)
	}

	if !isDir(root, initsys.Runlevels) {
		return fail(stderr, errInit, cli.ExitIncomplete)
	}

	work := &conversion{
		root: root, opts: opts, stdout: stdout, stderr: stderr,
		emerge: &cli.Emerge{
			Stdout: stdout, Stderr: stderr, Command: command, Program: opts.program, Env: nil, Pretend: false,
		},
	}

	return work.run(ctx)
}

// blockDevice is the number of the block device that name leads to.
func blockDevice(root *fsroot.Root, name string) (string, bool) {
	info, err := root.Stat(name)
	if err != nil || info.Mode()&fs.ModeDevice == 0 || info.Mode()&fs.ModeCharDevice != 0 {
		return "", false
	}

	stat, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return "", false
	}

	return fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev)), true
}

func isDir(root *fsroot.Root, name string) bool {
	info, err := root.Stat(name)
	if err != nil {
		return false
	}

	return info.IsDir()
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}
