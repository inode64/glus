package compilerplan

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/inode64/glus/internal/cli"
)

// Write presents every package and the evidence behind the selection; JSON is one complete document.
func (p *Plan) Write(out io.Writer, asJSON bool) error {
	if asJSON {
		err := json.NewEncoder(out).Encode(p)
		if err != nil {
			return fmt.Errorf("write compiler inventory: %w", err)
		}

		return nil
	}

	selected, uncertain, blocked := 0, 0, 0
	lines := make([]string, 0, len(p.Records))

	for _, record := range p.Records {
		if record.Selected {
			selected++
		}

		if record.Unknown {
			uncertain++
		}

		if record.Blocked != "" {
			blocked++
		}

		lines = append(lines, record.String())
	}

	lines = append(lines, fmt.Sprintf("Total: %d inspected, %d selected, %d indeterminate, %d blocked",
		len(p.Records), selected, uncertain, blocked))

	if len(p.Problems) > 0 {
		lines = append(lines, "Problems:\n"+strings.Join(p.Problems, "\n"))
	}

	_, err := io.WriteString(out, strings.Join(lines, "\n")+"\n")
	if err != nil {
		return fmt.Errorf("write compiler inventory: %w", err)
	}

	return nil
}

// String describes one installed package and the limits of its compiler evidence.
func (r *Record) String() string {
	status := "-"
	if r.Selected {
		status = "R"
	}

	if r.Blocked != "" {
		status = "!"
	}

	line := fmt.Sprintf("[%s] %s%s compiler=%s", status, r.BuildTime, r.Atom, r.Family)
	if len(r.Uses) > 0 {
		line += " uses=" + strings.Join(r.Uses, ",")
	}

	line += fmt.Sprintf(" native-files=%d", r.NativeFiles)
	if r.Unknown {
		line += " (incomplete compiler evidence)"
	}

	lines := []string{line}
	for _, evidence := range r.Evidence {
		lines = append(lines, "    "+evidence)
	}

	for _, hint := range r.Hints {
		lines = append(lines, "    hint only: "+hint)
	}

	if r.MissingFiles > 0 {
		lines = append(lines, "    "+cli.Plural(r.MissingFiles, "recorded file", "recorded files")+" missing")
	}

	if r.PrebuiltFiles > 0 {
		lines = append(lines, "    "+cli.Plural(r.PrebuiltFiles, "prebuilt file", "prebuilt files")+" not inspected")
	}

	if r.Blocked != "" {
		lines = append(lines, "    blocked: "+r.Blocked)
	}

	return strings.Join(lines, "\n")
}
