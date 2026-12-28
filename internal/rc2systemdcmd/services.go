package rc2systemdcmd

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	// openRCStarted holds a link for each service that runs, and openRCTree the dependencies between the services.
	openRCStarted = "/run/openrc/started"
	openRCTree    = "/run/openrc/deptree"
	openRCPackage = "sys-apps/openrc"
	// localService runs the scripts of /etc/local.d, and localUnit is the unit that glus writes to do it.
	localService = "local"
	localUnit    = "openrc-local.service"
	// netPrefix begins the services of netifrc, one per interface, and loopback is that of lo.
	netPrefix = "net."
	loopback  = "net.lo"
	// multiUser is the target of a system that has started.
	multiUser = "multi-user.target"
	nutTarget = "nut.target"
	samba     = "samba"
	phpFPM    = "php-fpm"
	// treeLimit bounds how much of the tree of dependencies is read.
	treeLimit = 16 << 20
)

// kind is what becomes of a service of OpenRC.
type kind uint8

const (
	// native is a service whose work systemd does itself, as that of a cron whose jobs are timers.
	native kind = iota
	// converted is a service with units to enable.
	converted
	// onDemand is a service whose units need no enabling: udev, D-Bus or another unit starts them.
	onDemand
	// skipped is a service that --skip leaves without a unit.
	skipped
	// awaited is a service whose package installs its unit once it is built with USE=systemd.
	awaited
	// unmatched is a service without a unit.
	unmatched
)

// service is a service of OpenRC and what becomes of it.
type service struct {
	name string
	// script is the name of its script, its links followed: net.lo for net.eth0.
	script string
	// owner is the package that installed the script, or empty.
	owner string
	// provider is the package that installs its unit once it is built with USE=systemd, for one that awaits it.
	provider string
	// neededBy is the service that needs it, for one that no runlevel starts.
	neededBy string
	// why tells why it has no unit.
	why string
	// daemon is what its script starts, for a service whose unit glus writes.
	daemon *openrc.Daemon
	// settings are what its files of OpenRC give to its daemon, for a service with a unit of a package, and fault
	// tells why they are not known.
	settings *openrc.Daemon
	fault    error
	// order are the settings that order its unit among the others, and lost those of its files of OpenRC that glus
	// cannot give to its unit.
	order, lost []string
	// start are the settings of [Service] that make its unit start its daemon as its script does.
	start []string
	units []unitfile.Unit
	kind  kind
}

// phpVersion is the version at the end of the name of a service of PHP-FPM, as in php8.4 or php-fpm-php8.4.
var phpVersion = regexp.MustCompile(`\d+\.\d+$`)

// execStart matches the program that a unit starts, or a line that takes back those before it.
var execStart = regexp.MustCompile(`(?m)^[ \t]*ExecStart[ \t]*=[ \t]*(\S*)`)

// loopbackSettings matches a setting of netifrc that gives lo more than the addresses that systemd gives it.
var loopbackSettings = regexp.MustCompile(`(?m)^\s*(config|routes)_lo=`)

// renamed are the units of a service whose package calls them something else, or none.
func renamed(name string) []string {
	return map[string][]string{
		"clamd":          {"clamav-daemon.service"},
		"cupsd":          {"cups.service"},
		"dhcpd":          {"dhcpd4.service"},
		"dhcrelay":       {"dhcrelay4.service"},
		"dmeventd":       {"dm-event.service"},
		"freshclam":      {"clamav-freshclam.service"},
		"ip6tables":      {"ip6tables-restore.service"},
		"iptables":       {"iptables-restore.service"},
		"lvm-monitoring": {"lvm2-monitor.service"},
		"mdadm":          {"mdmonitor.service"},
		"mysql":          {"mysqld.service"},
		"nfs":            {"nfs-server.service"},
		"nfsclient":      {"nfs-client.target"},
		"nftables":       {"nftables-load.service"},
		"ntp-client":     {"ntpdate.service"},
		"radiusd":        {"freeradius.service"},
		"rpc.idmapd":     {"nfs-idmapd.service"},
		"rpc.statd":      {"rpc-statd.service"},
		"spamd":          {"spamassassin.service"},
		"syslog-ng":      {"syslog-ng@default.service"},
		// nut.target starts the others, and the enumerator writes a unit for each driver of ups.conf.
		"upsd":         {nutTarget, "nut-server.service"},
		"upsdrv":       {nutTarget, "nut-driver.target", "nut-driver-enumerator.service"},
		"upslog":       {nutTarget, "nut-logger.service"},
		"upsmon":       {nutTarget, "nut-monitor.service"},
		"vmware-tools": {"vmtoolsd.service"},
	}[name]
}

