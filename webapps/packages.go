package webapps

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// StateDir keeps, for each package whose emerge --config or commands ran, its State: StateDir/CATEGORY/NAME.
const StateDir = "/var/lib/glus/webapps"

// Init systems, as Services handles them.
const (
	OpenRC  = "openrc"
	Systemd = "systemd"
)

const (
	mergingPrefix = "-MERGING-"
	stateDirMode  = 0o755
)

// Installed is the newest installed version of pkg, a "category/name", in the tree at root, or empty.
func Installed(root *fsroot.Root, pkg string) (string, error) {
	category, name, _ := strings.Cut(pkg, "/")

	entries, err := root.ReadDir(path.Join(vdb.DatabaseDir, category))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("installed packages: %w", err)
	}

	newest := ""

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), mergingPrefix) {
			continue
		}

		cpv, err := atom.ParsePF(category, entry.Name())
		if err != nil || cpv.Name != name {
			continue
		}

		_, err = root.Lstat(path.Join(vdb.DatabaseDir, category, entry.Name(), "CONTENTS"))
		if err == nil && (newest == "" || atom.CompareVersions(cpv.VR(), newest) > 0) {
			newest = cpv.VR()
		}
	}

	return newest, nil
}

// State is what emerge --config, or the commands, of a package last ran for.
type State struct {
	// Version is the version of the package, empty before they first ran.
	Version string
	// Merge is the COUNTER of the last merge of the packages that the definition watches, 0 without one.
	Merge int64
}

// Configured is the State of pkg: its version on a line, and the merge on the next one when there is one.
func Configured(root *fsroot.Root, pkg string) (State, error) {
	content, err := root.ReadFile(path.Join(StateDir, pkg))
	if errors.Is(err, fs.ErrNotExist) {
		return State{Version: "", Merge: 0}, nil
	}

	if err != nil {
		return State{Version: "", Merge: 0}, fmt.Errorf("configured packages: %w", err)
	}

	version, merge, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
	state := State{Version: strings.TrimSpace(version), Merge: 0}

	// A merge that cannot be read, or that a glus that watched nothing did not record, is none: every merge of the
	// packages that the definition watches comes after it.
	counter, err := strconv.ParseInt(strings.TrimSpace(merge), 10, 64)
	if err == nil {
		state.Merge = counter
	}

	return state, nil
}

// MarkConfigured records that emerge --config, or the commands, of pkg ran for state.
func MarkConfigured(root *fsroot.Root, pkg string, state State) error {
	name := root.Host(path.Join(StateDir, pkg))

	err := os.MkdirAll(path.Dir(name), stateDirMode) //nolint:gosec // Read by everyone, as /var/lib.
	if err != nil {
		return fmt.Errorf("configured packages: %w", err)
	}

	content := state.Version + "\n"
	if state.Merge > 0 {
		content += strconv.FormatInt(state.Merge, 10) + "\n"
	}

	return atomicfile.Replace(name, []byte(content))
}

// LastMerge is the COUNTER of the last merge of the installed packages that match one of patterns, as
// category/name with the wildcards of path.Match, or 0. Portage counts its merges in COUNTER: a package merged
// later has a higher one.
func LastMerge(root *fsroot.Root, patterns []string) (int64, error) {
	if len(patterns) == 0 {
		return 0, nil
	}

	categories, err := root.ReadDir(vdb.DatabaseDir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	if err != nil {
		return 0, fmt.Errorf("installed packages: %w", err)
	}

	var last int64

	for _, category := range categories {
		last = max(last, lastMergeIn(root, category.Name(), patterns))
	}

	return last, nil
}

// lastMergeIn is the COUNTER of the last merge of the installed packages of category that match one of patterns,
// or 0. A package whose COUNTER cannot be read counts as none.
func lastMergeIn(root *fsroot.Root, category string, patterns []string) int64 {
	entries, err := root.ReadDir(path.Join(vdb.DatabaseDir, category))
	if err != nil {
		return 0
	}

	var last int64

	for _, entry := range entries {
		cpv, err := atom.ParsePF(category, entry.Name())
		if err != nil || !matchesAny(patterns, cpv.CP()) {
			continue
		}

		counter, err := root.ReadFile(path.Join(vdb.DatabaseDir, category, entry.Name(), "COUNTER"))
		if err != nil {
			continue
		}

		value, err := strconv.ParseInt(strings.TrimSpace(string(counter)), 10, 64)
		if err == nil {
			last = max(last, value)
		}
	}

	return last
}

func matchesAny(patterns []string, pkg string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		matched, err := path.Match(pattern, pkg)

		return err == nil && matched
	})
}

// InitSystem is the init system that runs the tree at root: systemd when it booted it, as sd_booted(3) checks,
// else OpenRC.
func InitSystem(root *fsroot.Root) string {
	info, err := root.Lstat("/run/systemd/system")
	if err == nil && info.IsDir() {
		return Systemd
	}

	return OpenRC
}

// Enabled tells whether service starts at boot in the tree at root: OpenRC has it in a runlevel, systemd in the
// wants of a unit.
func Enabled(root *fsroot.Root, init, service string) bool {
	dir, name := "/etc/runlevels", service
	if init == Systemd {
		dir, name = "/etc/systemd/system", service+".service"
	}

	entries, err := root.ReadDir(dir)
	if err != nil {
		return false
	}

	for _, entry := range entries {
		if init == Systemd && !strings.HasSuffix(entry.Name(), ".wants") {
			continue
		}

		_, err := root.Lstat(path.Join(dir, entry.Name(), name))
		if err == nil {
			return true
		}
	}

	return false
}

// Exists tells whether name exists in the tree at root.
func Exists(root *fsroot.Root, name string) bool {
	_, err := root.Lstat(name)

	return err == nil
}
