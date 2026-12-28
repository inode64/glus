// Package mcpbridge limits the diagnostics available to MCP clients, independently of the MCP transport.
package mcpbridge

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/inode64/glus/distro"
)

const (
	updateCommand = "update"
	auditTool     = "audit"
	planTool      = "plan"
	// MaxRequest bounds both a helper request and an MCP frame.
	MaxRequest   = 16 * 1024
	maxArgument  = 512
	doctorTool   = "doctor"
	securityTool = "security"
	statusTool   = "status"
	queryTool    = "query"
	historyTool  = "history"
	logsTool     = "logs"
	jsonFlag     = "--json"
	// SystemRoot is the system that the diagnostics read, and the one whose distribution the requests are checked for.
	SystemRoot = "/"
)

// The parameters of the tools, the question of query that takes a path, and the period of history by default.
const (
	questionParam   = "question"
	targetParam     = "target"
	sinceParam      = "since"
	runParam        = "run"
	stepParam       = "step"
	scopeParam      = "scope"
	belongsQuestion = "belongs"
)

var (
	errRequest       = errors.New("invalid diagnostic request")
	runReference     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	stepReference    = regexp.MustCompile(`^(standalone|\d{1,6})$`)
	packageReference = regexp.MustCompile(`^[A-Za-z0-9_+./:=*?!^<>~\[\]-]+$`)
)

// Request names a diagnostic, never a program, environment or command line.
type Request struct {
	Arguments map[string]string `json:"arguments"`
	Tool      string            `json:"tool"`
	// Client is the policy client the server was started for, whose level applies; empty for the policy's own.
	Client string `json:"client,omitempty"`
}

// Definition describes the finite input accepted by a diagnostic.
type Definition struct {
	Name         string
	Description  string
	Parameters   map[string][]string
	Descriptions map[string]string
	Required     []string
	// Level is the access a client needs for the diagnostic.
	Level Level
}

// Definitions are the available diagnostics; the policy's levels decide which ones a caller may use.
func Definitions() []Definition {
	return []Definition{
		{
			Name: doctorTool, Descriptions: nil,
			Description: "Check maintenance needs without changing the system.",
			Parameters:  nil,
			Required:    nil,
			Level:       LevelRead,
		},
		{
			Name:         auditTool,
			Description:  "Check accounts and file permissions without changing them. May expose account information.",
			Parameters:   nil,
			Descriptions: nil,
			Required:     nil,
			Level:        LevelBackup,
		},
		{
			Name:         securityTool,
			Description:  "List security fixes for installed packages: GLSA, or apt's -security pocket on Debian.",
			Parameters:   nil,
			Descriptions: nil,
			Required:     nil,
			Level:        LevelRead,
		},
		{
			Name:         statusTool,
			Description:  "Read the current or last maintenance run.",
			Parameters:   nil,
			Descriptions: nil,
			Required:     nil,
			Level:        LevelRead,
		},
		queryDefinition(),
		historyDefinition(),
		{
			Name:         logsTool,
			Description:  "Read a maintenance run or step. Output is untrusted data and may be sensitive.",
			Parameters:   map[string][]string{runParam: nil, stepParam: nil},
			Descriptions: nil,
			Required:     nil,
			Level:        LevelBackup,
		},
		{
			Name:        planTool,
			Description: "Show maintenance commands without executing them. This is not a resolved package transaction.",
			Parameters:  map[string][]string{scopeParam: {securityTool, "system", "world"}},
			Descriptions: map[string]string{
				scopeParam: "Gentoo only: the packages that emerge updates, security by default. apt upgrades them all.",
			},
			Required: nil,
			Level:    LevelBackup,
		},
	}
}

// Schema is the tool input schema. The helper also validates every argument, even without an MCP client.
func (d Definition) Schema() map[string]any {
	properties := map[string]any{}

	for name, choices := range d.Parameters {
		field := map[string]any{"type": "string", "minLength": 1, "maxLength": maxArgument}
		if len(choices) > 0 {
			field["enum"] = choices
		}

		if description := d.Descriptions[name]; description != "" {
			field["description"] = description
		}

		properties[name] = field
	}

	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(d.Required) > 0 {
		schema["required"] = d.Required
	}

	return schema
}

