package mcpbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"

	"github.com/inode64/glus/internal/cli"
)

const (
	// InstalledBinary is also the exact executable authorized by the example sudoers rule.
	InstalledBinary = "/usr/sbin/glus"
	sudoBinary      = "/usr/bin/sudo"
	processGrace    = time.Second
)

func cleanEnvironment() []string {
	return []string{
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "LANG=C", "HOME=/",
		"NO_COLOR=1", "NOCOLOR=true",
	}
}

func (p Policy) diagnose(ctx context.Context, binary string, command []string) Result {
	status, out, errOut, err := process(ctx, binary, command, nil, p.MaxOutputBytes, syscall.SIGKILL)
	if err != nil {
		return Result{
			ExitCode: cli.ExitIncomplete, Data: nil, Text: "", Truncated: false,
			Diagnostics: "Diagnostic could not finish; check the local system logs.",
		}
	}

	return p.result(status, out, errOut)
}

// process uses a private process group so cancellation also stops the diagnostic's subprocesses.
func process(ctx context.Context, binary string, args []string, input io.Reader, limit int, signal syscall.Signal) (int,
	*limitedBuffer, *limitedBuffer, error,
) {
	stdout := &limitedBuffer{buffer: bytes.Buffer{}, limit: limit, exceeded: false}
	stderr := &limitedBuffer{buffer: bytes.Buffer{}, limit: limit, exceeded: false}
	cmd := exec.CommandContext(ctx, binary, args...) //nolint:gosec // Fixed executable and validated arguments.
	cmd.Env, cmd.Dir, cmd.Stdin = cleanEnvironment(), "/", input
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = new(syscall.SysProcAttr)
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = processGrace
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}

		return syscall.Kill(-cmd.Process.Pid, signal)
	}

	err := cmd.Run()
	if cmd.Process != nil {
		// WaitDelay closes inherited pipes after the parent exits, but leaves its children alive.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) //nolint:errcheck // The group may already be gone.
	}

	if ctx.Err() != nil {
		return cli.ExitIncomplete, stdout, stderr, fmt.Errorf("diagnostic cancelled: %w", ctx.Err())
	}

	if exited, ok := errors.AsType[*exec.ExitError](err); ok {
		status := exited.ExitCode()
		if status < 0 {
			return cli.ExitIncomplete, stdout, stderr, fmt.Errorf("diagnostic killed: %w", err)
		}

		return status, stdout, stderr, nil
	}

	if err != nil {
		return cli.ExitIncomplete, stdout, stderr, fmt.Errorf("run diagnostic: %w", err)
	}

	return cli.ExitOK, stdout, stderr, nil
}
