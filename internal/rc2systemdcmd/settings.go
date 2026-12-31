package rc2systemdcmd

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const (
	adjtime    = "/etc/adjtime"
	sysctlConf = "/etc/sysctl.conf"
	machineID  = "/etc/machine-id"
	// rcConf holds the settings of OpenRC itself, with the files *.conf of the directory called as it with .d.
	rcConf  = "/etc/rc.conf"
	netifrc = "net"
	// sysvUtils is the flag that puts the init of systemd in place of that of sysvinit.
	sysvUtils = "sysv-utils"
	// ownUse is the file of package.use that glus writes, which comes after the others.
	ownUse = "zz-glus-rc2systemd"
	// adjtimeLines are the lines of adjtime: the drift, the last adjustment, and UTC or LOCAL.
	adjtimeLines = 3
	written      = "# Written by glus rc2systemd"
)

// localUnitText is the unit that runs the scripts of /etc/local.d as OpenRC does: every one, whatever the others
// return, when the system has started and when it stops.
const localUnitText = written + `, to run the scripts of /etc/local.d as the service local of OpenRC does.
[Unit]
Description=Scripts of /etc/local.d
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'for script in /etc/local.d/*.start; do [ -x "$$script" ] && "$$script"; done; true'
ExecStop=/bin/sh -c 'for script in /etc/local.d/*.stop; do [ -x "$$script" ] && "$$script"; done; true'

[Install]
WantedBy=multi-user.target
`

// notifies matches the units whose daemon tells systemd when it is ready.
var notifies = regexp.MustCompile(`(?m)^\s*Type\s*=\s*notify`)

// notWord matches what a name cannot hold in a variable of the shell, which OpenRC writes as "_".
var notWord = regexp.MustCompile(`\W`)

// order matches a setting of OpenRC that orders a service among others, in rc.conf or in /etc/conf.d, where it may
// name the service.
var order = regexp.MustCompile(`(?m)^\s*rc_(?:(\w+)_)?(need|want|use|after|before|provide)=["']?([^"'\n#]*)`)

// setting is a file, or a link when it has a target, that systemd reads in place of a setting of OpenRC.
type setting struct {
	name, content, target string
	// from tells where its content comes from.
	from string
	// like is the file whose mode, owner and group it gets, or empty.
	like string
}

// ordering is a setting that orders a service among others: need, use and the like, and the services that it names.
type ordering struct {
	key, names string
}

// ordering are the settings that order the service called name, in the order in which OpenRC reads their files:
// that of /etc/conf.d that the services with its prefix share, its own, and rc.conf, whose settings also apply to
// every service unless they name one.
func (s *system) ordering(name string) []ordering {
	files := append(settingsFiles(name), rcConf)

	for more := range s.root.Files(rcConf + ".d") {
		if path.Ext(more) == ".conf" {
			files = append(files, path.Join(rcConf+".d", more))
		}
	}

	var list []ordering

	own := notWord.ReplaceAllString(name, "_")

	for _, file := range files {
		for _, match := range order.FindAllStringSubmatch(unitfile.Text(s.root, file), -1) {
			if match[1] == "" || match[1] == own {
				list = append(list, ordering{key: match[2], names: match[3]})
			}
		}
	}

	return list
}

// starts tells whether a runlevel starts the service called name.
func (s *system) starts(name string) bool {
	return slices.ContainsFunc(s.items, func(item service) bool { return item.name == name })
}

// settings are the files that the system lacks to keep under systemd what it sets for OpenRC, and the problems of
// the files that could not be read.
func (s *system) settings() ([]setting, []string) {
	var (
		list     []setting
		problems []string
	)

	for _, convert := range []func() ([]setting, error){
		s.hostname, s.console, s.clock, s.modules, s.sysctl, s.identity, s.local, s.interfaces, s.generated, s.carried,
		s.useFlags,
	} {
		found, err := convert()
		if err != nil {
			problems = append(problems, err.Error())
		}

		list = append(list, found...)
	}

	return list, problems
}

// unwritten are the files of list that the system does not have as they are.
func (s *system) unwritten(list []setting) []setting {
	return slices.DeleteFunc(list, func(item setting) bool { return unitfile.Text(s.root, item.name) == item.content })
}

// conf are the settings of the file of /etc/conf.d called name.
func (s *system) conf(name string) (map[string]string, error) {
	return config.ReadVars(s.root, path.Join(initsys.Settings, name), nil)
}

