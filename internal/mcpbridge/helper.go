package mcpbridge

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/syslog"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/inode64/glus/internal/cli"
)

const helperResponseLimit = maximumOutput * 12 // Maximum complete JSON reply, including its envelope and newline.

var (
	errHelper = errors.New("diagnostic helper failed; check its installation, policy, privileges and local logs")
	errAudit  = errors.New("audit log unavailable")
)

// helperCommand is the name of the helper in its messages.
const helperCommand = "glus mcp-helper"

const helperUsage = `usage: glus mcp-helper

Read one bounded diagnostic request on standard input and return one JSON result.
Used by glus mcp; elevated use requires /etc/portage/glus-mcp.json, or /etc/glus/glus-mcp.json on Debian
and Ubuntu.
No command-line arguments, arbitrary commands or caller environment are accepted.
`

// Helper is the single-request privilege boundary. It validates policy and input independently of MCP.
func Helper(ctx context.Context, args []string, stdin io.ReadCloser, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if len(args) == 1 && args[0] == "--help" {
			return cli.Write(stdout, helperUsage, cli.ExitOK)
		}

		return cli.Write(stderr, helperUsage, cli.ExitUsage)
	}

	if os.Getuid() != os.Geteuid() {
		return cli.Write(stderr, helperCommand+": setuid execution is not supported\n", cli.ExitUsage)
	}

	policy, err := LoadPolicy(os.Geteuid() == 0)
	if err != nil {
		return cli.Fail(stderr, helperCommand, err, cli.ExitUsage)
	}

	binary, err := os.Executable()
	if err == nil && os.Geteuid() == 0 {
		err = trustedPath(binary)
	}

	if err != nil {
		return cli.Fail(stderr, helperCommand, err, cli.ExitUsage)
	}

	return serveHelper(ctx, policy, binary, stdin, stdout, stderr)
}

func serveHelper(ctx context.Context, policy Policy, binary string, stdin io.ReadCloser, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(policy.TimeoutSeconds)*time.Second)
	defer cancel()

	stop := context.AfterFunc(ctx, func() { _ = stdin.Close() }) //nolint:errcheck // Unblocks an abandoned request.
	defer stop()

	var request Request

	err := waitIO(ctx, func() error { return decodeLimited(stdin, &request, MaxRequest) })
	if err != nil {
		if ctx.Err() != nil {
			return cli.ExitIncomplete
		}

		return cli.Write(stderr, helperCommand+": invalid request\n", cli.ExitUsage)
	}

	command, err := policy.permit(request)
	if err != nil {
		return cli.Write(stderr, helperCommand+": diagnostic not permitted\n", cli.ExitUsage)
	}

	release, audit, err := helperGuard(ctx, request.Client)
	if err != nil {
		return cli.Fail(stderr, helperCommand, err, cli.ExitIncomplete)
	}
	defer release()

	err = audit("start", request.Tool, 0)
	if err != nil {
		return cli.ExitIncomplete
	}

	result := policy.diagnose(ctx, binary, command)

	encoded, encodeErr := result.reply()
	if encodeErr != nil {
		result.ExitCode = cli.ExitIncomplete
	}

	err = audit("finish", request.Tool, result.ExitCode)
	if err != nil || encodeErr != nil {
		return cli.ExitIncomplete
	}

	err = waitIO(ctx, func() error {
		_, writeErr := stdout.Write(encoded)
		if writeErr != nil {
			return fmt.Errorf("write diagnostic result: %w", writeErr)
		}

		return nil
	})
	if err != nil {
		return cli.ExitIncomplete
	}

	return cli.ExitOK
}

// Inherited stdio can block in a syscall that Close cannot interrupt. The single-request helper must
// return to main and exit at its deadline, even when its peer stops writing requests or reading replies.
func waitIO(ctx context.Context, operation func() error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("helper stream: %w", ctx.Err())
	}

	finished := make(chan error, 1)
	go func() { finished <- operation() }()

	select {
	case err := <-finished:
		if err != nil {
			return fmt.Errorf("helper stream: %w", err)
		}

		return nil
	case <-ctx.Done():
		return fmt.Errorf("helper stream: %w", ctx.Err())
	}
}