// isNative tells whether systemd does the work of the service: that of the scripts of OpenRC itself and of udev,
// and of those that assemble the disks, which udev does with systemd.
func isNative(name, owner string) bool {
	if slices.Contains([]string{"device-mapper", "lvm", "mdraid", "rpc.pipefs"}, name) {
		return true
	}

	return !strings.HasPrefix(name, "agetty") && slices.Contains([]string{
		openRCPackage, "sys-apps/opentmpfiles", "sys-apps/systemd-utils", "sys-auth/elogind",
		"sys-fs/udev-init-scripts",
	}, owner)
}

// services are the names of the services that the runlevels sysinit, boot and default start, sorted.
func services(root *fsroot.Root) []string {
	names, seen := map[string]bool{}, map[string]bool{}

	for _, level := range []string{"sysinit", "boot", "default"} {
		addLevel(root, level, names, seen)
	}

	return sortedKeys(names)
}

// addLevel adds to names the services of the runlevel, with those of the runlevels stacked on it, which are links
// to their directories. seen are the runlevels read.
func addLevel(root *fsroot.Root, level string, names, seen map[string]bool) {
	if seen[level] {
		return
	}

	seen[level] = true

	entries, err := root.ReadDir(path.Join(initsys.Runlevels, level))
	if err != nil {
		return
	}

	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry.Name(), "."):
		case isDir(root, path.Join(initsys.Runlevels, level, entry.Name())):
			addLevel(root, entry.Name(), names, seen)
		default:
			names[entry.Name()] = true
		}
	}
}

// running are the services that OpenRC runs, sorted.
func running(root *fsroot.Root) []string {
	entries, err := root.ReadDir(openRCStarted)
	if err != nil {
		return nil
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

// needed are the services that run because one of enabled needs them, though no runlevel starts them, with the
// service that needs each one.
func needed(root *fsroot.Root, enabled []string, related tree) map[string]string {
	active := running(root)
	found := map[string]string{}

	for pending := slices.Clone(enabled); len(pending) > 0; pending = pending[1:] {
		wanted := related.related[pending[0]]
		for _, need := range slices.Concat(wanted[needKey], wanted[wantKey]) {
			for _, name := range append([]string{need}, related.providers[need]...) {
				if found[name] == "" && slices.Contains(active, name) && !slices.Contains(enabled, name) {
					found[name] = pending[0]
					pending = append(pending, name)
				}
			}
		}
	}

	return found
}

// scriptOf is the name of the script of the service, its links followed, and whether there is one.
func scriptOf(root *fsroot.Root, name string) (string, bool) {
	resolved, err := root.Realpath(path.Join(initsys.Scripts, name))
	if err != nil {
		return "", false
	}

	return path.Base(resolved), true
}

// unitNames are the names that the units of the service may have, the likeliest first.
func unitNames(root *fsroot.Root, name, script string) [][]string {
	var names [][]string

	other := renamed(name)
	if script == "upsdrv" {
		// The enumerator writes the units of all the drivers, also for a service that starts one, as upsdrv.office.
		other = renamed(script)
	}

	if len(other) > 0 {
		names = append(names, other)
	}

	names = append(names, []string{name + unitfile.ServiceSuffix})

	// The name of a pool of its own, as php8.4_shop, does not end with the version, and no unit is for it.
	if version := phpVersion.FindString(name); script == phpFPM && version != "" {
		names = append(names, []string{"php-fpm@" + version + unitfile.ServiceSuffix})
	}

	// With no dot in SVCNAME, ${SVCNAME#*.} in the go2rtc script leaves the whole name.
	if name == "go2rtc" && script == name {
		info, err := root.Stat("/etc/go2rtc/go2rtc.yaml")
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			names = append(names, []string{"go2rtc@go2rtc.service"})
		}
	}

	if terminal, found := strings.CutPrefix(name, "agetty."); found {
		return append(names, []string{gettyUnit(terminal)})
	}

	// A service that links to the script of another one is an instance of it: net.eth0, openvpn.office.
	prefix := strings.TrimSuffix(script, ".lo")

	instance, found := strings.CutPrefix(name, prefix+".")
	if found && instance != "" {
		names = append(names, []string{instanceOf(root, prefix, instance)})
	}

	return names
}

// instanceOf is the unit of instance by the template of prefix. The template tells whether it takes the instance as
// written, with %i, or with the escapes of systemd undone, with %I.
func instanceOf(root *fsroot.Root, prefix, instance string) string {
	template, found := unitfile.Find(root, prefix+"@"+unitfile.ServiceSuffix)
	if found && usesUnescapedInstance(unitfile.Text(root, template.File)) {
		instance = unitfile.Escaped(instance)
	}

	return prefix + "@" + instance + unitfile.ServiceSuffix
}

// A description may show %I even when the program opens a file named with %i. Escaping a dash in that case
// would give the program a literal \x2d in its file name.
func usesUnescapedInstance(text string) bool {
	for line := range strings.Lines(text) {
		key, value, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)

		if key != "Description" && !strings.HasPrefix(key, "#") && !strings.HasPrefix(key, ";") &&
			strings.Contains(value, "%I") {
			return true
		}
	}

	return false
}

