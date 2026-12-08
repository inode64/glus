package compilerplan

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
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

		_, err := fmt.Fprintln(out, record.String())
		if err != nil {
			return fmt.Errorf("write compiler inventory: %w", err)
		}
	}

	_, err := fmt.Fprintf(out, "Total: %d inspected, %d selected, %d indeterminate, %d blocked\n",
		len(p.Records), selected, uncertain, blocked)
	if err != nil {
		return fmt.Errorf("write compiler inventory: %w", err)
	}

	if len(p.Problems) > 0 {
		_, err = fmt.Fprintln(out, "Problems:\n"+strings.Join(p.Problems, "\n"))
	}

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

	line := fmt.Sprintf("[%s] %s compiler=%s native-files=%d", status, r.Atom, r.Family, r.NativeFiles)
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

	if r.Blocked != "" {
		lines = append(lines, "    blocked: "+r.Blocked)
	}

	return strings.Join(lines, "\n")
}
