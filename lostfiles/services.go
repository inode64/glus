package lostfiles

import (
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
)

const (
	// initOpenRC names OpenRC as rule headers and Info.Init do.
	initOpenRC = "openrc"
	// openRCState is where OpenRC records the state of its services while it runs.
	openRCState = "/run/openrc"
	// maxUnits bounds the systemd units that one answer asks about, through the units that start them.
	maxUnits = 32
	// loadState, activeState and fileState are the properties of systemctl show that tell whether a unit has a
	// unit file, runs, and is enabled, and busName is the one with its name on D-Bus, or empty.
	loadState   = "LoadState"
	activeState = "ActiveState"
	fileState   = "UnitFileState"
	busName     = "BusName"
)

// unitName matches a systemd unit that may run, or an instance of a template; a template itself, as
// getty@.service, does not run, and each of its instances runs apart.
var unitName = regexp.MustCompile(
	`^[\w:.\\-]+(@[\w:.\\-]+)?\.(service|socket|mount|automount|swap|target|path|timer|slice|scope)$`,
)

// openRCStates are the directories of /run/openrc that list the services that run, or that OpenRC is starting,
// stopping, keeps for later or saw fail.
func openRCStates() []string {
	return []string{"started", "starting", "stopping", "inactive", "wasinactive", "hotplugged", "failed"}
}

// unitStarters are the properties of systemctl show that name the units that start a unit when they start, end or
// trigger it.
func unitStarters() []string {
	return []string{"WantedBy", "RequiredBy", "BoundBy", "UpheldBy", "TriggeredBy", "OnFailureOf", "OnSuccessOf"}
}

// initDir is a directory where an init system finds its services, their settings and the links that start them.
type initDir struct {
	path string
	// init reads it, or is empty when no service can be told that uses it alone, as with the user units of systemd,
	// which run whenever their user logs in.
	init string
}

// initUse is a file of an init system that names a path, or a link of it that leads there, with the reason.
type initUse struct {
	file, reason string
}

// service is an OpenRC service or a systemd unit, by its init system and its name.
type service struct {
	init, name string
	// settings tells that it is asked about for its file of /etc/conf.d, which other services may read too.
	settings bool
}

// serviceOf is the service that file, below resolved, the directory of dir on the tree, serves: the script of
// /etc/init.d, its settings in /etc/conf.d and its link in a runlevel name it, as the local scripts of /etc/local.d
// serve "local"; a file of systemd is the unit, holds its drop-ins as foo.service.d, or is the link of a target
// that wants it. It is false for what glus cannot tell, as a template or a user unit.
func serviceOf(dir initDir, resolved, file string) (service, bool) {
	first, rest, nested := strings.Cut(strings.TrimPrefix(file, resolved+"/"), "/")

	switch {
	case dir.path == initsys.LocalScripts:
		return service{init: initOpenRC, name: "local", settings: false}, true
	case dir.path == initsys.Runlevels:
		// /etc/runlevels/<runlevel>/<service>.
		return service{init: initOpenRC, name: rest, settings: false}, nested && !strings.Contains(rest, "/")
	case dir.init == initOpenRC:
		return service{init: initOpenRC, name: first, settings: dir.path == initsys.Settings}, !nested
	case dir.init == initSystemd:
		unit := unitOf(first, rest, nested)

		return service{init: initSystemd, name: unit, settings: false}, unit != ""
	default:
		return service{init: "", name: "", settings: false}, false
	}
}

// unitOf is the unit that the path first/rest of a directory of systemd units serves, or empty.
func unitOf(first, rest string, nested bool) string {
	unit := first

	switch {
	case !nested:
	case strings.Contains(rest, "/"):
		return ""
	case strings.HasSuffix(first, ".d"):
		unit = strings.TrimSuffix(first, ".d")
	// The links of foo.target.wants, .requires and .upholds are named after the units that foo.target starts.
	case initsys.StartsUnits(first):
		unit = rest
	default:
		return ""
	}

	if !unitName.MatchString(unit) {
		return ""
	}

	return unit
}

