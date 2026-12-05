package lostfilescmd

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/yamlconf"
	"github.com/inode64/glus/lostfiles/rules"
)

// settingsFile holds the defaults of a system for "glus lostfiles", within its tree.
const settingsFile = "/etc/portage/lostfiles.yml"

const (
	initKey          = "init"
	acceptOpenKey    = "accept_open"
	confirmDeleteKey = "confirm_delete"
	excludeKey       = "exclude"
)

// errSettings is the error of settings that are not valid, as yamlconf reports those it cannot read.
var errSettings = yamlconf.ErrInvalid

// settings are what settingsFile gives: the command line overrides init, acceptOpen and deleteAtOnce, and adds to
// the exclusions.
type settings struct {
	// init is auto, openrc, systemd, or empty when the file does not say.
	init string
	// excludes are the patterns that the file's exclude list holds, each with its line.
	excludes []rules.Pattern
	// acceptOpen turns --accept-open on.
	acceptOpen bool
	// deleteAtOnce turns off the question before a deletion of --interactive, as --confirm-delete=false does.
	deleteAtOnce bool
}

// rules are the exclusions as a rule file, or nil when there are none.
func (s settings) rules() *rules.File {
	if len(s.excludes) == 0 {
		return nil
	}

	section := rules.Section{Condition: rules.Condition{Terms: nil}, Patterns: s.excludes}

	return &rules.File{Name: settingsFile, Sections: []rules.Section{section}}
}

// readSettings reads settingsFile within the tree; a missing file gives no settings.
func readSettings(root *fsroot.Root) (settings, error) {
	content, err := root.ReadFile(settingsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return settings{init: "", excludes: nil, acceptOpen: false, deleteAtOnce: false}, nil
	}

	if err != nil {
		return settings{}, fmt.Errorf("settings: %w", err)
	}

	return parseSettings(string(content))
}

// parseSettings reads settingsFile: init holds a scalar, accept_open and confirm_delete a boolean, and exclude a
// list of patterns. Anything else is an error, and so is what yamlconf does not read. It reports every problem.
func parseSettings(text string) (settings, error) {
	entries, err := yamlconf.Parse(settingsFile, text)
	if err != nil {
		return settings{}, fmt.Errorf("%w", err)
	}

	var (
		result   = settings{init: "", excludes: nil, acceptOpen: false, deleteAtOnce: false}
		problems []error
	)

	for _, entry := range entries {
		problems = append(problems, readSetting(&result, entry)...)
	}

	if len(problems) > 0 {
		return settings{}, errors.Join(problems...)
	}

	return result, nil
}

// readSetting reads the key of entry into result, and returns its problems, each with its line.
func readSetting(result *settings, entry yamlconf.Entry) []error {
	problem := func(line int, err error) []error {
		return []error{fmt.Errorf("%s:%d: %w", settingsFile, line, err)}
	}

	switch entry.Key {
	case initKey:
		if entry.Kind != yamlconf.Scalar {
			return problem(entry.Line, fmt.Errorf("%w: init takes one value", errSettings))
		}

		if entry.Value != "" && !isInitSystem(entry.Value) {
			return problem(entry.Line, fmt.Errorf("%w: init takes %s, %s or %s, not %q", errSettings, autoInit,
				openrcInit, systemdInit, entry.Value))
		}

		result.init = entry.Value
	case acceptOpenKey, confirmDeleteKey:
		// Only the words that every YAML reader takes for a boolean, so that no reader takes another value for one.
		if entry.Kind != yamlconf.Scalar || !slices.Contains([]string{"", "true", "false"}, entry.Value) {
			return problem(entry.Line, fmt.Errorf("%w: %s takes true or false", errSettings, entry.Key))
		}

		if entry.Key == acceptOpenKey {
			result.acceptOpen = entry.Value == "true"
		} else {
			// Asking is the default, so that an empty value asks too.
			result.deleteAtOnce = entry.Value == "false"
		}
	case excludeKey:
		if entry.Kind == yamlconf.Section || entry.Value != "" {
			return problem(entry.Line, fmt.Errorf(
				"%w: list the exclude patterns below it, one per line after \"- \"", errSettings,
			))
		}

		return readExcludes(result, entry.Items, problem)
	default:
		return problem(entry.Line, fmt.Errorf("%w: unknown key %q; the keys are %s, %s, %s and %s", errSettings,
			entry.Key, initKey, acceptOpenKey, confirmDeleteKey, excludeKey))
	}

	return nil
}

