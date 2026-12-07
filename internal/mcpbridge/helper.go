package mcpbridge

import (
	"bytes"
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

const helperResponseLimit = maximumOutput * 12 // Two streams, each with up to six-byte JSON escapes.

var errHelper = errors.New("diagnostic helper failed; check its installation, policy, privileges and local logs")

const helperUsage = `usage: glus mcp-helper

Read one bounded diagnostic request on standard input and return one JSON result.
Used by glus mcp; elevated use requires /etc/portage/glus-mcp.json.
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
		return cli.Write(stderr, "glus mcp-helper: setuid execution is not supported\n", cli.ExitUsage)
	}

	policy, err := LoadPolicy(os.Geteuid() == 0)
	if err != nil {
		return cli.Write(stderr, "glus mcp-helper: "+err.Error()+"\n", cli.ExitUsage)
	}

	binary, err := os.Executable()
	if err == nil && os.Geteuid() == 0 {
		err = trustedPath(binary)
	}

	if err != nil {
		return cli.Write(stderr, "glus mcp-helper: "+err.Error()+"\n", cli.ExitUsage)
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

		return cli.Write(stderr, "glus mcp-helper: invalid request\n", cli.ExitUsage)
	}

	command, err := request.Command()
	if err != nil || !policy.Allows(request.Tool) {
		return cli.Write(stderr, "glus mcp-helper: diagnostic not permitted\n", cli.ExitUsage)
	}

	release, audit, err := helperGuard()
	if err != nil {
		return cli.Write(stderr, "glus mcp-helper: "+err.Error()+"\n", cli.ExitIncomplete)
	}
	defer release()

	audit("start", request.Tool, 0)

	status, out, errOut, err := process(ctx, binary, command, nil, policy.MaxOutputBytes, syscall.SIGKILL)

	result := policy.result(status, out, errOut)
	if err != nil {
		result = Result{
			ExitCode: cli.ExitIncomplete, Data: nil, Text: "", Truncated: false,
			Diagnostics: "Diagnostic could not finish; check the local system logs.",
		}
	}

	audit("finish", request.Tool, result.ExitCode)

	err = waitIO(ctx, func() error { return json.NewEncoder(stdout).Encode(result) })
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

// helperGuard serializes privileged queries across clients and requires a local audit trail.
func helperGuard() (func(), func(string, string, int), error) {
	if os.Geteuid() != 0 {
		return func() {}, func(string, string, int) {}, nil
	}

	lock, err := diagnosticLock()
	if err != nil {
		return nil, nil, err
	}

	logger, err := syslog.New(syslog.LOG_AUTHPRIV|syslog.LOG_INFO, "glus-mcp")
	if err != nil {
		_ = lock.Close() //nolint:errcheck // Closing releases the lock even on failure.

		return nil, nil, fmt.Errorf("open audit log: %w", err)
	}

	uid := "0"

	value, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	if err == nil {
		uid = strconv.FormatUint(value, 10)
	}

	audit := func(event, tool string, status int) {
		_ = logger.Info( //nolint:errcheck // Syslog has no delivery acknowledgement.
			fmt.Sprintf("uid=%s event=%s tool=%s exit=%d", uid, event, tool, status),
		)
	}
	release := func() {
		_ = logger.Close() //nolint:errcheck // No buffered output.
		_ = lock.Close()   //nolint:errcheck // Releases the lock.
	}

	return release, audit, nil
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
	_, err := request.Command()
	if err != nil || !policy.Allows(request.Tool) {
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
