package webappscmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/webapps"
)

var errCopy = errors.New("cannot upgrade the copy")

// executor runs the commands of a run; the tests replace it.
type executor interface {
	// run runs cmd with its output on out and errOut, and returns its exit status, or an error when it did not
	// start.
	run(ctx context.Context, cmd *command, out, errOut io.Writer) (int, error)
	// succeeds runs cmd without its output, and tells whether it exits with 0.
	succeeds(cmd *command) bool
}

// command is a program with its arguments, run in dir with env, as the account as, or as root without one.
type command struct {
	as   *account
	dir  string
	args []string
	env  []string
}

// account is a user that runs commands.
type account struct {
	name, home string
	groups     []uint32
	uid, gid   uint32
}

// String is the command as a shell line: the line itself for a command of the shell.
func (c *command) String() string {
	if len(c.args) == 3 && c.args[0] == shellProgram && c.args[1] == "-c" {
		return c.args[2]
	}

	words := make([]string, 0, len(c.args))
	for _, arg := range c.args {
		words = append(words, cli.ShellWord(arg))
	}

	return strings.Join(words, " ")
}

// describe is the command as the run shows it, with who runs it when that is not root.
func (c *command) describe() string {
	if c.as != nil {
		return "$ " + c.String() + "    (as " + c.as.name + ")"
	}

	return "$ " + c.String()
}

// The actions on a service, and the programs of OpenRC and systemd that run them.
const (
	statusAction = "status"
	stopAction   = "stop"
	startAction  = "start"
	rcService    = "rc-service"
	systemctl    = "systemctl"
)

// serviceCommand runs action (statusAction, stopAction or startAction) on service with the init system.
func serviceCommand(init, service, action string) command {
	args := []string{rcService, service, action}

	switch {
	case init == webapps.Systemd && action == statusAction:
		args = []string{systemctl, "--quiet", "is-active", service}
	case init == webapps.Systemd:
		args = []string{systemctl, action, service}
	case action == statusAction:
		args = []string{rcService, "--quiet", service, action}
	}

	return command{as: nil, dir: "/", args: args, env: os.Environ()}
}

// hostExecutor runs the commands on this system.
type hostExecutor struct{}

func (hostExecutor) run(ctx context.Context, cmd *command, out, errOut io.Writer) (int, error) {
	process, err := hostCommand(ctx, cmd, out, errOut)
	if err != nil {
		return 0, err
	}

	return exitStatus(process.Run())
}

func (hostExecutor) succeeds(cmd *command) bool {
	process, err := hostCommand(context.Background(), cmd, nil, nil)
	if err != nil {
		return false
	}

	status, err := exitStatus(process.Run())

	return err == nil && status == 0
}

func hostCommand(ctx context.Context, cmd *command, out, errOut io.Writer) (*exec.Cmd, error) {
	program, err := exec.LookPath(cmd.args[0])
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	// A process group of its own: the interrupt of a terminal, or the SIGTERM that glus update sends to the group
	// of glus webapps, reaches glus, which stops between commands, and not the command, which it would leave half
	// done.
	attributes := new(syscall.SysProcAttr)
	attributes.Setpgid = true

	if cmd.as != nil {
		attributes.Credential = &syscall.Credential{
			Uid: cmd.as.uid, Gid: cmd.as.gid, Groups: cmd.as.groups, NoSetGroups: false,
		}
	}

	process := exec.CommandContext(ctx, program) //nolint:gosec // Root wrote the definitions that name it.
	process.Args, process.Dir, process.Env = cmd.args, cmd.dir, cmd.env
	process.Stdout, process.Stderr, process.SysProcAttr = out, errOut, attributes

	return process, nil
}

// exitStatus is the exit status of a command that ran, -1 when a signal killed it, or the error that kept it from
// running.
func exitStatus(err error) (int, error) {
	exited, ok := errors.AsType[*exec.ExitError](err)
	if ok {
		return exited.ExitCode(), nil
	}

	if err != nil {
		return 0, fmt.Errorf("%w", err)
	}

	return 0, nil
}

// ownerOf is the account that owns name, with its primary group and the others. It refuses a link that another account
// made, unless root did: a web server that puts a link to a file of root in place of its own would have root run the
// commands on code that it chose. For the same reason it refuses root when heldByRoot does.
func ownerOf(name string) (*account, error) {
	maker, err := uidOf(name, os.Lstat)
	if err != nil {
		return nil, err
	}

	uid, err := uidOf(name, os.Stat)
	if err != nil {
		return nil, err
	}

	if maker != 0 && maker != uid {
		return nil, fmt.Errorf("%w: %s is a link that neither root nor the owner of its target made", errCopy, name)
	}

	if uid == 0 {
		err = heldByRoot(name)
		if err != nil {
			return nil, err
		}
	}

	found, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return nil, fmt.Errorf("%w: the owner of %s: %w", errCopy, name, err)
	}

	// The owner's primary group, not the file's, which may be one the owner is not in.
	gid, err := strconv.ParseUint(found.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("%w: the group of %s: %w", errCopy, found.Username, err)
	}

	ids, err := found.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("%w: the groups of %s: %w", errCopy, found.Username, err)
	}

	groups := make([]uint32, 0, len(ids))

	for _, id := range ids {
		number, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%w: the groups of %s: %w", errCopy, found.Username, err)
		}

		groups = append(groups, uint32(number))
	}

	return &account{name: found.Username, home: found.HomeDir, groups: groups, uid: uid, gid: uint32(gid)}, nil
}

// heldByRoot fails when an account other than root owns the directory of name, a file of root, or that of the file that
// name leads to: that account may have moved the file there, or put a link in place of the directory.
func heldByRoot(name string) error {
	target, err := filepath.EvalSymlinks(name)
	if err != nil {
		return fmt.Errorf("%w: %w", errCopy, err)
	}

	for _, dir := range []string{filepath.Dir(name), filepath.Dir(target)} {
		uid, err := uidOf(dir, os.Lstat)
		if err != nil {
			return err
		}

		if uid != 0 {
			return fmt.Errorf("%w: %s belongs to root, but %s to another account, which may have put it there: "+
				"chown the file to the account that runs the application, or the directory to root", errCopy, name, dir)
		}
	}

	return nil
}

// uidOf is the user that owns name, as stat describes it.
func uidOf(name string, stat func(string) (fs.FileInfo, error)) (uint32, error) {
	info, err := stat(name)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errCopy, err)
	}

	owned, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("%w: no owner for %s", errCopy, name)
	}

	return owned.Uid, nil
}

// userName is the name of the user uid, or uid itself when it is already a name.
func userName(uid string) (string, error) {
	_, err := strconv.Atoi(uid)
	if err != nil {
		return uid, nil //nolint:nilerr // Not a number: webapp-config takes the name as it is.
	}

	found, err := user.LookupId(uid)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errCopy, err)
	}

	return found.Username, nil
}

// groupName is the name of the group gid, or gid itself when it is already a name.
func groupName(gid string) (string, error) {
	_, err := strconv.Atoi(gid)
	if err != nil {
		return gid, nil //nolint:nilerr // Not a number: webapp-config takes the name as it is.
	}

	found, err := user.LookupGroupId(gid)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errCopy, err)
	}

	return found.Name, nil
}
