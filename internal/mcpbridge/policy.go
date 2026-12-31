package mcpbridge

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/inode64/glus/distro"
)

const (
	policyName      = "glus-mcp.json"
	defaultTimeout  = 60
	maximumTimeout  = 300
	defaultOutput   = 64 * 1024
	maximumOutput   = 256 * 1024
	minimumOutput   = 1024
	maximumSymlinks = 40
)

var (
	errPolicy  = errors.New("invalid MCP policy")
	clientName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// Policy limits what diagnostics may disclose and how long they may run.
type Policy struct {
	// Clients are the MCP clients that glus mcp --client names, each with a level of its own.
	Clients        map[string]Client `json:"clients"`
	Redact         []string          `json:"redact"`
	Access         Level             `json:"access"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	MaxOutputBytes int               `json:"max_output_bytes"`
}

// Client is an MCP client that the server is started for by name, as the forced command of the SSH key of one
// person: neither the server nor the helper can tell who connects.
type Client struct {
	// Access replaces the level of the policy for this client.
	Access *Level `json:"access"`
}

// PolicyPath is the policy of the system, which no request can choose, so that elevated requests cannot select their
// own authorization policy: in /etc/portage, or in /etc/glus on Debian and Ubuntu.
func PolicyPath() string {
	return policyPath(SystemRoot)
}

// policyPath is the policy of the system at root.
func policyPath(root string) string {
	return path.Join(distro.DetectDir(root).ConfigDir(), policyName)
}

// LoadPolicy uses conservative defaults without a file for unprivileged use. Elevated use requires a policy
// whose file and parent directories cannot be changed by an unprivileged account.
func LoadPolicy(privileged bool) (Policy, error) {
	return loadPolicy(PolicyPath(), privileged)
}

func loadPolicy(name string, privileged bool) (Policy, error) {
	policy := Policy{
		Clients: nil, Redact: nil, Access: LevelRead, TimeoutSeconds: defaultTimeout, MaxOutputBytes: defaultOutput,
	}

	if privileged {
		err := trustedPath(name)
		if err != nil {
			return policy, err
		}
	} else {
		_, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return policy, nil
		}

		if err != nil {
			return policy, fmt.Errorf("read MCP policy: %w", err)
		}
	}

	file, err := os.Open(name) //nolint:gosec // Fixed by the application, not by an MCP request.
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

// Names reports whether the policy defines the client called name.
func (p Policy) Names(name string) bool {
	_, found := p.Clients[name]

	return found
}

// Level is the access of client, or of the policy for no client. A client the policy does not name gets none, so
// that removing it from the file revokes it at its next request.
func (p Policy) Level(client string) Level {
	if client == "" {
		return p.Access
	}

	entry, found := p.Clients[client]
	if !found || entry.Access == nil {
		return LevelNone
	}

	return *entry.Access
}

// Allows is checked in both the unprivileged server and the helper, which reloads policy for every request.
func (p Policy) Allows(client, tool string) bool {
	found, known := definition(tool)

	return known && found.Level <= p.Level(client)
}

// permit is the command of request when it is valid and the policy lets its client run the tool. The helper checks
// it again, for the policy that it reloads.
func (p Policy) permit(request Request) ([]string, error) {
	command, err := request.Command(SystemRoot)
	if err != nil {
		return nil, err
	}

	if !p.Allows(request.Client, request.Tool) {
		return nil, fmt.Errorf("%w: tool not permitted", errRequest)
	}

	return command, nil
}

func (p Policy) validate() error {
	if p.TimeoutSeconds < 1 || p.TimeoutSeconds > maximumTimeout ||
		p.MaxOutputBytes < minimumOutput || p.MaxOutputBytes > maximumOutput {
		return fmt.Errorf("%w: timeout must be 1..300 seconds and output 1024..262144 bytes", errPolicy)
	}

	if slices.Contains(p.Redact, "") {
		return fmt.Errorf("%w: empty redaction", errPolicy)
	}

	for _, name := range slices.Sorted(maps.Keys(p.Clients)) {
		if !clientName.MatchString(name) {
			return fmt.Errorf("%w: client %q: names use lowercase letters, digits, dots, dashes and underscores",
				errPolicy, name)
		}

		// A client without its own level would get the policy's one, which is not what naming it reads as.
		if p.Clients[name].Access == nil {
			return fmt.Errorf("%w: client %s has no access level", errPolicy, name)
		}
	}

	return nil
}

func decodeLimited(input io.Reader, target any, limit int) error {
	content, err := io.ReadAll(io.LimitReader(input, int64(limit)+1))
	if err != nil {
		return fmt.Errorf("read request: %w", err)
	}

	if len(content) > limit || jsontext.Value(content).Kind() != jsontext.KindBeginObject {
		return errRequest
	}

	// A name given twice, or in another case, would leave two readers of a policy with two answers: v2 refuses both.
	err = jsonv2.Unmarshal(content, target, jsonv2.RejectUnknownMembers(true),
		jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(exactNumber)))
	if err != nil {
		return fmt.Errorf("decode request: %w", err)
	}

	return nil
}

// exactNumber keeps a number of the data of a tool as it was written: a float64 rounds the large integers.
func exactNumber(decoder *jsontext.Decoder, value *any) error {
	if decoder.PeekKind() != jsontext.KindNumber {
		return errors.ErrUnsupported
	}

	number, err := decoder.ReadValue()
	if err != nil {
		return fmt.Errorf("read number: %w", err)
	}

	*value = json.Number(number)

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
