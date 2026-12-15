package dpkg

import (
	"fmt"
	"path"
	"strings"
)

// Select returns the packages present on disk that names choose, in the order of packages, and the indexes of the
// names that choose none; every package present without names. A name holds the wildcards of path.Match, and may
// end in ":" and the architecture of the packages it chooses, as dpkg-query takes it: libc6:i386, 'linux-image-*'.
func Select(packages []Package, names []string) ([]Package, []int, error) {
	if len(packages) == 0 {
		err := CheckPatterns(names)
		if err != nil {
			return nil, nil, err
		}
	}

	picked := make([]bool, len(packages))

	var unmatched []int

	for index, name := range names {
		matched, err := pick(packages, name, picked)
		if err != nil {
			return nil, nil, err
		}

		if !matched {
			unmatched = append(unmatched, index)
		}
	}

	chosen := make([]Package, 0, len(packages))

	for index, pkg := range packages {
		if picked[index] || len(names) == 0 && pkg.Present() {
			chosen = append(chosen, pkg)
		}
	}

	return chosen, unmatched, nil
}

// pick marks in picked the packages present that name chooses, and tells whether it chooses any.
func pick(packages []Package, name string, picked []bool) (bool, error) {
	matched := false

	for index, pkg := range packages {
		found, err := Chooses(name, pkg.Name, pkg.Architecture)
		if err != nil {
			return false, err
		}

		if found && pkg.Present() {
			picked[index], matched = true, true
		}
	}

	return matched, nil
}

// CheckPatterns validates the package patterns even when there are no packages to match.
func CheckPatterns(names []string) error {
	for _, name := range names {
		_, err := Chooses(name, "", "")
		if err != nil {
			return err
		}
	}

	return nil
}

// Chooses tells whether name, as Select takes it, chooses the package called pkg of architecture.
func Chooses(name, pkg, architecture string) (bool, error) {
	pattern, wanted, _ := strings.Cut(name, ":")

	found, err := path.Match(pattern, pkg)
	if err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}

	return found && (wanted == "" || wanted == architecture), nil
}

// NativeArchitecture is the architecture of the system among its packages: that of dpkg, which runs on it, or ""
// when dpkg is not among them.
func NativeArchitecture(packages []Package) string {
	for _, pkg := range packages {
		if pkg.Name == "dpkg" && pkg.Present() {
			return pkg.Architecture
		}
	}

	return ""
}
