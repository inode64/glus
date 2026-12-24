// Package atom parses the package names of the Gentoo Package Manager Specification (PMS): categories,
// package names, versions and slots as the installed-package database spells them.
package atom

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrInvalid reports a name that does not follow the PMS naming rules.
var ErrInvalid = errors.New("invalid package name")

var (
	// PMS 3.1.1 and 3.1.2: categories and package names may not start with a hyphen, dot or plus sign.
	categoryPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9+_.-]*$`)
	namePattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9+_-]*$`)
	slotPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9+_.-]*$`)
)

// CPV is an installed package version: category, package name, version and revision.
type CPV struct {
	Category string
	Name     string
	Version  string
	// Revision is the revision without its leading "-", such as "r1", or empty without one.
	Revision string
}

// Slot is a package slot with its optional sub-slot.
type Slot struct {
	Main string
	Sub  string
}

// ValidCategory reports whether s is a valid category name.
func ValidCategory(s string) bool {
	return categoryPattern.MatchString(s)
}

// ValidName reports whether name is a valid package name: PMS also rejects a name that ends in a hyphen
// followed by something that would read as a version.
func ValidName(name string) bool {
	if !namePattern.MatchString(name) {
		return false
	}

	for hyphen := range len(name) {
		if name[hyphen] == '-' && ValidVersion(name[hyphen+1:]) {
			return false
		}
	}

	return true
}

// ParseCP parses "category/name".
func ParseCP(s string) (string, string, error) {
	category, name, found := strings.Cut(s, "/")
	if !found || !ValidCategory(category) || !ValidName(name) {
		return "", "", fmt.Errorf("%w: %q is not category/name", ErrInvalid, s)
	}

	return category, name, nil
}

// ParseCPV parses "category/name-version[-rN]".
func ParseCPV(s string) (CPV, error) {
	category, pf, found := strings.Cut(s, "/")
	if !found {
		return CPV{}, fmt.Errorf("%w: %q has no category", ErrInvalid, s)
	}

	return ParsePF(category, pf)
}

// ParsePF parses the directory name of an installed package, "name-version[-rN]", within its category.
func ParsePF(category, nameVersion string) (CPV, error) {
	if !ValidCategory(category) {
		return CPV{}, fmt.Errorf("%w: category %q", ErrInvalid, category)
	}

	// The version starts at the first hyphen that leaves a valid name before it and a version after it.
	for hyphen := range len(nameVersion) {
		name, rest := nameVersion[:hyphen], nameVersion[hyphen+1:]
		if nameVersion[hyphen] != '-' || !ValidName(name) || !ValidVersion(rest) {
			continue
		}

		version, revision, _ := strings.Cut(rest, "-")

		return CPV{Category: category, Name: name, Version: version, Revision: revision}, nil
	}

	return CPV{}, fmt.Errorf("%w: %q has no version", ErrInvalid, category+"/"+nameVersion)
}

// WithoutBuildID is name, that of a binary package, without the build that FEATURES=binpkg-multi-instance puts at
// its end, as "name-version-1".
func WithoutBuildID(name string) string {
	before, build, found := strings.CutLast(name, "-")
	if !found || build == "" || strings.Trim(build, "0123456789") != "" {
		return name
	}

	return before
}

// CP is "category/name".
func (c CPV) CP() string {
	return c.Category + "/" + c.Name
}

// PF is "name-version[-rN]", the name of the package's directory in the database.
func (c CPV) PF() string {
	pf := c.Name + "-" + c.Version
	if c.Revision != "" {
		pf += "-" + c.Revision
	}

	return pf
}

// String is "category/name-version[-rN]".
func (c CPV) String() string {
	return c.Category + "/" + c.PF()
}

// ParseSlot parses "slot[/subslot]" as the SLOT file of an installed package records it.
func ParseSlot(s string) (Slot, error) {
	main, sub, hasSub := strings.Cut(strings.TrimSpace(s), "/")
	if !slotPattern.MatchString(main) || (hasSub && !slotPattern.MatchString(sub)) {
		return Slot{}, fmt.Errorf("%w: slot %q", ErrInvalid, s)
	}

	return Slot{Main: main, Sub: sub}, nil
}

// String is "slot" or "slot/subslot".
func (s Slot) String() string {
	if s.Sub == "" {
		return s.Main
	}

	return s.Main + "/" + s.Sub
}
