package dpkg

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
)

const (
	configFile = "/etc/dpkg/dpkg.cfg"
	configDir  = "/etc/dpkg/dpkg.cfg.d"
	// maxConfigSize bounds a configuration file of dpkg, a few lines long.
	maxConfigSize = 1 << 20
)

// configName is how dpkg names the files of its configuration directory that it reads; it skips the rest, such as
// the copies that editors and dpkg itself leave.
var configName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// filter is a path-exclude or path-include option of dpkg.
type filter struct {
	pattern *regexp.Regexp
	include bool
}

// Excluded reads the path filters of dpkg's configuration and tells whether they leave a path out: dpkg does not
// install it, though the list of its package records it. Container images of Ubuntu leave out the manuals and most
// of /usr/share/doc so. Without filters, nothing is left out.
func Excluded(root *fsroot.Root) (func(name string) bool, error) {
	names, err := configFiles(root)
	if err != nil {
		return nil, err
	}

	var filters []filter

	for _, name := range names {
		content, err := root.ReadFileLimit(name, maxConfigSize)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("read the configuration of dpkg: %w", err)
		}

		filters = append(filters, parseFilters(string(content))...)
	}

	slices.Reverse(filters)

	// The last filter that matches a path decides.
	return func(name string) bool {
		for _, filter := range filters {
			if filter.pattern.MatchString(name) {
				return !filter.include
			}
		}

		return false
	}, nil
}

// configFiles are the files of dpkg's configuration, in the order it reads them.
func configFiles(root *fsroot.Root) ([]string, error) {
	names := []string{configFile}

	entries, err := root.ReadDir(configDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the configuration of dpkg: %w", err)
	}

	for _, entry := range entries {
		if configName.MatchString(entry.Name()) && !entry.IsDir() {
			names = append(names, path.Join(configDir, entry.Name()))
		}
	}

	return names, nil
}

// parseFilters reads the path filters of a configuration file of dpkg, where an option is a line, its name
// without the leading dashes, then its value after "=" or blanks. A pattern that cannot be read is left out.
func parseFilters(content string) []filter {
	var filters []filter

	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)

		option, value, found := strings.Cut(line, "=")
		if !found {
			option, value, _ = strings.Cut(line, " ")
		}

		option, value = strings.TrimSpace(option), strings.TrimSpace(value)
		if (option != "path-exclude" && option != "path-include") || value == "" {
			continue
		}

		pattern, err := globPattern(value)
		if err == nil {
			filters = append(filters, filter{pattern: pattern, include: option == "path-include"})
		}
	}

	return filters
}

// globPattern compiles a pattern as fnmatch(3) matches it without flags, as dpkg uses it: "*" and "?" match a
// slash too, "[...]" is a class, "[!...]" its complement, and a backslash takes the next character as it is.
func globPattern(glob string) (*regexp.Regexp, error) {
	parts := []string{"^"}

	for index := 0; index < len(glob); index++ {
		switch char := glob[index]; char {
		case '*':
			parts = append(parts, "(?s:.*)")
		case '?':
			parts = append(parts, "(?s:.)")
		case '\\':
			if index+1 < len(glob) {
				index++
			}

			parts = append(parts, regexp.QuoteMeta(glob[index:index+1]))
		case '[':
			class, length := globClass(glob[index:])
			parts = append(parts, class)
			index += length - 1
		default:
			parts = append(parts, regexp.QuoteMeta(string(char)))
		}
	}

	pattern, err := regexp.Compile(strings.Join(parts, "") + "$")
	if err != nil {
		return nil, fmt.Errorf("read dpkg path filter %q: %w", glob, err)
	}

	return pattern, nil
}

// globClass translates the class that glob begins with, "[...]", and tells how many bytes of glob it takes. A "["
// that no "]" closes stands for itself.
func globClass(glob string) (string, int) {
	end := strings.IndexByte(glob[1:], ']')
	if end < 0 {
		return `\[`, 1
	}

	class := glob[1 : 1+end]
	if negated, found := strings.CutPrefix(class, "!"); found {
		class = "^" + negated
	}

	// The class takes its brackets and what is between them.
	return "[" + strings.ReplaceAll(class, `\`, `\\`) + "]", len("[]") + end
}
