package mcpbridge

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Level is how much an MCP client may read. The names and their order are those of netbrida, so that one
// vocabulary grants access in both tools.
type Level int

// Access levels, each including the ones before it.
const (
	// LevelNone offers no tool.
	LevelNone Level = iota
	// LevelRead allows the diagnostics that only report maintenance state: doctor, security, status, query
	// and history.
	LevelRead
	// LevelBackup also allows output that read never shows because it can hold account data or secrets that
	// redaction misses: audit, logs and plan.
	LevelBackup
	// LevelWrite would allow changes; glus offers none over MCP, so it grants what backup does.
	LevelWrite
	// LevelAdmin would allow disruptive operations; glus offers none over MCP, so it grants what backup does.
	LevelAdmin
)

func levelNames() []string { return []string{"none", "read", "backup", "write", "admin"} }

// String is the name of the level.
func (l Level) String() string { return levelNames()[l] }

// UnmarshalJSON reads a level from its name.
func (l *Level) UnmarshalJSON(data []byte) error {
	var name string

	err := json.Unmarshal(data, &name)
	if err != nil {
		return fmt.Errorf("%w: access level must be a string", errPolicy)
	}

	index := slices.Index(levelNames(), name)
	if index < 0 {
		return fmt.Errorf("%w: access level %q is not one of %v", errPolicy, name, levelNames())
	}

	*l = Level(index)

	return nil
}
