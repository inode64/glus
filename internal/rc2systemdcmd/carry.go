package rc2systemdcmd

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
	"github.com/inode64/glus/internal/unitfile"
)

// ownDropIn is the drop-in that glus writes for a unit of a package.
const ownDropIn = "openrc.conf"

var (
	// assigned matches the lines of a file of /etc/conf.d that set a variable.
	assigned = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(\w+)=`)
	// ofOpenRC matches the variables that OpenRC reads itself, or its start-stop-daemon.
	ofOpenRC = regexp.MustCompile(`^(rc|RC|SSD)_`)
)

// readSettings follows the settings of the services whose units a package installed.
func (s *system) readSettings(ctx context.Context) {
	for index := range s.items {
		item := &s.items[index]
		if len(item.units) == 0 || item.daemon != nil || strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		item.settings, item.fault = openrc.Settings(ctx, s.root, item.name)
	}
}

// serviceUnit is the unit of the service that starts its daemon or runs its commands, or empty.
func (i *service) serviceUnit() string {
	for _, used := range i.units {
		if strings.HasSuffix(used.Name, unitfile.ServiceSuffix) {
			return used.Name
		}
	}

	return ""
}

// carried are the drop-ins that give the units of the packages what OpenRC gives to the services: their order, and
// from their settings the limits, the priorities and the variables that they export.
func (s *system) carried() ([]setting, error) {
	var list []setting

	for _, item := range s.items {
		name := item.serviceUnit()
		if name == "" || item.daemon != nil || strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		drop := path.Join(initsys.Units, name+".d", ownDropIn)
		process, variables, secret := item.given(drop)
		lines := []string{written + ", from the service " + item.name + " of OpenRC."}

		if len(item.order) > 0 {
			lines = append(append(lines, "[Unit]"), item.order...)
		}

		if own := slices.Concat(item.start, process, variables); len(own) > 0 {
			lines = append(append(lines, "[Service]"), own...)
		}

		// With nothing to give, only a drop-in of an earlier run is written again.
		if len(lines) == 1 && s.lacks(drop) {
			continue
		}

		list = append(list, secret...)
		list = append(list, setting{
			name: drop, content: strings.Join(lines, "\n") + "\n", target: "",
			from: "gives " + name + " what OpenRC gives to " + item.name, like: "",
		})
	}

	return slices.DeleteFunc(
		list,
		func(item setting) bool { return unitfile.Text(s.root, item.name) == item.content },
	), nil
}

// given are the limits, the priorities and the variables that the settings of the service give to its drop-in, with
// the file of the variables that not everyone may read. What a unit cannot have is told as not read.
func (i *service) given(drop string) ([]string, []string, []setting) {
	if i.settings == nil {
		return nil, nil, nil
	}

	variables, secret := variableLines(i.settings, drop, "the settings of "+i.name)

	process, err := processLines(i.settings)
	if err != nil {
		return nil, variables, secret
	}

	return process, variables, secret
}

// ignored are the files of /etc/conf.d with settings of the host that the units of the services do not read, with
// the names of their variables: they are not as their package installed them, or no package did.
func (s *system) ignored() []string {
	var found []string

	for _, item := range s.items {
		if len(item.units) == 0 || item.daemon != nil || len(item.start) > 0 ||
			strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		text := s.textOf(item.units)

		for _, file := range settingsFiles(item.name) {
			if !s.changed(file) || strings.Contains(text, file) {
				continue
			}

			if names := s.unread(&item, file); len(names) > 0 {
				found = append(found, file+" ("+strings.Join(names, ", ")+"), by "+unitList(item.units))
			}
		}
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// settingsFiles are the files of /etc/conf.d that OpenRC reads for the service called name.
func settingsFiles(name string) []string {
	prefix, _, _ := strings.Cut(name, ".")

	return slices.Compact([]string{path.Join(initsys.Settings, prefix), path.Join(initsys.Settings, name)})
}

// unread are the variables of the file that no unit gets, or why they are not known.
func (s *system) unread(item *service, file string) []string {
	if item.fault != nil {
		return []string{item.fault.Error()}
	}

	var names []string

	for _, match := range assigned.FindAllStringSubmatch(unitfile.Text(s.root, file), -1) {
		if item.settings.Variables[match[1]] != "" && !ofOpenRC.MatchString(match[1]) {
			names = append(names, match[1])
		}
	}

	slices.Sort(names)
	names = slices.Compact(names)

	_, err := processLines(item.settings)
	if err != nil {
		names = append(names, err.Error())
	}

	return names
}