// lacks tells whether the file name is missing or empty.
func (s *system) lacks(name string) bool {
	return strings.TrimSpace(unitfile.Text(s.root, name)) == ""
}

func (s *system) hostname() ([]setting, error) {
	const file = "/etc/hostname"

	vars, err := s.conf("hostname")
	if err != nil || vars["hostname"] == "" || !s.lacks(file) {
		return nil, err
	}

	return []setting{
		{
			name:    file,
			content: vars["hostname"] + "\n",
			target:  "",
			from:    path.Join(initsys.Settings, "hostname"),
			like:    "",
		},
	}, nil
}

// console gives the keyboard and the font of the console.
func (s *system) console() ([]setting, error) {
	const (
		file  = "/etc/vconsole.conf"
		keys  = "keymaps"
		fonts = "consolefont"
	)

	if !s.lacks(file) {
		return nil, nil
	}

	var (
		content, from []string
		cachedName    string
		cachedVars    map[string]string
	)

	for _, source := range []struct{ service, variable, key string }{
		{service: keys, variable: "keymap", key: "KEYMAP"},
		{service: fonts, variable: "consolefont", key: "FONT"},
		{service: fonts, variable: "consoletranslation", key: "FONT_MAP"},
		{service: fonts, variable: "unicodemap", key: "FONT_UNIMAP"},
	} {
		if source.service != cachedName {
			vars, err := s.conf(source.service)
			if err != nil {
				return nil, err
			}

			cachedName, cachedVars = source.service, vars
		}

		// keymap may name more tables to load over the first, as "es euro2"; KEYMAP takes one.
		words := strings.Fields(cachedVars[source.variable])
		if len(words) == 0 || !s.starts(source.service) {
			continue
		}

		content = append(content, source.key+"="+words[0]+"\n")
		from = append(from, path.Join(initsys.Settings, source.service))
	}

	if len(content) == 0 {
		return nil, nil
	}

	return []setting{
		{
			name:    file,
			content: strings.Join(content, ""),
			target:  "",
			from:    strings.Join(slices.Compact(from), " and "),
			like:    "",
		},
	}, nil
}

// clock tells systemd, on the third line of adjtime, whether the clock of the hardware keeps the local time.
func (s *system) clock() ([]setting, error) {
	const service = "hwclock"

	vars, err := s.conf(service)
	if err != nil || !s.starts(service) {
		return nil, err
	}

	wanted, current := "UTC", "UTC"
	// OpenRC takes the clock for the local time unless this is UTC, in capitals. CLOCK is its old name.
	if cmp.Or(vars["clock"], vars["CLOCK"], wanted) != wanted {
		wanted = "LOCAL"
	}

	lines := strings.Split(unitfile.Text(s.root, adjtime), "\n")
	if len(lines) < adjtimeLines {
		lines = []string{"0.0 0 0.0", "0", ""}
	}

	if last := strings.TrimSpace(lines[adjtimeLines-1]); last != "" {
		current = last
	}

	if wanted == current {
		return nil, nil
	}

	return []setting{{
		name: adjtime, content: strings.Join(append(lines[:adjtimeLines-1:adjtimeLines-1], wanted), "\n") + "\n",
		target: "", from: path.Join(initsys.Settings, service) + ", which keeps the clock in " + wanted, like: "",
	}}, nil
}

// modules gives the modules to load, and their options.
func (s *system) modules() ([]setting, error) {
	const (
		service = "modules"
		prefix  = "module_"
		suffix  = "_args"
	)

	vars, err := s.conf(service)
	if err != nil || !s.starts(service) {
		return nil, err
	}

	var list []setting

	from := path.Join(initsys.Settings, service)
	release := kernels.Running(s.root)

	if names := strings.Fields(versioned(vars, service, release)); len(names) > 0 {
		list = append(list, setting{
			name:    "/etc/modules-load.d/openrc.conf",
			content: strings.Join(names, "\n") + "\n",
			target:  "",
			from:    from,
			like:    "",
		})
	}

	var options []string

	for _, key := range sortedKeys(vars) {
		// After the suffix comes the version of the kernel, if any.
		module, _, hasArgs := strings.Cut(key, suffix)

		module, found := strings.CutPrefix(module, prefix)
		if !hasArgs || !found {
			continue
		}

		if args := versioned(vars, prefix+module+suffix, release); args != "" {
			options = append(options, "options "+module+" "+args+"\n")
		}
	}

	// The variables of the versions of a module follow each other, and all give the same line.
	options = slices.Compact(options)

	if len(options) > 0 {
		list = append(list, setting{
			name: "/etc/modprobe.d/openrc.conf", content: strings.Join(options, ""), target: "", from: from, like: "",
		})
	}

	return slices.DeleteFunc(list, func(item setting) bool { return !s.lacks(item.name) }), nil
}

