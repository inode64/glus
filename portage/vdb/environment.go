package vdb

import (
	"compress/bzip2"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	environmentFile = "environment.bz2"
	// maxEnvironment bounds the environment read: those of large ebuilds take a few megabytes.
	maxEnvironment = 64 << 20
)

// assignment is a line of a saved environment that sets a variable, as Portage reads it: its name, the quote that
// opens its value, if any, and the rest of the line.
var assignment = regexp.MustCompile(`^(?:declare\s+-\S+\s+|declare\s+|export\s+)?([^=\s]+)=(["']?)(.*)$`)

// Environment reads variables of the environment that Portage saved when it installed pkg, as Portage reads those
// that it keeps no file of, such as SRC_URI: each value as written, without its quotes, and a variable that the
// environment does not set missing from the result.
func (db *DB) Environment(pkg Package, names ...string) (map[string]string, error) {
	file, err := db.root.Open(path.Join(db.dir, pkg.CPV.Category, pkg.CPV.PF(), environmentFile))
	if err != nil {
		return nil, fmt.Errorf("read the environment of %s: %w", pkg.CPV, err)
	}

	data, err := io.ReadAll(io.LimitReader(bzip2.NewReader(file), maxEnvironment))
	closeErr := file.Close()

	if err == nil {
		err = closeErr
	}

	if err != nil {
		return nil, fmt.Errorf("read the environment of %s: %w", pkg.CPV, err)
	}

	return environmentValues(strings.Split(string(data), "\n"), names), nil
}

// environmentValues are the values of the variables names that lines set; the last setting wins.
func environmentValues(lines, names []string) map[string]string {
	values := map[string]string{}

	for index := 0; index < len(lines); index++ {
		match := assignment.FindStringSubmatch(lines[index])
		if match == nil {
			continue
		}

		value, quote := match[3], match[2]
		if quote != "" {
			// A quoted value runs to the line that ends with its quote; the quote goes.
			parts := []string{value}
			for !closesQuote(parts[len(parts)-1], quote) && index+1 < len(lines) {
				index++
				parts = append(parts, lines[index])
			}

			value = strings.TrimRightFunc(strings.Join(parts, "\n"), unicode.IsSpace)
			value = value[:max(len(value)-1, 0)]
		}

		if slices.Contains(names, match[1]) {
			values[match[1]] = strings.TrimRightFunc(value, unicode.IsSpace)
		}
	}

	return values
}

// closesQuote tells whether line ends a value that quote opened: with that quote, not with an escaped double one.
func closesQuote(line, quote string) bool {
	line = strings.TrimRightFunc(line, unicode.IsSpace)

	return strings.HasSuffix(line, quote) && !strings.HasSuffix(line, `\"`)
}
