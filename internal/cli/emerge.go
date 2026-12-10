package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
)

// ErrEmergeArguments reports words before -- that are not options.
var ErrEmergeArguments = errors.New("the options of emerge go after --")

// EmergeArgs parses args with flags, and returns the options of emerge that follow -- after those of the command.
func EmergeArgs(flags *flag.FlagSet, args []string) ([]string, error) {
	err := flags.Parse(args)
	if err != nil {
		return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
	}

	rest := flags.Args()
	if len(rest) > 0 && (len(args) == len(rest) || args[len(args)-len(rest)-1] != "--") {
		return nil, ErrEmergeArguments
	}

	return rest, nil
}

// Elsewhere is root when it is the --root of another system than the running one, which emerge does not act on, or
// empty when it is the running system.
func Elsewhere(root string) string {
	if fsroot.Clean(root) == "/" {
		return ""
	}

	return root
}

// Emerge runs emerge for a command of glus.
type Emerge struct {
	Stdout, Stderr io.Writer
	// Command names the command of glus in the errors, such as "glus revdep".
	Command string
	// Program is emerge, as PATH finds it, or a fake of the tests.
	Program string
	// Env is the environment of emerge; nil is that of glus.
	Env     []string
	Pretend bool
}

// Run runs emerge with environ added to its environment, and with options, then action, then --pretend when it
// pretends, then the targets after --, and returns its exit status; with no targets, it runs nothing. A line of
// Stdout tells the command before it runs, and what keeps emerge from running or ending goes to Stderr, with
// ExitIncomplete.
func (e *Emerge) Run(ctx context.Context, environ, options, action, targets []string) int {
	if len(targets) == 0 {
		return ExitOK
	}

	args := slices.Concat(options, action)
	if e.Pretend {
		args = append(args, "--pretend")
	}

	args = slices.Concat(args, []string{"--"}, targets)

	status := Write(e.Stdout, "emerge "+strings.Join(args, " ")+"\n", ExitOK)
	if status != ExitOK {
		return status
	}

	program, err := exec.LookPath(e.Program)
	if err != nil {
		return e.fail(err)
	}

	env := e.Env
	if env == nil {
		env = os.Environ()
	}

	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // emerge, as PATH finds it.
	cmd.Env = slices.Concat(env, environ)
	cmd.Stdout, cmd.Stderr = e.Stdout, e.Stderr
	// emerge gets a signal of the terminal or of glus update itself, which ends its process group; a cancellation
	// that reaches glus alone passes on to it as the SIGTERM that lets it clean up.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }

	err = cmd.Run()

	exited, ok := errors.AsType[*exec.ExitError](err)
	if ok && exited.ExitCode() > 0 {
		return exited.ExitCode()
	}

	if err != nil {
		return e.fail(err)
	}

	return ExitOK
}

func (e *Emerge) fail(err error) int {
	return Fail(e.Stderr, e.Command, err, ExitIncomplete)
}