// versioned is the value that the service modules of OpenRC takes from vars for the variable name with the kernel
// release, as 6.12.9-gentoo: that of name_6_12_9_gentoo, name_6_12_9, name_6_12 or name_6, the first that has one,
// or else that of name.
func versioned(vars map[string]string, name, release string) string {
	valueOf := func(version string) string { return vars[name+"_"+notWord.ReplaceAllString(version, "_")] }

	value := valueOf(release)
	version, _, _ := strings.Cut(release, "-")

	for found := true; found && value == ""; version, _, found = strings.CutLast(version, ".") {
		value = valueOf(version)
	}

	return cmp.Or(value, vars[name])
}

// sysctl links sysctl.conf, which systemd does not read, from a directory that it reads.
func (s *system) sysctl() ([]setting, error) {
	if s.lacks(sysctlConf) {
		return nil, nil
	}

	confTarget, err := s.root.Realpath(sysctlConf)
	if err != nil {
		confTarget = sysctlConf
	}

	link := "/etc/sysctl.d/99-sysctl.conf"
	leads := func(name string) bool {
		target, realErr := s.root.Realpath(name)

		return realErr == nil && target == confTarget
	}

	_, err = s.root.Lstat(link)

	switch {
	// One of the user takes the place of that of the package of systemd, which has the same name.
	case err == nil && !leads(link):
		link = "/etc/sysctl.d/99-zz-openrc.conf"
	case err != nil && leads("/usr/lib/sysctl.d/99-sysctl.conf"):
		return nil, nil
	}

	if leads(link) {
		return nil, nil
	}

	return []setting{
		{
			name:    link,
			content: "",
			target:  "../sysctl.conf",
			from:    "systemd does not read it",
			like:    "",
		},
	}, nil
}

// identity gives the system an identifier: without one, systemd takes the start for the first of a new system,
// enables the units of its presets and asks for the settings on the console.
func (s *system) identity() ([]setting, error) {
	current := strings.TrimSpace(unitfile.Text(s.root, machineID))
	if current != "" && current != "uninitialized" {
		return nil, nil
	}

	return []setting{{
		name: machineID, content: strings.ReplaceAll(uuid.NewV4().String(), "-", "") + "\n", target: "",
		from: "a new one: without it, systemd would set the system up as a new one", like: "",
	}}, nil
}

func (s *system) local() ([]setting, error) {
	file := path.Join(initsys.Units, localUnit)
	if !s.starts(localService) || len(localScripts(s.root)) == 0 || unitfile.Text(s.root, file) == localUnitText {
		return nil, nil
	}

	return []setting{
		{name: file, content: localUnitText, target: "", from: "runs the scripts of " + initsys.LocalScripts, like: ""},
	}, nil
}

// useFlags are the lines of package.use that the conversion needs, after those of the user, so that they win: one
// that keeps the init of sysvinit, and one for each package that a service needs built with USE=systemd.
func (s *system) useFlags() ([]setting, error) {
	lines := s.keepInit()

	for _, name := range sortedKeys(s.off) {
		if s.turnsOn(name) {
			lines = append(lines, name+" "+systemdFlag+"\n")
		}
	}

	if len(lines) == 0 {
		return nil, nil
	}

	file, before := packageUse, ""
	if isDir(s.root, packageUse) {
		file = path.Join(packageUse, ownUse)
		before = written + ": what systemd needs, and sysvinit until the kernel gets init=" + systemdProgram + ".\n"
	}

	// The file is written again whole: what cannot be read would be lost.
	current, err := s.root.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the USE flags: %w", err)
	}

	content := cmp.Or(string(current), before)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	// A later file may undo a line that is there already.
	lines = slices.DeleteFunc(lines, func(line string) bool {
		return file != packageUse && strings.Contains("\n"+content, "\n"+line)
	})
	if len(lines) == 0 || strings.HasSuffix(content, strings.Join(lines, "")) {
		return nil, nil
	}

	return []setting{{
		name: file, content: content + strings.Join(lines, ""), target: "", like: "",
		from: "what systemd needs, and the init of sysvinit, which starts OpenRC",
	}}, nil
}