// gettyUnit is the unit that offers a login on terminal, as tty2 or ttyS0.
func gettyUnit(terminal string) string {
	if virtualTerminal.MatchString(terminal) {
		return "getty@" + terminal + unitfile.ServiceSuffix
	}

	return "serial-getty@" + unitfile.Escaped(terminal) + unitfile.ServiceSuffix
}

// resolve tells what becomes of the service: its units, or why it has none.
func (s *system) resolve(ctx context.Context, name, neededBy string) service {
	script, _ := scriptOf(s.root, name)
	item := service{
		name:     name,
		script:   script,
		provider: "",
		owner:    s.ownerOf(path.Join(initsys.Scripts, script)),
		neededBy: neededBy,
		why:      "",
		daemon:   nil,
		settings: nil,
		fault:    nil,
		order:    nil,
		lost:     nil,
		start:    nil,
		units:    nil,
		kind:     unmatched,
	}

	given := s.opts.units[name]

	switch {
	case s.opts.skip[name]:
		item.kind = skipped
	case len(given) > 0:
		s.takeGiven(&item, given)
	case item.owner == openRCPackage && slices.Contains([]string{"network", "staticroute", "user"}, script):
		item.why = "systemd does not do its work by itself, and no unit reads its settings"
	case name == localService && len(localScripts(s.root)) > 0:
		item.kind, item.units = converted, []unitfile.Unit{{Name: localUnit, File: path.Join(initsys.Units, localUnit)}}
	case name == localService, isNative(name, item.owner), name == loopback && !s.loopbackSettings(),
		crontab.Converted(s.root, name):
		item.kind = native
	default:
		s.match(ctx, &item)
	}

	return item
}

// takeGiven gives the service the units of --unit.
func (s *system) takeGiven(item *service, names []string) {
	units, lacking := findUnits(s.root, names)
	if lacking != "" {
		item.why = "--unit names " + lacking + ", which does not exist or is masked"

		return
	}

	item.units = units
	s.settle(item)
}

