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
	pattern, architecture, _ := strings.Cut(name, ":")
	matched := false

	for index, pkg := range packages {
		found, err := path.Match(pattern, pkg.Name)
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}

		if found && pkg.Present() && (architecture == "" || architecture == pkg.Architecture) {
			picked[index], matched = true, true
		}
	}

	return matched, nil
}
