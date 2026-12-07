package mcpbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const (
	// PolicyPath is fixed so elevated requests cannot select their own authorization policy.
	PolicyPath      = "/etc/portage/glus-mcp.json"
	defaultTimeout  = 60
	maximumTimeout  = 300
	defaultOutput   = 64 * 1024
	maximumOutput   = 256 * 1024
	minimumOutput   = 1024
	maximumSymlinks = 40
)

var errPolicy = errors.New("invalid MCP policy")

// Policy limits what diagnostics may disclose and how long they may run.
type Policy struct {
	Tools          []string `json:"tools"`
	Redact         []string `json:"redact"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	MaxOutputBytes int      `json:"max_output_bytes"`
}

// LoadPolicy uses conservative defaults without a file for unprivileged use. Elevated use requires a policy
// whose file and parent directories cannot be changed by an unprivileged account.
func LoadPolicy(privileged bool) (Policy, error) {
	return loadPolicy(PolicyPath, privileged)
}

func loadPolicy(name string, privileged bool) (Policy, error) {
	policy := Policy{
		Tools: []string{doctorTool, securityTool, statusTool, queryTool, historyTool}, Redact: nil,
		TimeoutSeconds: defaultTimeout, MaxOutputBytes: defaultOutput,
	}

	if privileged {
		err := trustedPath(name)
		if err != nil {
			return policy, err
		}
	}

	file, err := os.Open(name) //nolint:gosec // Fixed by the application, not by an MCP request.
	if errors.Is(err, fs.ErrNotExist) && !privileged {
		return policy, nil
	}

	if err != nil {
		return policy, fmt.Errorf("read MCP policy: %w", err)
	}

	defer file.Close() //nolint:errcheck // Read only.

	err = decodeLimited(file, &policy, MaxRequest)
	if err != nil {
		return policy, fmt.Errorf("%w: %w", errPolicy, err)
	}

	return policy, policy.validate()
}

// Allows is checked in both the unprivileged server and the helper, which reloads policy for every request.
func (p Policy) Allows(tool string) bool { return slices.Contains(p.Tools, tool) }

func (p Policy) validate() error {
	if p.TimeoutSeconds < 1 || p.TimeoutSeconds > maximumTimeout ||
		p.MaxOutputBytes < minimumOutput || p.MaxOutputBytes > maximumOutput {
		return fmt.Errorf("%w: timeout must be 1..300 seconds and output 1024..262144 bytes", errPolicy)
	}

	known := Definitions()
	for index, name := range p.Tools {
		if slices.Contains(p.Tools[:index], name) || !slices.ContainsFunc(known, func(d Definition) bool {
			return d.Name == name
		}) {
			return fmt.Errorf("%w: unknown or repeated tool", errPolicy)
		}
	}

	if slices.Contains(p.Redact, "") {
		return fmt.Errorf("%w: empty redaction", errPolicy)
	}

	return nil
}

func decodeLimited(input io.Reader, target any, limit int) error {
	content, err := io.ReadAll(io.LimitReader(input, int64(limit)+1))
	if err != nil {
		return fmt.Errorf("read request: %w", err)
	}

	if len(content) > limit || !bytes.HasPrefix(bytes.TrimSpace(content), []byte("{")) {
		return errRequest
	}

	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()

	err = decoder.Decode(target)
	if err != nil {
		return fmt.Errorf("decode request: %w", err)
	}

	_, err = decoder.Token()
	if !errors.Is(err, io.EOF) {
		return errRequest
	}

	return nil
}

// trustedPath checks every symlink hop and ancestor, including merged-usr paths.
func trustedPath(name string) error {
	if !filepath.IsAbs(name) {
		return errPolicy
	}

	pending := strings.Split(name, string(filepath.Separator))
	current := string(filepath.Separator)
	links := 0

	for len(pending) > 0 {
		component := pending[0]
		pending = pending[1:]
		current = filepath.Join(current, component)

		info, err := trustedEntry(current)
		if err != nil {
			return fmt.Errorf("trusted MCP path: %w", err)
		}

		if info.Mode()&fs.ModeSymlink != 0 {
			links++
			if links > maximumSymlinks {
				return fmt.Errorf("%w: too many symbolic links", errPolicy)
			}

			target, err := os.Readlink(current)
			if err != nil {
				return fmt.Errorf("trusted MCP path: %w", err)
			}

			current = filepath.Dir(current)
			if filepath.IsAbs(target) {
				current = string(filepath.Separator)
			}

			pending = append(strings.Split(target, string(filepath.Separator)), pending...)

			continue
		}
	}

	return nil
}

func trustedEntry(name string) (fs.FileInfo, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("trusted MCP path: %w", err)
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 {
		return nil, fmt.Errorf("%w: %s must be owned by root", errPolicy, name)
	}

	if info.Mode()&fs.ModeSymlink == 0 &&
		(info.Mode().Perm()&0o022 != 0 || !info.IsDir() && !info.Mode().IsRegular()) {
		return nil, fmt.Errorf("%w: %s must be a regular file or directory without group or other write access",
			errPolicy, name)
	}

	return info, nil
}
