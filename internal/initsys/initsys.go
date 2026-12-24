// Package initsys tells where OpenRC and systemd keep the scripts, the units and the links that start the services
// of a system.
package initsys

import (
	"path"
	"slices"

	"github.com/inode64/glus/fsroot"
)

const (
	// Scripts holds the services of OpenRC.
	Scripts = "/etc/init.d"
	// Settings holds the settings that the services of OpenRC read.
	Settings = "/etc/conf.d"
	// Runlevels holds a directory for each runlevel of OpenRC, with links to the services that it starts.
	Runlevels = "/etc/runlevels"
	// LocalScripts holds the scripts that the service local of OpenRC runs.
	LocalScripts = "/etc/local.d"
	// Units holds the units and the drop-ins of the host for systemd, and the links that enable units.
	Units = "/etc/systemd/system"
	// SystemdBooted is a directory while systemd runs the system, as sd_booted(3) checks.
	SystemdBooted = "/run/systemd/system"
)

// Systemd tells whether systemd runs the system at root. A tree that is not running has nothing in /run.
func Systemd(root *fsroot.Root) bool {
	info, err := root.Lstat(SystemdBooted)
	if err != nil {
		return false
	}

	return info.IsDir()
}

// StartsUnits tells whether dir, a directory of units as multi-user.target.wants, holds links to the units that
// another unit starts.
func StartsUnits(dir string) bool {
	return slices.Contains([]string{".wants", ".requires", ".upholds"}, path.Ext(dir))
}
