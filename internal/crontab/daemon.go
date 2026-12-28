// Package crontab reads the tables of the crons of Gentoo and Debian and tells which one runs the jobs of a system.
package crontab

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/unitfile"
)

// The names of the crons that glus knows.
const (
	Fcron  = "fcron"
	Cronie = "cronie"
	// Vixie is the cron of Debian, whose service has that name.
	Vixie = "cron"
	Dcron = "dcron"
	// SystemdCron makes timers of the tables, and has no daemon.
	SystemdCron = "systemd-cron"
	// Target starts the timers of systemd-cron.
	Target = "cron.target"
)

// ErrNone tells that the system has none of those crons.
var ErrNone = errors.New("no cron that glus knows is installed")

// Written begins the units that glus cron2systemd writes. Their first line ends with ofCron and the name of the cron.
const (
	Written = "# Written by glus cron2systemd"
	ofCron  = " of "
)

// Heading is the first line of the units for a job of the cron called name.
func (j *Job) Heading(name string) string { return Written + " from " + j.Where() + ofCron + name }

// Converted tells whether systemd starts timers that glus cron2systemd wrote for the jobs of the cron called name.
func Converted(root *fsroot.Root, name string) bool {
	return slices.ContainsFunc(unitfile.Enabled(root), func(unit string) bool {
		first, _, _ := strings.Cut(unitfile.Text(root, path.Join(initsys.Units, unit)), "\n")

		return strings.HasPrefix(first, Written) && strings.HasSuffix(first, ofCron+name)
	})
}

// Names are the crons that glus knows.
func Names() []string { return []string{Fcron, Cronie, Vixie, Dcron, SystemdCron} }

// Cron is a cron of the system.
type Cron struct {
	Name string
	// Starts tells whether the init of the system starts it.
	Starts bool
}

// Service is the unit that starts the cron.
func (c Cron) Service() string {
	if c.Name == SystemdCron {
		return Target
	}

	return c.Name + unitfile.ServiceSuffix
}

// Installed are the crons of the system at root, those that its init starts first. Without a systemd that runs the
// system, the runlevels of OpenRC tell what starts; systemd-cron needs systemd, so it starts nothing there.
func Installed(root *fsroot.Root) []Cron {
	var starting, idle []Cron

	enabled := unitfile.Enabled(root)
	runlevels, err := root.ReadDir(initsys.Runlevels)
	byOpenRC := err == nil && !initsys.Systemd(root)

	for _, name := range Names() {
		item := Cron{Name: name, Starts: false}
		_, hasUnit := unitfile.Find(root, item.Service())
		_, err := root.Stat(path.Join(initsys.Scripts, name))

		if !hasUnit && err != nil {
			continue
		}

		if byOpenRC {
			item.Starts = slices.ContainsFunc(runlevels, func(level fs.DirEntry) bool {
				_, err := root.Lstat(path.Join(initsys.Runlevels, level.Name(), name))

				return err == nil
			})
		} else {
			item.Starts = slices.Contains(enabled, item.Service())
		}

		if item.Starts {
			starting = append(starting, item)
		} else {
			idle = append(idle, item)
		}
	}

	return append(starting, idle...)
}
