package rc2systemdcmd

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
)

// ownDropIn is the drop-in that glus writes for a unit of a package.
const ownDropIn = "openrc.conf"

var (
	// assigned matches the lines of a file of /etc/conf.d that set a variable.
	assigned = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(\w+)=`)
	// ofOpenRC matches the variables that OpenRC reads itself, or its start-stop-daemon.
	ofOpenRC = regexp.MustCompile(`^(rc|RC|SSD)_`)
	// beforeNetwork matches the order of the units that prepare the network, or that make it.
	beforeNetwork = regexp.MustCompile(`(?m)^Before=.*\bnetwork`)
	// early matches the units that may start before the basic system is ready, for which the others wait.
	early = regexp.MustCompile(`(?m)^DefaultDependencies=(no|false|0|off)\b`)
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

// serviceUnit is the unit of the service that starts its daemon, or empty.
func (i *service) serviceUnit() string {
	for _, used := range i.units {
		if strings.HasSuffix(used.name, serviceSuffix) && used.name != localUnit {
			return used.name
		}
	}

	return ""
}

// carried are the drop-ins that give the units of the packages what the settings of OpenRC give to the services:
// their order, their limits and priorities, and the variables that they export.
func (s *system) carried() ([]setting, error) {
	var list []setting

	for _, item := range s.items {
		name := item.serviceUnit()
		if name == "" || item.daemon != nil || strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		drop := path.Join(initsys.Units, name+".d", ownDropIn)
		order, _ := s.ownOrder(&item)
		process, variables, secret := item.given(drop)
		lines := []string{written + ", from the settings of the service " + item.name + " of OpenRC."}

		if len(order) > 0 {
			lines = append(append(lines, "[Unit]"), order...)
		}

		if len(process)+len(variables) > 0 {
			lines = slices.Concat(lines, []string{"[Service]"}, process, variables)
		}

		// With nothing to give, only a drop-in of an earlier run is written again.
		if len(lines) == 1 && s.lacks(drop) {
			continue
		}

		list = append(list, secret...)
		list = append(list, setting{
			name: drop, content: strings.Join(lines, "\n") + "\n", target: "",
			from: "gives " + name + " the settings of OpenRC for " + item.name, like: "",
		})
	}

	return slices.DeleteFunc(list, func(item setting) bool { return unitText(s.root, item.name) == item.content }), nil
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

// ownOrder are the settings that order the unit of the service as rc_need and the like do in its files of OpenRC,
// and those of them that glus cannot give to the unit.
func (s *system) ownOrder(item *service) ([]string, []string) {
	var lines, lost []string

	unit := item.serviceUnit()
	text := s.textOf(item.units)

	for _, setting := range s.ordering(item.name) {
		for name := range strings.FieldsSeq(setting.names) {
			// A service of systemd needs nothing that a "!" would take from it.
			if setting.key == provideKey || strings.HasPrefix(name, "!") {
				continue
			}

			found := s.relation(setting.key, name)

			switch {
			case len(found) == 0 && s.isSettled(setting.key, name):
			case len(found) == 0 || unit == "" || s.contradicts(unit, text, found):
				lost = append(lost, "rc_"+setting.key+"="+name)
			default:
				lines = append(lines, found...)
			}
		}
	}

	return joined(lines), slices.Compact(lost)
}

// isSettled tells whether a unit needs no order with the service called name, which has none: systemd does its work,
// its unit comes with the update, which reads the services again, or nothing starts it and OpenRC would not either.
func (s *system) isSettled(key, name string) bool {
	if name == loopback || name == "logger" {
		return true
	}

	names := append([]string{name}, s.tree.providers[name]...)
	started := false

	for _, item := range s.items {
		if !slices.Contains(names, item.name) {
			continue
		}

		if item.kind == native || item.kind == awaited {
			return true
		}

		started = true
	}

	return !started && key != needKey
}

// contradicts tells whether one of lines, settings for the unit called name with text, would close a circle with the
// order that the units have already: systemd then leaves one of them out.
func (s *system) contradicts(name, text string, lines []string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		key, other, _ := strings.Cut(line, "=")
		theirs := ""

		if used, found := findUnit(s.root, other); found {
			theirs = s.textOf([]unit{used})
		}

		switch {
		case other == name, strings.Contains(theirs, name):
			return true
		case key+"=" == orderBefore:
			return early.MatchString(theirs) && !early.MatchString(text)
		default:
			return early.MatchString(text) && !early.MatchString(theirs) ||
				strings.HasPrefix(other, "network") && beforeNetwork.MatchString(text)
		}
	})
}

// ignored are the files of /etc/conf.d with settings of the host that the units of the services do not read, with
// the names of their variables: they are not as their package installed them, or no package did.
func (s *system) ignored() []string {
	var found []string

	for _, item := range s.items {
		if len(item.units) == 0 || item.daemon != nil || strings.HasPrefix(item.name, netPrefix) {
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

	for _, match := range assigned.FindAllStringSubmatch(unitText(s.root, file), -1) {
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
