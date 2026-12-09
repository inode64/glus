package rules

import (
	"bytes"
	"cmp"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
)

const (
	// configName is the directory of a system's own rule files, in that of the settings of glus.
	configName = "lostfiles.rules"
	ruleSuffix = ".conf"
	// CommandLine is the File.Name of the rules given as single patterns.
	CommandLine = "command line"
)

//go:embed defaults
var defaults embed.FS

// LoadOptions select the rule files to load.
type LoadOptions struct {
	// Defaults are the rule files shipped with glus, as *.conf files anywhere in the file system; nil means the
	// embedded ones.
	Defaults fs.FS
	// ConfigDir is the drop-in directory within the tree; empty means that of ConfigDir.
	ConfigDir string
	// Files are further rule files on the running system, loaded after the drop-ins in this order.
	Files []string
	// Patterns are single patterns loaded last.
	Patterns []string
	// NoDefaults leaves the shipped rule files out; the drop-ins still load.
	NoDefaults bool
}

// Load reads the rule files of the tree at root: the shipped files, named by their path below their directory,
// such as "net-print/cups.conf", then the drop-ins of ConfigDir, named by their path within the tree, each in name
// order, then Files and Patterns. Every file adds rules, so a drop-in named like a shipped file, such as
// ConfigDir/net-print/cups.conf, adds to that package's rules. A missing ConfigDir is not an error; a missing file
// in Files is.
func Load(root *fsroot.Root, opts LoadOptions) ([]*File, error) {
	shippedSources, dropIns := map[string][]byte{}, map[string][]byte{}

	if !opts.NoDefaults {
		shipped, dir := opts.Defaults, "."
		if shipped == nil {
			shipped, dir = defaults, "defaults"
		}

		err := readShipped(shipped, dir, shippedSources)
		if err != nil {
			return nil, err
		}
	}

	err := readDropIns(root, cmp.Or(opts.ConfigDir, ConfigDir(root)), dropIns)
	if err != nil {
		return nil, err
	}

	var (
		files    = make([]*File, 0, len(shippedSources)+len(dropIns)+len(opts.Files)+1)
		problems []error
	)

	for _, sources := range []map[string][]byte{shippedSources, dropIns} {
		for _, name := range slices.Sorted(maps.Keys(sources)) {
			files, problems = appendParsed(files, problems, name, sources[name])
		}
	}

	files, problems = appendFiles(files, problems, opts.Files)

	if len(opts.Patterns) > 0 {
		files, problems = appendPatterns(files, problems, opts.Patterns)
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	return files, nil
}

// ConfigDir is where the system at root keeps its own rule files, within its tree, with the other settings of glus:
// /etc/portage/lostfiles.rules on Gentoo, /etc/glus/lostfiles.rules on Debian and Ubuntu.
func ConfigDir(root *fsroot.Root) string {
	return path.Join(distro.Detect(root).ConfigDir(), configName)
}

func readShipped(shipped fs.FS, dir string, sources map[string][]byte) error {
	err := fs.WalkDir(shipped, dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || !isRuleFile(entry) {
			return err
		}

		content, err := fs.ReadFile(shipped, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}

		sources[strings.TrimPrefix(name, dir+"/")] = content

		return nil
	})
	if err != nil {
		return fmt.Errorf("load shipped rules: %w", err)
	}

	return nil
}

// readDropIns reads the rule files below dir, named by their path within the tree. Links to directories are not
// followed, so a link cannot make the walk loop.
func readDropIns(root *fsroot.Root, dir string, sources map[string][]byte) error {
	pending := []string{""}

	for len(pending) > 0 {
		relative := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		entries, err := root.ReadDir(path.Join(dir, relative))
		if relative == "" && errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("load rules: %w", err)
		}

		for _, entry := range entries {
			name := path.Join(relative, entry.Name())

			switch {
			case strings.HasPrefix(entry.Name(), "."):
			case entry.IsDir():
				pending = append(pending, name)
			case isRuleFile(entry):
				content, err := root.ReadFile(path.Join(dir, name))
				if err != nil {
					return fmt.Errorf("load rules: %w", err)
				}

				sources[path.Join(dir, name)] = content
			}
		}
	}

	return nil
}

func isRuleFile(entry fs.DirEntry) bool {
	return !entry.IsDir() && strings.HasSuffix(entry.Name(), ruleSuffix) && !strings.HasPrefix(entry.Name(), ".")
}

func appendParsed(files []*File, problems []error, name string, content []byte) ([]*File, []error) {
	file, err := Parse(name, bytes.NewReader(content))
	if err != nil {
		return files, append(problems, err)
	}

	return append(files, file), problems
}

func appendFiles(files []*File, problems []error, names []string) ([]*File, []error) {
	for _, name := range names {
		content, err := os.ReadFile(name) //nolint:gosec // The operator names this rule file on the command line.
		if err != nil {
			problems = append(problems, fmt.Errorf("load rules: %w", err))

			continue
		}

		files, problems = appendParsed(files, problems, name, content)
	}

	return files, problems
}

func appendPatterns(files []*File, problems []error, texts []string) ([]*File, []error) {
	section := Section{Condition: Condition{Terms: nil}, Patterns: make([]Pattern, 0, len(texts))}

	for number, text := range texts {
		pattern, err := ParsePattern(text)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s #%s: %w", CommandLine, strconv.Itoa(number+1), err))

			continue
		}

		pattern.Line = number + 1
		section.Patterns = append(section.Patterns, pattern)
	}

	return append(files, &File{Name: CommandLine, Sections: []Section{section}}), problems
}
