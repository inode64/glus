package vdb

import (
	"compress/bzip2"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	environmentFile = "environment.bz2"
	// maxEnvironment bounds the environment read: those of large ebuilds take a few megabytes.
	maxEnvironment = 64 << 20
)

// assignment is a line of a saved environment that sets a variable, as Portage reads it: its name, the quote that
// opens its value, if any, and the rest of the line. bash opens with $' a value with control characters, which it
// escapes, as the line feeds of a SRC_URI that spans lines.
var assignment = regexp.MustCompile(`^(?:declare\s+-\S+\s+|declare\s+|export\s+)?([^=\s]+)=(\$'|["']?)(.*)$`)

// function is the line that opens a function of a saved environment.
var function = regexp.MustCompile(`^\S+ \(\) ?$`)

// Environment reads variables of the environment that Portage saved when it installed pkg, as Portage reads those
// that it keeps no file of, such as SRC_URI: each value as written, without its quotes, and a variable that the
// environment does not set missing from the result. A value that bash escaped, which Portage leaves so, is as the
// ebuild set it.
func (db *DB) Environment(pkg Package, names ...string) (map[string]string, error) {
	lines, err := db.environmentLines(pkg)
	if err != nil {
		return nil, err
	}

	return environmentValues(lines, names), nil
}

// Locals are the values, as written, that the functions of the environment that Portage saved for pkg give to their
// local variables names. An ebuild that sets one so leaves no other trace of it, not even that the line ran.
func (db *DB) Locals(pkg Package, names ...string) ([]string, error) {
	lines, err := db.environmentLines(pkg)
	if err != nil {
		return nil, err
	}

	return localValues(lines, names), nil
}

func (db *DB) environmentLines(pkg Package) ([]string, error) {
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

	return strings.Split(string(data), "\n"), nil
}

// localValues are the values that the functions among lines give to their local variables names. bash prints each
// command of a function on a line of its own, which a condition such as "use debug ||" may open.
func localValues(lines, names []string) []string {
	var values []string

	first := slices.IndexFunc(lines, function.MatchString)
	if first < 0 {
		return nil
	}

	for _, line := range lines[first:] {
		_, declared, found := strings.Cut(" "+strings.TrimSpace(line), " local ")
		if !found {
			continue
		}

		for word := range strings.FieldsSeq(declared) {
			name, value, set := strings.Cut(strings.TrimSuffix(word, ";"), "=")
			if set && slices.Contains(names, name) {
				values = append(values, strings.Trim(value, `"'`))
			}
		}
	}

	return values
}

// environmentValues are the values of the variables names that lines set; the last setting wins. Portage saves the
// functions after all the variables, and the text of a here-document in one, such as the settings of a makefile, may
// look like an assignment: the first function ends the reading.
func environmentValues(lines, names []string) map[string]string {
	values := map[string]string{}

	for index := 0; index < len(lines); index++ {
		if function.MatchString(lines[index]) {
			break
		}

		match := assignment.FindStringSubmatch(lines[index])
		if match == nil {
			continue
		}

		value, quote := match[3], match[2]

		switch quote {
		case "":
		case "$'":
			value = unescape(value)
		default:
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

// unescape is the value of the text that follows the $' of bash, up to the quote that ends it.
func unescape(text string) string {
	var value []byte

	for text != "" && text[0] != '\'' {
		char, multibyte, rest, err := strconv.UnquoteChar(text, '\'')

		switch {
		case err != nil:
			// Go has no \E, the escape character; bash writes no other escape that Go lacks.
			after, found := strings.CutPrefix(text, `\E`)
			if found {
				value, text = append(value, '\x1b'), after
			} else {
				value, text = append(value, text[0]), text[1:]
			}
		case multibyte:
			value, text = utf8.AppendRune(value, char), rest
		default:
			value, text = append(value, byte(char&math.MaxUint8)), rest
		}
	}

	return string(value)
}

// closesQuote tells whether line ends a value that quote opened: with that quote, not with an escaped double one.
func closesQuote(line, quote string) bool {
	line = strings.TrimRightFunc(line, unicode.IsSpace)

	return strings.HasSuffix(line, quote) && !strings.HasSuffix(line, `\"`)
}