// helperGuard serializes privileged queries across clients and requires a local audit trail, which names the
// policy client the request was made for.
func helperGuard(ctx context.Context, client string) (func(), func(string, string, int) error, error) {
	if os.Geteuid() != 0 {
		return func() {}, func(string, string, int) error { return nil }, nil
	}

	lock, err := diagnosticLock()
	if err != nil {
		return nil, nil, err
	}

	var logger *syslog.Writer

	err = waitIO(ctx, func() error {
		var connectErr error

		logger, connectErr = syslog.New(syslog.LOG_AUTHPRIV|syslog.LOG_INFO, "glus-mcp")
		if connectErr != nil {
			return fmt.Errorf("open audit log: %w", connectErr)
		}

		return nil
	})
	if err != nil || logger == nil {
		_ = lock.Close() //nolint:errcheck // Closing releases the lock even on failure.

		return nil, nil, errors.Join(errAudit, err)
	}

	uid := "0"

	value, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	if err == nil {
		uid = strconv.FormatUint(value, 10)
	}

	audit := func(event, tool string, status int) error {
		return recordAudit(ctx, logger, uid, client, event, tool, status)
	}
	release := func() {
		_ = lock.Close() //nolint:errcheck // Releases the lock before attempting to close a stalled logger.
		// syslog.Close shares the writer's mutex and can block behind a stalled write. Process exit closes its FD.
		_ = waitIO(ctx, logger.Close) //nolint:errcheck // Cleanup must not extend the request's deadline.
	}

	return release, audit, nil
}

// recordAudit writes one event. The client is only one the policy names, so it needs no quoting.
func recordAudit(ctx context.Context, logger io.Writer, uid, client, event, tool string, status int) error {
	return waitIO(ctx, func() error {
		_, err := fmt.Fprintf(logger, "uid=%s client=%s event=%s tool=%s exit=%d", uid, cmp.Or(client, "-"), event,
			tool, status)
		if err != nil {
			return fmt.Errorf("write audit log: %w", err)
		}

		return nil
	})
}

func diagnosticLock() (*os.File, error) {
	fd, err := syscall.Open("/run/lock/glus-mcp.lock", syscall.O_CREAT|syscall.O_WRONLY|syscall.O_CLOEXEC|
		syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open diagnostic lock: %w", err)
	}

	lock := os.NewFile(uintptr(fd), "glus-mcp.lock")

	var stat syscall.Stat_t

	err = syscall.Fstat(fd, &stat)
	if err == nil && (stat.Uid != 0 || stat.Mode&syscall.S_IFMT != syscall.S_IFREG || stat.Mode&0o077 != 0) {
		err = errPolicy
	}

	if err == nil {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	}

	if err != nil {
		_ = lock.Close() //nolint:errcheck // Releases any lock.

		return nil, fmt.Errorf("diagnostic busy or unsafe lock: %w", err)
	}

	return lock, nil
}

// Call invokes only the single-request helper. Elevation always uses the installed path, never a path from a client.
func Call(ctx context.Context, request Request, policy Policy, binary string, elevated bool) (Result, error) {
	_, err := policy.permit(request)
	if err != nil {
		return Result{}, errRequest
	}

	encoded, err := json.Marshal(request)
	if err != nil {
		return Result{}, fmt.Errorf("encode diagnostic: %w", err)
	}

	args := []string{"mcp-helper"}
	if elevated {
		binary, args = sudoBinary, []string{"-n", "--", InstalledBinary, "mcp-helper"}
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(policy.TimeoutSeconds)*time.Second+processGrace)
	defer cancel()
	// Let the helper cancel its diagnostic's separate process group before it exits.
	status, out, _, err := process(ctx, binary, args, bytes.NewReader(encoded), helperResponseLimit, syscall.SIGTERM)
	if err != nil || status != cli.ExitOK || out.exceeded {
		return Result{}, errHelper
	}

	var result Result

	err = decodeLimited(bytes.NewReader(out.buffer.Bytes()), &result, helperResponseLimit)
	if err != nil {
		return result, fmt.Errorf("decode diagnostic result: %w", err)
	}

	return result, nil
}
