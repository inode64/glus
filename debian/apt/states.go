package apt

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
)

// ExtendedStates is where apt records the packages that it installed as dependencies of others.
const ExtendedStates = "/var/lib/apt/extended_states"

// AutoInstalled reads the packages of root that apt installed as dependencies of others, as "name:architecture":
// those that apt-mark showauto lists, and that apt-get autoremove removes once nothing depends on them. apt names
// the packages of architecture "all" with the architecture of the system. A system where apt marked none may have
// no such file.
func AutoInstalled(root *fsroot.Root) (map[string]bool, error) {
	auto := map[string]bool{}

	file, err := root.Open(ExtendedStates)
	if errors.Is(err, fs.ErrNotExist) {
		return auto, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the states of apt: %w", err)
	}

	err = dpkg.ReadStanzas(file, func(fields map[string]string) error {
		if fields["Auto-Installed"] == "1" {
			auto[fields["Package"]+":"+fields["Architecture"]] = true
		}

		return nil
	})

	err = errors.Join(err, file.Close())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ExtendedStates, err)
	}

	return auto, nil
}