// idle tells why svc neither runs nor starts, as openRCIdle and unitIdle tell, or is empty; known keeps the answers
// of one deletion.
func (s *Scanner) idle(ctx context.Context, svc service, known map[service]string) string {
	why, answered := known[svc]
	if answered {
		return why
	}

	switch {
	case svc.init == initOpenRC:
		why = openRCIdle(s.cfg.Root, svc.name)
	// systemctl answers for the system that runs, and the tree is that system only while systemd runs it.
	case svc.init == initSystemd && s.showUnit != nil && initsys.Systemd(s.cfg.Root):
		why = s.unitIdle(ctx, svc.name, map[string]bool{})
	}

	known[svc] = why

	if why != "" && svc.settings && s.settingsRead(ctx, svc.name, known) {
		known[svc] = ""
	}

	return known[svc]
}

// settingsRead tells whether a service that may run, other than name, reads the settings of name, or glus cannot tell:
// the scripts of rpc.statd and rpc.gssd read those of nfs, and a systemd unit names those that it reads in
// EnvironmentFile. known holds name already, so settings that name one another end.
func (s *Scanner) settingsRead(ctx context.Context, name string, known map[service]string) bool {
	used, _, err := s.initUses(ctx, path.Join(initsys.Settings, name), known)

	return err != nil || len(used) > 0 || openRCVariantRuns(s.cfg.Root, name)
}

// openRCVariantRuns tells whether a service named after name and a suffix may run, as openvpn.work, for which
// openrc-run reads the settings of openvpn too, whether its script is a link or a copy.
func openRCVariantRuns(root *fsroot.Root, name string) bool {
	entries, err := root.ReadDir(initsys.Scripts)

	return err != nil || slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return strings.HasPrefix(entry.Name(), name+".") && openRCScript(root, entry.Name()) &&
			openRCIdle(root, entry.Name()) == ""
	})
}

// openRCIdle tells why the OpenRC service name neither runs nor starts, or is empty when it may or glus cannot
// tell. OpenRC records what it starts while it runs, and starts nothing while systemd runs the system; a tree where
// neither runs, as one that does not boot now, tells nothing. A service runs when it, or a link to its script as
// net.eth0 to net.lo, is started, scheduled or in a runlevel. Only a script that openrc-run runs is a service:
// functions.sh, which the scripts source, or settings without a script, are not.
func openRCIdle(root *fsroot.Root, name string) string {
	if !isDirIn(root, openRCState) && !initsys.Systemd(root) || !openRCScript(root, name) {
		return ""
	}

	for _, alias := range append([]string{name}, scriptLinks(root, name)...) {
		if openRCStarts(root, alias) {
			return ""
		}
	}

	return name + " is neither started nor in a runlevel"
}

// openRCScript tells whether /etc/init.d/name is a script that openrc-run, or runscript before it, runs.
func openRCScript(root *fsroot.Root, name string) bool {
	line, _, _ := strings.Cut(string(readSmall(root, path.Join(initsys.Scripts, name), smallLimit)), "\n")

	return strings.HasPrefix(line, "#!") &&
		(strings.Contains(line, "openrc-run") || strings.Contains(line, "runscript"))
}

// scriptLinks are the scripts of /etc/init.d that are links to the script name.
func scriptLinks(root *fsroot.Root, name string) []string {
	entries, err := root.ReadDir(initsys.Scripts)
	if err != nil {
		return nil
	}

	var links []string

	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}

		target, err := root.Readlink(path.Join(initsys.Scripts, entry.Name()))
		if err == nil && path.Base(target) == name {
			links = append(links, entry.Name())
		}
	}

	return links
}

