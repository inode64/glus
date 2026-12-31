package eclean

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

// ConfDir holds the exclusion files of the system: distfiles.exclude and packages.exclude.
const ConfDir = "/etc/eclean"

// virtual is the category of Gentoo whose name has no dash.
const virtual = "virtual"

// errPattern reports lines of an exclusion file that keep distfiles for eclean, and that glus cannot match.
var errPattern = errors.New("unsupported regular expression, as one with (?!...) is")

var (
	// categoryLine is a line of an exclusion file that keeps a category, with or without "/*", as eclean reads it.
	categoryLine = regexp.MustCompile(`^([a-zA-Z0-9]+-[a-zA-Z0-9]+)(?:/\*)?$`)
	// packageDir is the name of the directory of a package in a repository.
	packageDir = regexp.MustCompile(`^\w[-+\w]*$`)
	// distfileName splits the name of a package out of the name of a distfile, as eclean does to keep the distfiles
	// of the packages that the exclusions keep and nothing fetches any more: by the first of its patterns that
	// matches, in order. The "A-z" of eclean spans the underscore too.
	distfileName = regexp.MustCompile(`^(?:([-a-zA-Z_0-9+]+)-\d+\S+|([-a-zA-Z_]+)_\d+\S+|([-a-zA-Z_]+)\d\d+\S+|` +
		`([-a-zA-Z_0-9]+)-default\S+|([-a-zA-Z_0-9]+)_\d\S+|([-a-zA-Z_0-9+.]+)-\d+\S+|([-a-zA-Z_0-9+.]+).\d+\S+)`)
	// upTo is a repetition without its least number, as {,3}, which Python counts from 0 and Go takes as text, or an
	// escaped character, which opens none.
	upTo = regexp.MustCompile(`\\.|\{,\d*\}`)
	// possessive is a repetition of Python that gives back nothing of what it matched, as \d++, or an escaped character.
	possessive = regexp.MustCompile(`(\\.)|([*+?}])\+`)
)

// Exclusions are what an exclusion file of eclean keeps from the cleaning.
type Exclusions struct {
	categories map[string]struct{}
	packages   map[string]struct{}
	// unless are packages of the kept categories that are cleaned all the same.
	unless map[string]struct{}
	// names are those of the distfiles kept, and files match, from their start, those of others.
	names map[string]struct{}
	files []*regexp.Regexp
	// unsupported are the lines that glus cannot safely match as distfile patterns.
	unsupported []string
}

// ParseExclusions reads the lines of an exclusion file: a category, with or without "/*"; a package,
// "category/name", or "!category/name" for one of a kept category that is cleaned all the same; else the name of a
// distfile, or a regular expression that keeps the distfiles whose names it matches from their start. Blank lines and
// those that start with # say nothing. For eclean, a category without a dash is a regular expression: virtual, and any
// other with "/*", keep the packages of the category and also the distfiles that they match.
func ParseExclusions(text string) *Exclusions {
	excl := &Exclusions{
		categories: map[string]struct{}{}, packages: map[string]struct{}{}, unless: map[string]struct{}{},
		names: map[string]struct{}{}, files: nil, unsupported: nil,
	}

	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)

		match := categoryLine.FindStringSubmatch(line)
		name, unless := strings.CutPrefix(line, "!")
		_, _, err := atom.ParseCP(name)

		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case !utf8.ValidString(line):
			// Even a literal pattern made with QuoteMeta must be valid UTF-8.
			excl.unsupported = append(excl.unsupported, line)
		case match != nil:
			excl.categories[match[1]] = struct{}{}
		case err == nil && unless:
			excl.unless[name] = struct{}{}
		case err == nil:
			excl.packages[name] = struct{}{}
		default:
			category, all := strings.CutSuffix(line, "/*")
			if line == virtual || all && atom.ValidCategory(category) {
				excl.categories[category] = struct{}{}
			}

			// A name may mean something else as a pattern, such as gtk+-2.24.tar.xz.
			excl.names[line] = struct{}{}

			pattern, supported := filePattern(line)
			excl.files = append(excl.files, pattern)

			if !supported {
				excl.unsupported = append(excl.unsupported, line)
			}
		}
	}

	return excl
}

// SystemExclusionPath resolves the system's exclusion file within root and reports whether it exists.
// A broken link in its place or in place of its directory leaves the exclusions unknown.
func SystemExclusionPath(root *fsroot.Root, what string) (string, bool, error) {
	name := path.Join(ConfDir, what+".exclude")
	parent := "/"

	for _, entry := range []string{path.Dir(ConfDir), ConfDir, name} {
		resolved, err := root.Realpath(entry)
		if errors.Is(err, fs.ErrNotExist) {
			// Only inspect the last component through the parent we just resolved.
			_, linkErr := os.Lstat(root.Host(path.Join(parent, path.Base(entry))))
			if errors.Is(linkErr, fs.ErrNotExist) {
				return path.Join(parent, strings.TrimPrefix(name, path.Dir(entry))), false, nil
			}
		}

		if err != nil {
			return "", false, err
		}

		parent = resolved
	}

	return parent, true, nil
}

