package openrc

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
)

const (
	devNull = "/dev/null"
	// readable is the bit of a mode that lets everyone read.
	readable = 0o004
	// anyExec are the bits of a mode that let someone run a file.
	anyExec = 0o111
)

// follower notes what a script does, and answers what it asks of the system.
type follower struct {
	root *fsroot.Root
	// umask is the last one that the script set.
	umask string
	// private is a file of settings that it read and not everyone may read.
	private string
	// complaint is the last error that the script told, and refused the first thing that cannot be followed.
	complaint string
	refused   scriptError
	// calls are the programs that it would have run since the last step, exports the variables that each one gets,
	// and limits those of ulimit.
	calls   [][]string
	exports []map[string]string
	limits  [][2]string
	// failing is the number of the program that fails, or zero.
	failing int
}

// silence is /dev/null, and where the output of the script goes.
type silence struct{}

func (silence) Read([]byte) (int, error)          { return 0, io.EOF }
func (silence) Write(content []byte) (int, error) { return len(content), nil }
func (silence) Close() error                      { return nil }

// refuse stops the script, which does something that a unit cannot tell.
func (f *follower) refuse(text string) error {
	if f.refused == "" {
		f.refused = scriptError(text)
	}

	return f.refused
}

// call notes the settings of the process that the shell makes itself: they would be those of the daemon.
func (f *follower) call(_ context.Context, args []string) ([]string, error) {
	const pair = 3

	switch {
	case args[0] == "umask" && len(args) > 1:
		f.umask = args[1]
	case args[0] == "ulimit" && len(args) == pair:
		f.limits = append(f.limits, [2]string{args[1], args[2]})

		return []string{"true"}, nil
	case args[0] == "ulimit":
		return nil, f.refuse("runs " + strings.Join(args, " "))
	}

	return args, nil
}

// exec answers for the functions of openrc-run and notes the programs, as if they ended well.
func (f *follower) exec(ctx context.Context, args []string) error {
	name := args[0]
	bare := strings.TrimPrefix(name, "v")

	switch {
	case slices.Contains([]string{"eend", "ewend"}, bare):
		return f.ended(args[1:])
	case slices.Contains([]string{"eerror", "eerrorn"}, bare):
		f.complaint = cmp.Or(strings.Join(args[1:], " "), f.complaint)

		return nil
	case slices.Contains([]string{
		"ebegin", "einfo", "einfon", "ewarn", "ewarnn", "eindent", "eoutdent", "service_set_value",
	}, bare):
		return nil
	// The service does not run yet.
	case strings.HasPrefix(name, "service_"):
		return failure(1)
	case !path.IsAbs(name) && !slices.Contains([]string{
		startStop, supervise, checkpath, "chmod", "chown", "cp", "install", "ln", "mkdir", "modprobe", "mv", "rm",
		"setfacl", "sleep", "sysctl", "touch",
	}, name):
		return f.refuse("runs " + name)
	}

	shell := interp.HandlerCtx(ctx)

	_, ignored := shell.Stdout.(silence)
	// The script of PHP-FPM keeps what the test of the settings tells, to show it if the test fails.
	if !ignored && (path.Base(name) != "php-fpm" || args[len(args)-1] != "--test") {
		return f.refuse("reads what " + name + " tells")
	}

	return f.note(&shell, slices.Clone(args))
}

// note adds a program to those that the script runs, with what the shell gives it: a unit has one directory, one
// umask and no input for all its commands.
func (f *follower) note(shell *interp.HandlerContext, args []string) error {
	name, starts := args[0], daemonize(args)

	switch {
	case reads(shell.Stdin):
		return f.refuse("gives an input to " + name)
	case shell.Dir != "/" && !starts:
		return f.refuse("runs " + name + " in " + shell.Dir)
	case shell.Dir != "/":
		args = slices.Insert(args, 1, "--chdir", shell.Dir)
	case f.umask != "" && !starts && name != checkpath:
		return f.refuse("runs " + name + " with the umask " + f.umask)
	}

	f.calls, f.exports = append(f.calls, args), append(f.exports, exported(shell.Env.Each))
	if len(f.calls) == f.failing {
		return failure(1)
	}

	return nil
}

// reads tells whether a program would read something from input. An empty line only answers a question.
func reads(input io.Reader) bool {
	if input == nil {
		return false
	}

	content, err := io.ReadAll(io.LimitReader(input, scriptLimit))

	return err != nil || len(bytes.TrimSpace(content)) > 0
}

// exported are the variables that a program gets.
func exported(variables iter.Seq2[string, expand.Variable]) map[string]string {
	result := map[string]string{}

	for name, value := range variables {
		if value.IsSet() && value.Exported {
			result[name] = value.String()
		} else {
			delete(result, name)
		}
	}

	return result
}

// failure makes a program return status, and the script go on.
func failure(status uint8) error {
	return fmt.Errorf("the program failed: %w", interp.ExitStatus(status))
}

// ended answers for eend: its status is that of its first argument, and it tells the rest when that is an error.
func (f *follower) ended(args []string) error {
	if len(args) == 0 {
		return nil
	}

	status, err := strconv.ParseUint(args[0], 10, 8)
	if status == 0 && err == nil {
		return nil
	}

	f.complaint = cmp.Or(strings.Join(args[1:], " "), f.complaint)

	return failure(uint8(status))
}

// open reads the files of the system. A script that writes one does more than start a daemon.
func (f *follower) open(_ context.Context, name string, flag int, _ fs.FileMode) (io.ReadWriteCloser, error) {
	name = path.Join("/", name)

	switch {
	case name == devNull:
		return silence{}, nil
	case flag&(os.O_WRONLY|os.O_RDWR) != 0:
		return nil, f.refuse("writes " + name)
	}

	info, err := f.root.Stat(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	if !info.Mode().IsRegular() {
		return nil, f.refuse("reads " + name)
	}

	if fsroot.Within(name, initsys.Settings) && info.Mode()&readable == 0 {
		f.private = name
	}

	file, err := f.root.Open(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}

	return file, nil
}

// lasting tells whether name is still there after a restart. What the service made in /run is there now, and the
// script makes it only when it is not, as it loads a module.
func lasting(name string) bool {
	return !fsroot.WithinAny(name, "/run", "/var/run", "/var/lock", "/tmp", "/dev/shm", "/sys/module")
}

func (f *follower) stat(_ context.Context, name string, follow bool) (fs.FileInfo, error) {
	name = path.Join("/", name)

	if !lasting(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}

	if follow {
		return f.root.Stat(name)
	}

	return f.root.Lstat(name)
}

// access answers as root, who reads and writes everything and runs what someone can run.
func (f *follower) access(ctx context.Context, name string, mode interp.AccessMode) error {
	info, err := f.stat(ctx, name, true)
	if err != nil {
		return err
	}

	if mode&interp.AccessExec != 0 && info.Mode()&anyExec == 0 {
		return &fs.PathError{Op: "access", Path: name, Err: fs.ErrPermission}
	}

	return nil
}

// readDir reads the directories of the settings. The files of another one may be others at the next start.
func (f *follower) readDir(_ context.Context, name string) ([]fs.DirEntry, error) {
	name = path.Join("/", name)

	entries, err := f.root.ReadDir(name)
	// A word such as [::]:80 is a pattern too, for the files of the directory where the script runs.
	if err == nil && name != "/" && !fsroot.Within(name, "/etc") {
		return nil, f.refuse("takes the files that " + name + " has now")
	}

	return entries, err
}
