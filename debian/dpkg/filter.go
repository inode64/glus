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

// optionName is the name of an option that starts a line of the configuration of dpkg.
var optionName = regexp.MustCompile(`^[A-Za-z0-9-]*`)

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

// configFiles are the files of dpkg's configuration, in the order it reads them: those of its directory, by name,
// and then its file. The one in the home directory of whoever runs dpkg is left out.
func configFiles(root *fsroot.Root) ([]string, error) {
	var names []string

	entries, err := root.ReadDir(configDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the configuration of dpkg: %w", err)
	}

	for _, entry := range entries {
		if configName.MatchString(entry.Name()) && !entry.IsDir() {
			names = append(names, path.Join(configDir, entry.Name()))
		}
	}

	return append(names, configFile), nil
}

// parseFilters reads the path filters of a configuration file of dpkg, where an option is a line, its name
// without the leading dashes, then its value after "=" or blanks, which quotes may enclose. A pattern that cannot be
// read is left out.
func parseFilters(content string) []filter {
	var filters []filter

	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		// The name ends at the first character that no option has, and one "=" may follow it.
		option := optionName.FindString(line)
		value := strings.TrimPrefix(strings.TrimSpace(line[len(option):]), "=")

		value = unquote(strings.TrimSpace(value))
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

// unquote takes away the quotes that enclose value, as dpkg does.
func unquote(value string) string {
	if len(value) > 1 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}

	return value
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

// globClass translates the class that glob begins with, "[...]", and tells how many bytes of glob it takes. A "]"
// right after the "[" or the "[!" stands for itself, and one inside a named class, as "[[:digit:]]", closes the
// name. A "[" that no "]" closes stands for itself.
func globClass(glob string) (string, int) {
	negate := ""

	start := 1
	if strings.HasPrefix(glob[start:], "!") {
		negate, start = "^", start+1
	}

	end := start
	if strings.HasPrefix(glob[end:], "]") {
		end++
	}

	for end < len(glob) && glob[end] != ']' {
		if name := strings.Index(glob[end:], ":]"); strings.HasPrefix(glob[end:], "[:") && name > 0 {
			end += name + len(":]")

			continue
		}

		end++
	}

	if end >= len(glob) {
		return `\[`, 1
	}

	class := strings.ReplaceAll(glob[start:end], `\`, `\\`)
	if strings.HasPrefix(class, "]") {
		class = `\` + class
	}

	// The class takes its brackets and what is between them.
	return "[" + negate + class + "]", end + 1
}