// match looks for the units of the service by their names. The one that glus wrote for it is written again as the
// script is now, or stays when that cannot be followed any more.
func (s *system) match(ctx context.Context, item *service) {
	candidates := unitNames(s.root, item.name, item.script)
	if item.script == samba {
		candidates = s.sambaUnits(ctx, item.name)
	}

	for _, names := range candidates {
		units, lacking := findUnits(s.root, names)
		if lacking != "" || len(units) == 0 {
			continue
		}

		if strings.HasPrefix(unitfile.Text(s.root, units[0].File), crontab.Written) {
			item.why = unitList(units) + " runs a job of cron: convert its tables again, for another name"

			return
		}

		if program := s.lacksProgram(units); program != "" {
			item.why = unitList(units) + " starts " + program + ", which is missing"

			continue
		}

		if strings.HasPrefix(unitfile.Text(s.root, units[0].File), written) && s.generate(ctx, item) == nil {
			return
		}

		item.units = units
		s.settle(item)

		return
	}

	s.unmatched(ctx, item)
}

// sambaUnits are the units of the daemons that the service called name starts: those of daemon_list, or the one after
// the dot in its name. samba.service is not for the shares: it starts the domain controller, the daemon samba4.
func (s *system) sambaUnits(ctx context.Context, name string) [][]string {
	daemons := strings.TrimPrefix(name, samba+".")

	if name == samba {
		settings, err := openrc.Settings(ctx, s.root, name)
		if err != nil {
			return nil
		}

		daemons = settings.Variables["daemon_list"]
	}

	var units []string

	for daemon := range strings.FieldsSeq(daemons) {
		used := map[string]string{
			"smbd": "smb.service", "nmbd": "nmb.service", "winbind": "winbind.service", "samba4": "samba.service",
		}[daemon]
		if used == "" {
			return nil
		}

		units = append(units, used)
	}

	return [][]string{units}
}

// findUnits are the units called names, or the name of the first one that the system lacks.
func findUnits(root *fsroot.Root, names []string) ([]unitfile.Unit, string) {
	units := make([]unitfile.Unit, 0, len(names))

	for _, name := range names {
		found, exists := unitfile.Find(root, name)
		if !exists {
			return nil, name
		}

		units = append(units, found)
	}

	return units, ""
}

// lacksProgram is the first program that the units start and that is missing: some packages install a unit without the
// script that it runs. A unit in the directory of the administrator is left as it is, since glus would write its own
// in its place.
func (s *system) lacksProgram(units []unitfile.Unit) string {
	for _, used := range units {
		if path.Dir(used.File) == initsys.Units {
			continue
		}

		for _, program := range programs(s.textOf([]unitfile.Unit{used})) {
			_, err := s.root.Stat(program)
			if errors.Is(err, fs.ErrNotExist) {
				return program
			}
		}
	}

	return ""
}

// programs are the paths of the programs that a unit has to start. systemd goes on without one that a dash opens.
func programs(text string) []string {
	lines := execStart.FindAllStringSubmatch(text, -1)
	found := make([]string, 0, len(lines))

	for _, line := range lines {
		program := strings.TrimLeft(line[1], "@:+!|")

		switch {
		// An empty line takes back those before it.
		case line[1] == "":
			found = found[:0]
		case path.IsAbs(program) && !strings.ContainsAny(program, `%$\`):
			found = append(found, program)
		}
	}

	return found
}

// settle tells whether the units of the service need enabling.
func (s *system) settle(item *service) {
	item.kind = onDemand

	for _, found := range item.units {
		install := unitfile.ReadInstall(unitfile.Text(s.root, found.File), "")
		if install.Installs() {
			item.kind = converted
		}
	}
}

// loopbackSettings tells whether netifrc gives lo addresses or routes of its own.
func (s *system) loopbackSettings() bool {
	return loopbackSettings.MatchString(confText(s.root, "net"))
}

// localScripts are the scripts of /etc/local.d that OpenRC runs when the system starts or stops.
func localScripts(root *fsroot.Root) []string {
	entries, err := root.ReadDir(initsys.LocalScripts)
	if err != nil {
		return nil
	}

	var names []string

	for _, entry := range entries {
		info, err := root.Stat(path.Join(initsys.LocalScripts, entry.Name()))
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 &&
			slices.Contains([]string{".start", ".stop"}, path.Ext(entry.Name())) {
			names = append(names, entry.Name())
		}
	}

	return names
}

// confText is the file of /etc/conf.d called name, or empty.
func confText(root *fsroot.Root, name string) string {
	return unitfile.Text(root, path.Join(initsys.Settings, name))
}
