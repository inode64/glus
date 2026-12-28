package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// NoAsk is the option of emerge that turns off the --ask of EMERGE_DEFAULT_OPTS: glus runs emerge without a terminal,
// where it refuses to ask.
const NoAsk = "--ask=n"

// escapes are the sequences of color and of the cursor that emerge writes.
var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// ErrEmergeArguments reports words before -- that are not options.
var ErrEmergeArguments = errors.New("the options of emerge go after --")

// Uncolored is what emerge writes without its colors, which it writes to a pipe too with --color=y, as
// EMERGE_DEFAULT_OPTS may say, and without the sequences that move the cursor.
func Uncolored(text string) string {
	return escapes.ReplaceAllString(text, "")
}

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
// empty when it is the running system. A relative root is that of the working directory, as fsroot.New opens it, so
// that "." in a mounted system is that system and not /.
func Elsewhere(root string) string {
	if root == "" {
		return ""
	}

	abs, err := filepath.Abs(root)
	if err != nil || abs != "/" {
		return root
	}

	return ""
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
// pretends, or else --ask=n before them all, then the targets after --, and returns its exit status; with no targets,
// it runs nothing. A line of Stdout tells the command before it runs, and what keeps emerge from running or ending goes
// to Stderr, with ExitIncomplete.
func (e *Emerge) Run(ctx context.Context, environ, options, action, targets []string) int {
	if len(targets) == 0 {
		return ExitOK
	}

	args := slices.Concat(options, action)
	if e.Pretend {
		args = append(args, "--pretend")
	} else {
		args = slices.Concat([]string{NoAsk}, args)
	}

	args = slices.Concat(args, []string{"--"}, targets)

	status := Write(e.Stdout, "emerge "+strings.Join(args, " ")+"\n", ExitOK)
	if status != ExitOK {
		return status
	}

	cmd, err := Program(ctx, e.Program, args...)
	if err != nil {
		return e.fail(err)
	}

	env := e.Env
	if env == nil {
		env = os.Environ()
	}

	cmd.Env = slices.Concat(env, environ)
	cmd.Stdout, cmd.Stderr = e.Stdout, e.Stderr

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

// Program is the command that runs a program of the system, as PATH finds it, or a fake of the tests. The program gets
// a signal of the terminal or of glus update itself, which ends its process group; a cancellation that reaches glus
// alone passes on to it as the SIGTERM that lets it clean up.
func Program(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	found, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", name, err)
	}

	cmd := exec.CommandContext(ctx, found, args...) //nolint:gosec // A program of the system, as PATH finds it.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }

	return cmd, nil
}

func (e *Emerge) fail(err error) int {
	return Fail(e.Stderr, e.Command, err, ExitIncomplete)
}