// readExcludes adds the patterns of the exclude list to result, and returns the problems of the items that are not
// patterns.
func readExcludes(result *settings, items []yamlconf.Item, problem func(int, error) []error) []error {
	var problems []error

	for _, item := range items {
		pattern, err := rules.ParsePattern(item.Value)
		if err != nil {
			problems = append(problems, problem(item.Line, fmt.Errorf("%w: %w", errSettings, err))...)

			continue
		}

		pattern.Line = item.Line
		result.excludes = append(result.excludes, pattern)
	}

	return problems
}

// addExclusion adds pattern to the exclude list of settingsFile within the tree, and creates the file when it is
// missing. The rest of the file stays as it is, comments included. It reports false when the list already holds
// pattern.
func addExclusion(root *fsroot.Root, pattern string) (bool, error) {
	item, err := yamlItem(pattern)
	if err != nil {
		return false, err
	}

	// The file may be a link, such as one into a configuration repository: write where it points.
	name, err := root.Realpath(settingsFile)
	if errors.Is(err, fs.ErrNotExist) {
		name, err = settingsFile, nil
	}

	if err != nil {
		return false, fmt.Errorf("settings: %w", err)
	}

	content, err := root.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("settings: %w", err)
	}

	current, err := parseSettings(string(content))
	if err != nil {
		return false, err
	}

	for _, existing := range current.excludes {
		if existing.Text == pattern {
			return false, nil
		}
	}

	text := withExclusion(string(content), item)

	// Written only when it reads back as the same settings with one more exclusion.
	updated, err := parseSettings(text)
	if err != nil || updated.init != current.init || updated.acceptOpen != current.acceptOpen ||
		updated.deleteAtOnce != current.deleteAtOnce || len(updated.excludes) != len(current.excludes)+1 ||
		!slices.ContainsFunc(updated.excludes, func(p rules.Pattern) bool { return p.Text == pattern }) {
		return false, fmt.Errorf("%w: cannot add %q to %s", errSettings, pattern, settingsFile)
	}

	return true, atomicfile.Replace(root.Host(name), []byte(text))
}

// yamlItem writes pattern as a list item of settingsFile: plain when it reads back unchanged, else quoted.
func yamlItem(pattern string) (string, error) {
	// YAML holds UTF-8 text only, without control characters but in escapes that the parser does not take.
	if !utf8.ValidString(pattern) || strings.ContainsFunc(pattern, unicode.IsControl) {
		return "", fmt.Errorf("%w: %q holds bytes that YAML cannot hold; use a rule file of %s", errSettings,
			pattern, rules.DefaultConfigDir)
	}

	quotedItem := "'" + strings.ReplaceAll(pattern, "'", "''") + "'"

	for _, item := range []string{pattern, quotedItem} {
		parsed, err := parseSettings("exclude:\n  - " + item + "\n")
		if err == nil && len(parsed.excludes) == 1 && parsed.excludes[0].Text == pattern {
			return item, nil
		}
	}

	return "", fmt.Errorf("%w: %q cannot be written in %s", errSettings, pattern, settingsFile)
}

// withExclusion adds item to the exclude list of text, after its last item.
func withExclusion(text, item string) string {
	lines := strings.SplitAfter(text, "\n")
	key := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, excludeKey+":") })

	if key < 0 {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}

		return text + excludeKey + ":\n  - " + item + "\n"
	}

	newline := "\n"
	if strings.HasSuffix(lines[key], "\r\n") {
		newline = "\r\n"
	}

	// "exclude: []" or a null value becomes the head of a list.
	value := strings.TrimSpace(yamlconf.CutComment(strings.TrimRight(lines[key][len(excludeKey)+1:], "\r\n")))
	if value != "" {
		lines[key] = excludeKey + ":" + newline
	}

	after, indent := key, "  "
	if value == "" {
		after, indent = lastItem(lines, key, after, indent)
	}

	if !strings.HasSuffix(lines[after], "\n") {
		lines[after] += newline
	}

	return strings.Join(slices.Insert(lines, after+1, indent+"- "+item+newline), "")
}

// lastItem finds the last item of the list whose key is at line key, and its indentation; without items it
// returns after and indent.
func lastItem(lines []string, key, after int, indent string) (int, string) {
	for index := key + 1; index < len(lines); index++ {
		line := strings.TrimRight(lines[index], "\r\n")
		content := strings.TrimLeft(line, " ")

		switch {
		case content == "-" || strings.HasPrefix(content, "- "):
			after, indent = index, line[:len(line)-len(content)]
		case content != "" && content[0] != '#':
			return after, indent
		}
	}

	return after, indent
}