// keepInit is the line that keeps the init of sysvinit in /sbin while systemd has not started the system, or none:
// the profiles of systemd put that of systemd there, and with it neither OpenRC would start the system again nor
// reboot would work.
func (s *system) keepInit() []string {
	installed := vdb.ByCP(s.packages)[systemdPackage]
	if len(installed) == 0 {
		// The first conversion installs it: the lines of package.use for its newest version are those that count.
		category, name, _ := strings.Cut(systemdPackage, "/")
		newest := atom.CPV{Category: category, Name: name, Version: "9999", Revision: ""}
		installed = []vdb.Package{{CPV: newest, Slot: atom.Slot{Main: "0", Sub: ""}, Repo: ""}}
	}

	for _, pkg := range installed {
		if s.turnedOff(pkg, sysvUtils) != "" ||
			slices.Contains(s.database.Flags(pkg), vdb.Flag{Name: sysvUtils, Enabled: true}) {
			return nil
		}
	}

	return []string{systemdPackage + " -" + sysvUtils + "\n"}
}

// turnsOn tells whether glus builds the package called name with USE=systemd although the configuration turns it
// off: a service has its unit from it, or a unit that waits until its daemon tells that it is ready, which only a
// daemon built with the flag does.
func (s *system) turnsOn(name string) bool {
	if s.turnedOff(s.off[name], systemdFlag) == "" {
		return false
	}

	units := s.unitsOf(name)

	return slices.ContainsFunc(s.items, func(item service) bool {
		return item.kind == awaited && item.provider == name ||
			slices.ContainsFunc(item.units, func(used unitfile.Unit) bool {
				return slices.Contains(units, path.Base(used.File)) &&
					notifies.MatchString(unitfile.Text(s.root, used.File))
			})
	})
}

// interfaces order the units of netifrc, whose template tells nothing of the network, of the device or of the
// other interfaces: without it, a server that binds to an address may start before the address is there.
func (s *system) interfaces() ([]setting, error) {
	var list []setting

	for _, item := range s.items {
		name, found := strings.CutPrefix(item.name, netPrefix)
		if !found || item.kind != converted || len(item.units) != 1 {
			continue
		}

		list = append(list, setting{
			name:    path.Join(initsys.Units, item.units[0].Name+".d", ownDropIn),
			content: s.interfaceOrder(name), target: "", from: "orders the interface " + name, like: "",
		})
	}

	return s.unwritten(list), nil
}

// interfaceOrder is the drop-in of the unit of the interface called name.
func (s *system) interfaceOrder(name string) string {
	lines := append([]string{
		written + ", from " + path.Join(initsys.Settings, netifrc) + ".",
		"[Unit]",
		"After=network-pre.target",
	}, s.interfacesBelow(name)...)
	network := []string{"Wants=network.target", "Before=network.target network-online.target"}

	for _, match := range s.ordering(netPrefix + name) {
		if match.key == provideKey && strings.Contains(match.names, "!net") {
			network = nil

			continue
		}

		for word := range strings.FieldsSeq(match.names) {
			for _, line := range s.orderLines(match.key, word) {
				if !slices.Contains(lines, line) {
					lines = append(lines, line)
				}
			}
		}
	}

	return strings.Join(slices.Concat(lines, network), "\n") + "\n"
}

// interfacesBelow order the interface called name after its devices and after the interfaces that OpenRC starts before
// it. The settings may tell them by a function too, as depend_br0, which only OpenRC follows.
func (s *system) interfacesBelow(name string) []string {
	var lines []string

	for _, below := range s.devices(name) {
		device := "sys-subsystem-net-devices-" + unitfile.Escaped(below) + ".device"
		lines = append(lines, "Wants="+device, "After="+device)
	}

	for _, key := range []string{needKey, wantKey, useKey, afterKey} {
		for _, other := range s.tree.related[netPrefix+name][key] {
			if strings.HasPrefix(other, netPrefix) {
				lines = append(lines, s.orderLines(key, other)...)
			}
		}
	}

	return lines
}

// devices are those that the interface called name needs: its own, or those of the interfaces below a bridge, a bond
// or a VLAN. OpenRC starts the network once udev has found them all.
func (s *system) devices(name string) []string {
	const below = "lower_"

	dir := path.Join("/sys/class/net", name)

	_, err := s.root.Lstat(path.Join(dir, "device"))
	if err == nil {
		return []string{name}
	}

	entries, err := s.root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var found []string

	for _, entry := range entries {
		if lower, isBelow := strings.CutPrefix(entry.Name(), below); isBelow {
			found = append(found, s.devices(lower)...)
		}
	}

	return found
}