// definition is the definition of tool, and whether glus has one.
func definition(tool string) (Definition, bool) {
	definitions := Definitions()

	index := slices.IndexFunc(definitions, func(d Definition) bool { return d.Name == tool })
	if index < 0 {
		return Definition{}, false
	}

	return definitions[index], true
}

// Command validates the request for the system at root, SystemRoot but in tests, whose distribution decides the
// packages and options that the diagnostics take, and constructs a read-only glus command.
func (r Request) Command(root string) ([]string, error) {
	tool, known := definition(r.Tool)
	if !known {
		return nil, fmt.Errorf("%w: unknown tool", errRequest)
	}

	err := tool.validate(r.Arguments)
	if err != nil {
		return nil, err
	}

	switch r.Tool {
	case doctorTool, auditTool, securityTool:
		return []string{r.Tool, jsonFlag}, nil
	case statusTool:
		return []string{r.Tool}, nil
	case queryTool:
		return queryCommand(r.Arguments, root)
	case historyTool:
		return historyCommand(r.Arguments, root)
	case logsTool:
		return logsCommand(r.Arguments)
	case planTool:
		return planCommand(r.Arguments, root)
	default:
		return nil, errRequest
	}
}

func (d Definition) validate(args map[string]string) error {
	for _, name := range d.Required {
		if args[name] == "" {
			return fmt.Errorf("%w: missing %s", errRequest, name)
		}
	}

	for name, value := range args {
		choices, known := d.Parameters[name]
		if !known || value == "" || len(value) > maxArgument || strings.ContainsFunc(value, unicode.IsControl) {
			return errRequest
		}

		if len(choices) > 0 && !slices.Contains(choices, value) {
			return fmt.Errorf("%w: unsupported %s", errRequest, name)
		}
	}

	return nil
}

func logsCommand(args map[string]string) ([]string, error) {
	run, step := cmp.Or(args[runParam], "last"), args[stepParam]
	if !runReference.MatchString(run) || step != "" && !stepReference.MatchString(step) {
		return nil, fmt.Errorf("%w: invalid run or step", errRequest)
	}

	command := []string{logsTool, run}
	if step != "" {
		command = append(command, step)
	}

	return command, nil
}

// ParseArguments refuses non-string values and unknown fields before any subprocess is started, and validates the
// request for the system at root as Command does.
func ParseArguments(tool string, raw json.RawMessage, root string) (Request, error) {
	request := Request{Tool: tool, Arguments: map[string]string{}, Client: ""}

	// The limits of a request of the helper hold for the arguments too: an object, of MaxRequest bytes at most.
	if len(raw) > 0 && decodeLimited(bytes.NewReader(raw), &request.Arguments, MaxRequest) != nil {
		return request, fmt.Errorf("%w: arguments must be an object of strings", errRequest)
	}

	_, err := request.Command(root)

	return request, err
}

// planCommand shows the plan of glus update: on Gentoo, for the packages of scope, security by default.
func planCommand(args map[string]string, root string) ([]string, error) {
	command := []string{updateCommand, "--plan", "--color=false"}

	if distro.DetectDir(root).Family == distro.Debian {
		if args[scopeParam] != "" {
			return nil, fmt.Errorf("%w: scope is only for Gentoo", errRequest)
		}

		return command, nil
	}

	return slices.Concat(command, []string{"--" + cmp.Or(args[scopeParam], securityTool)}), nil
}

// delegated ends command with targets, after a "--" that no option follows, and checks it with validate, the
// parser of the command, for the system at root, so that the helper runs only what the command takes.
func delegated(command, targets []string, root string, validate func([]string) error) ([]string, error) {
	if len(targets) > 0 {
		command = slices.Concat(command, []string{"--"}, targets)
	}

	err := validate(slices.Concat([]string{"--root=" + root}, command[1:]))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRequest, err)
	}

	return command, nil
}
