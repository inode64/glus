package webapps

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// StateDir keeps, for each package whose emerge --config ran, the version it ran for: StateDir/CATEGORY/NAME.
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

// Configured is the version of pkg for which emerge --config last ran, or empty.
func Configured(root *fsroot.Root, pkg string) (string, error) {
	content, err := root.ReadFile(path.Join(StateDir, pkg))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("configured packages: %w", err)
	}

	return strings.TrimSpace(string(content)), nil
}

// MarkConfigured records that emerge --config ran for version of pkg.
func MarkConfigured(root *fsroot.Root, pkg, version string) error {
	name := root.Host(path.Join(StateDir, pkg))

	err := os.MkdirAll(path.Dir(name), stateDirMode)
	if err != nil {
		return fmt.Errorf("configured packages: %w", err)
	}

	return atomicfile.Replace(name, []byte(version+"\n"))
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