// openRCStarts tells whether OpenRC runs the service name, is starting or stopping it, keeps it for later, saw it
// fail, will start it after another one, or starts it in a runlevel.
func openRCStarts(root *fsroot.Root, name string) bool {
	for _, state := range openRCStates() {
		_, err := root.Lstat(path.Join(openRCState, state, name))
		if err == nil {
			return true
		}
	}

	// /run/openrc/scheduled/<service>/<name> starts name after <service>, as /etc/runlevels/<runlevel>/<name> does
	// in <runlevel>.
	for _, dir := range []string{openRCState + "/scheduled", initsys.Runlevels} {
		entries, err := root.ReadDir(dir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			_, err := root.Lstat(path.Join(dir, entry.Name(), name))
			if err == nil {
				return true
			}
		}
	}

	return false
}

// unitIdle tells why the systemd unit neither runs nor starts, or is empty when it may or glus cannot tell, as
// unitAlone tells from its properties and those of the units that start it. asked are the units asked about, which
// count as not starting: units that start one another start nothing unless another one starts them.
func (s *Scanner) unitIdle(ctx context.Context, unit string, asked map[string]bool) string {
	if len(asked) >= maxUnits {
		return ""
	}

	asked[unit] = true

	properties, err := s.showUnit(ctx, unit)
	if err != nil {
		return ""
	}

	why, starters := unitAlone(unit, properties)

	for _, starter := range starters {
		if !asked[starter] && s.unitIdle(ctx, starter, asked) == "" {
			return ""
		}
	}

	return why
}

// unitAlone tells from the properties of unit why it neither runs nor starts, or is empty when it may, and the
// units that start it, which must not start either. An inactive unit does not start when its unit file is gone or
// masked, nor when it is disabled or static and the units that start it do not start. A static unit that no other
// starts runs on demand, as a command starts it, and D-Bus may start any unit that has a name there.
func unitAlone(unit string, properties map[string]string) (string, []string) {
	load, state := properties[loadState], properties[fileState]

	switch {
	case properties[activeState] != "inactive":
		return "", nil
	case load == "not-found":
		return unit + " has no unit file", nil
	case load == "masked" || strings.HasPrefix(state, "masked"):
		return unit + " is masked", nil
	case load != "loaded" || state != "disabled" && state != "static" || properties[busName] != "":
		return "", nil
	}

	var starters []string
	for _, property := range unitStarters() {
		starters = append(starters, strings.Fields(properties[property])...)
	}

	switch {
	case len(starters) > 0:
		return unit + " is " + state + " and inactive, and the units that start it do not run", starters
	case state == "static":
		return "", nil
	default:
		return unit + " is disabled and inactive", nil
	}
}

// systemctlShow reads the properties of unit that unitIdle needs from the systemd that runs the system.
func systemctlShow(ctx context.Context, unit string) (map[string]string, error) {
	properties := slices.Concat([]string{loadState, activeState, fileState, busName}, unitStarters())

	// unit is the name of a file that unitName matched, or one that systemctl itself gave; no shell reads it, and
	// "--" keeps it from being taken for an option.
	args := []string{"show", "--no-pager", "--property=" + strings.Join(properties, ","), "--", unit}

	out, err := exec.CommandContext(ctx, "systemctl", args...).Output() //nolint:gosec // unit is checked above.
	if err != nil {
		return nil, fmt.Errorf("systemctl show %s: %w", unit, err)
	}

	values := map[string]string{}

	for line := range strings.Lines(string(out)) {
		key, value, found := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if found {
			values[key] = value
		}
	}

	return values, nil
}

// unitsOf reads the properties of systemd units with systemctl when root is the running system; of another tree,
// systemctl tells nothing.
func unitsOf(root *fsroot.Root) func(ctx context.Context, unit string) (map[string]string, error) {
	if root.Dir() != "/" {
		return nil
	}

	return systemctlShow
}

// isDirIn tells whether name is a directory of root, not a link to one.
func isDirIn(root *fsroot.Root, name string) bool {
	info, err := root.Lstat(name)
	if err != nil {
		return false
	}

	return info.IsDir()
}