// SystemExclusionText reads the system's exclusions verbatim, so a host can append those of its clients.
func SystemExclusionText(root *fsroot.Root, what string) (string, error) {
	name, found, err := SystemExclusionPath(root, what)
	if err != nil || !found {
		return "", err
	}

	data, err := root.ReadFile(name)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", name, err)
	}

	return string(data), nil
}

// ReadExclusions reads the exclusion file name of the host, or, when name is empty, the exclusion file of the
// system for what, distfiles or packages, if it has one. It refuses, for the distfiles, a regular expression that only
// eclean can match: those that it keeps would go.
func ReadExclusions(root *fsroot.Root, name, what string) (*Exclusions, error) {
	var (
		text string
		err  error
	)

	if name != "" {
		var data []byte

		data, err = os.ReadFile(name) //nolint:gosec // The operator names the exclusion file on the command line.
		text = string(data)
	} else {
		text, err = SystemExclusionText(root, what)
	}

	if err != nil {
		return nil, fmt.Errorf("read the exclusions: %w", err)
	}

	excl := ParseExclusions(text)
	if what == "distfiles" && len(excl.unsupported) > 0 {
		return nil, fmt.Errorf("read the exclusions: %w: %s", errPattern, strings.Join(excl.unsupported, ", "))
	}

	return excl, nil
}

// Keeps tells whether the exclusions keep the package name, category/name, by itself or by its category.
func (e *Exclusions) Keeps(name string) bool {
	if _, unless := e.unless[name]; unless {
		return false
	}

	category, _, _ := strings.Cut(name, "/")
	_, kept := e.packages[name]
	_, keptCategory := e.categories[category]

	return kept || keptCategory
}

// KeepsFile tells whether a line of the exclusions keeps the distfile name, as it is or as a regular expression.
func (e *Exclusions) KeepsFile(name string) bool {
	_, named := e.names[name]

	return named || slices.ContainsFunc(e.files, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
}

// keptPackages are the packages, category/name, that the exclusions keep among those of the repositories, and the
// names of the packages that they name or whose categories they keep, those named with "!" too, as in eclean.
func (e *Exclusions) keptPackages(root *fsroot.Root, repos *repo.Set) (
	map[string]struct{}, map[string]struct{}, error,
) {
	kept := maps.Clone(e.packages)
	for category := range e.categories {
		for _, item := range repos.Repos() {
			err := addPackagesOf(root, item.Location, category, kept)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	names := map[string]struct{}{}

	for cp := range kept {
		_, name, _ := strings.Cut(cp, "/")
		names[name] = struct{}{}
	}

	for cp := range e.unless {
		delete(kept, cp)
	}

	return kept, names, nil
}

// addPackagesOf adds to packages those of category in the repository at location, as category/name.
func addPackagesOf(root *fsroot.Root, location, category string, packages map[string]struct{}) error {
	entries, err := root.ReadDir(path.Join(location, category))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("list the packages of the exclusions: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() && packageDir.MatchString(entry.Name()) {
			packages[category+"/"+entry.Name()] = struct{}{}
		}
	}

	return nil
}

// keptByName tells whether the distfile name looks like one of the packages names.
func keptByName(name string, names map[string]struct{}) bool {
	match := distfileName.FindStringSubmatch(name)
	if match == nil {
		return false
	}

	for _, pkg := range match[1:] {
		if pkg != "" {
			_, kept := names[pkg]

			return kept
		}
	}

	return false
}

// filePattern is the line of an exclusion file as a pattern of file names that matches from their start; a line
// that is not a regular expression stands for itself. It is false for one that may be a regular expression of Python.
func filePattern(line string) (*regexp.Regexp, bool) {
	text := upTo.ReplaceAllStringFunc(line, func(found string) string {
		if digits, open := strings.CutPrefix(found, "{"); open {
			return "{0" + digits
		}

		return found
	})

	pattern, err := regexp.Compile("^(?:" + text + ")")

	problem, found := errors.AsType[*syntax.Error](err)
	if found && problem.Code == syntax.ErrInvalidRepeatOp {
		// The same repetition, when it may give back, matches those names and more. The line may also be a name, as
		// libsigc++-2.10.tar.xz.
		pattern, err = regexp.Compile("^(?:" + possessive.ReplaceAllString(text, "$1$2") + "|" +
			regexp.QuoteMeta(line) + ")")
		problem, found = errors.AsType[*syntax.Error](err)
	}

	if err == nil {
		return pattern, true
	}

	python := found && slices.Contains([]syntax.ErrorCode{
		syntax.ErrInvalidPerlOp, syntax.ErrInvalidEscape, syntax.ErrInvalidRepeatSize,
	}, problem.Code)

	return regexp.MustCompile("^" + regexp.QuoteMeta(line)), !python
}
