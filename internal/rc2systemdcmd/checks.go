package rc2systemdcmd

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/config"
)

const (
	// udevRecords holds what udev keeps of each device, a block device by its number after a "b".
	udevRecords = "/run/udev/data"
	// oldestKernel is the oldest one that systemd supports, by its README.
	oldestKernel = "5.10"
	// configLimit bounds how much of the configuration of a kernel is read.
	configLimit = 4 << 20
)

// openRCCall matches a call to OpenRC in a script.
var openRCCall = regexp.MustCompile(`(?m)^[^#\n]*(\brc-service\b|\brc-update\b|\brc-status\b|/etc/init\.d/)`)

// effective matches a line of a file of settings that sets something.
var effective = regexp.MustCompile(`(?m)^\s*[^#\s]`)

// tagLinks are the directories of the links that udev makes for the tags of fstab.
func tagLinks() map[string]string {
	return map[string]string{
		"LABEL": "by-label", "UUID": "by-uuid", "PARTLABEL": "by-partlabel", "PARTUUID": "by-partuuid", "ID": "by-id",
	}
}

// remark is something to tell, with what it is about.
type remark struct {
	text  string
	items []string
}

// remarks are the remarks of list that are about something.
func remarks(list ...remark) []remark {
	return slices.DeleteFunc(list, func(item remark) bool { return len(item.items) == 0 })
}

// profileChange is the change of the profile to its variant for systemd: the link that selects it and its new
// target. It is empty when the profile is one of systemd already.
type profileChange struct {
	from, to, link, target string
}

// profile finds the variant for systemd of the profile, or tells why it cannot be selected.
func (s *system) profile() (profileChange, []remark) {
	dir, err := config.ProfileDir(s.root)
	if err != nil {
		return profileChange{}, []remark{{text: "The profile cannot be read", items: []string{err.Error()}}}
	}

	name := config.ProfileName(dir)
	if slices.Contains(strings.Split(name, "/"), systemdFlag) {
		return profileChange{}, nil
	}

	if !isDir(s.root, path.Join(dir, systemdFlag)) {
		return profileChange{}, []remark{
			{
				text:  "The profile has no variant for systemd: select another one with eselect profile",
				items: []string{name},
			},
		}
	}

	for _, selector := range config.ProfileLinks() {
		target, err := s.root.Readlink(selector)
		if err == nil {
			return profileChange{
				from: name, to: path.Join(name, systemdFlag), link: selector, target: path.Join(target, systemdFlag),
			}, nil
		}
	}

	return profileChange{}, []remark{{
		text: "make.profile is no link: add the profile of systemd to its parents", items: []string{dir},
	}}
}

// flags tells the packages to build again with USE=systemd, and those that the configuration keeps without it.
func (s *system) flags() ([]string, []string) {
	var rebuilt, kept []string

	for _, name := range sortedKeys(s.off) {
		where := s.turnedOff(s.off[name], systemdFlag)
		if where == "" {
			rebuilt = append(rebuilt, name)
		} else {
			kept = append(kept, name+": "+where)
		}
	}

	return rebuilt, kept
}

// kernel tells what the running kernel lacks for systemd: what it needs, and what it recommends.
func (s *system) kernel() ([]remark, []remark) {
	release := kernels.Running(s.root)
	if release == "" || distro.Container(s.root) {
		return nil, nil
	}

	if kernels.CompareVersions(release, oldestKernel) < 0 {
		return []remark{
			{
				text:  "The kernel is older than " + oldestKernel + ", the oldest that systemd supports",
				items: []string{release},
			},
		}, nil
	}

	options := kernelOptions(s.root, release)
	if len(options) == 0 {
		return nil, []remark{
			{text: "The configuration of the kernel was not found, and is not checked", items: []string{release}},
		}
	}

	lacks := func(names ...string) []string {
		return slices.DeleteFunc(names, func(name string) bool { return options[name] })
	}

	return remarks(remark{
			text: "The kernel " + release + " lacks options that systemd needs",
			items: lacks(
				"CGROUPS",
				"DEVTMPFS",
				"EPOLL",
				"FHANDLE",
				"INOTIFY_USER",
				"NET",
				"NET_NS",
				"PROC_FS",
				"SIGNALFD",
				"SYSFS",
				"TIMERFD",
				"UNIX",
			),
		}), remarks(remark{
			text: "The kernel " + release + " lacks options that systemd recommends",
			items: lacks(
				"AUTOFS_FS",
				"BLK_DEV_BSG",
				"CGROUP_BPF",
				"FANOTIFY",
				"IPV6",
				"KCMP",
				"SECCOMP",
				"SECCOMP_FILTER",
				"TMPFS_POSIX_ACL",
				"TMPFS_XATTR",
				"USER_NS",
			),
		})
}

// kernelOptions are the options built in the kernel called release or as its modules, by the first of its
// configurations that can be read.
func kernelOptions(root *fsroot.Root, release string) map[string]bool {
	for _, name := range []string{
		"/proc/config.gz", path.Join(kernels.BootDir, "config-"+release),
		path.Join("/lib/modules", release, "build/.config"), path.Join("/usr/src/linux-"+release, ".config"),
	} {
		content, err := root.ReadFileLimit(name, configLimit)
		if err == nil && path.Ext(name) == ".gz" {
			content, err = uncompressed(content)
		}

		if err != nil {
			continue
		}

		options := map[string]bool{}

		for line := range strings.Lines(string(content)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")

			option, found := strings.CutPrefix(key, "CONFIG_")
			if found && (value == "y" || value == "m") {
				options[option] = true
			}
		}

		return options
	}

	return nil
}

func uncompressed(content []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("read the configuration of the kernel: %w", err)
	}

	text, err := io.ReadAll(io.LimitReader(reader, configLimit))
	if err != nil {
		return nil, fmt.Errorf("read the configuration of the kernel: %w", err)
	}

	return text, nil
}

// mounts tells the file systems that fstab mounts when the system starts and whose devices systemd would wait for
// in vain: it would then start in the emergency mode, without the network. OpenRC only tells that they failed.
// Those with nofail do not stop the start.
func (s *system) mounts() ([]remark, []remark) {
	var (
		blocking = map[string][]string{}
		waiting  = map[string][]string{}
	)

	for _, entry := range lostfiles.Fstab(s.root) {
		device := deviceOf(entry.Source)
		if entry.OnDemand || entry.Point == "/" || device == "" {
			continue
		}

		fault := s.deviceFault(device)
		if fault == "" {
			continue
		}

		faults := blocking
		if entry.Option("nofail") {
			faults = waiting
		}

		faults[fault] = append(faults[fault], entry.Point+" ("+entry.Source+")")
	}

	return byText(blocking, "systemd would start in the emergency mode"),
		byText(waiting, "systemd would wait for them, and go on")
}

// byText are the remarks of faults, by their text, with what follows from them.
func byText(faults map[string][]string, outcome string) []remark {
	list := make([]remark, 0, len(faults))
	for _, text := range sortedKeys(faults) {
		list = append(list, remark{text: text + ": " + outcome, items: faults[text]})
	}

	return list
}

// deviceOf is the path of the device that source, the first field of fstab, names by itself or by a tag, or empty
// for another source, such as a share, and for a tag that udev would write otherwise.
func deviceOf(source string) string {
	if strings.HasPrefix(source, "/dev/") {
		return source
	}

	tag, value, _ := strings.Cut(source, "=")
	value = strings.Trim(value, `"`)

	dir, found := tagLinks()[tag]
	if !found || value == "" || strings.ContainsAny(value, `\/ `) {
		return ""
	}

	return path.Join("/dev/disk", dir, value)
}

// deviceFault tells why systemd would not see the device, or is empty when it would. systemd learns of the devices
// from udev alone: one that the initramfs made without udev, as an activated logical volume, has its link in /dev
// and no record that tells it is ready.
func (s *system) deviceFault(device string) string {
	number, exists := s.opts.device(s.root, device)
	if !exists {
		return "The devices of these file systems are not there"
	}

	if !isDir(s.root, udevRecords) {
		return ""
	}

	record := unitText(s.root, path.Join(udevRecords, "b"+number))
	lines := strings.Split(record, "\n")

	switch {
	case slices.Contains(lines, "E:SYSTEMD_READY=0"):
		return "These devices are not ready (SYSTEMD_READY=0) in " + udevRecords +
			". Check whether the initramfs activates LVM without udev"
	case record == "":
		return "udev knows nothing of the devices of these file systems"
	// udev records the links, not the name that the kernel gives, as /dev/sda1.
	case path.Dir(device) != "/dev" &&
		!slices.Contains(lines, "S:"+strings.TrimPrefix(device, "/dev/")):
		return "udev does not record the links that fstab names for the devices of these file systems"
	default:
		return ""
	}
}

// callers are the scripts of cron, logrotate and other programs that call OpenRC and not systemctl.
func callers(root *fsroot.Root) []string {
	var found []string

	for _, dir := range []string{
		"/etc/NetworkManager/dispatcher.d", "/etc/acpi", "/etc/cron.d", "/etc/cron.daily", "/etc/cron.hourly",
		"/etc/cron.monthly", "/etc/cron.weekly", "/etc/letsencrypt/renewal-hooks", initsys.LocalScripts, "/etc/logrotate.d",
		"/etc/monit.d", "/etc/openvpn", "/etc/ppp", "/var/spool/cron", "/var/spool/fcron",
	} {
		for name := range root.Files(dir) {
			file := path.Join(dir, name)

			text := unitText(root, file)
			if openRCCall.MatchString(text) && !strings.Contains(text, "systemctl") {
				found = append(found, file)
			}
		}
	}

	slices.Sort(found)

	return found
}

// ignored are the files of /etc/conf.d that the units of the services do not read and that hold settings of the
// host: they are not as their package installed them, or no package did.
func (s *system) ignored() []string {
	var found []string

	for _, item := range s.items {
		if len(item.units) == 0 || strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		text := s.textOf(item.units)

		names := []string{item.name, item.script}
		for _, name := range slices.Compact(names) {
			file := path.Join(initsys.Settings, name)
			if s.changed(file) && !strings.Contains(text, file) {
				found = append(found, file+", by "+unitList(item.units))
			}
		}
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// textOf is the text of the units with their drop-ins.
func (s *system) textOf(units []unit) string {
	var text []string

	for _, used := range units {
		text = append(text, unitText(s.root, used.file))
		dir := path.Join(initsys.Units, used.name+".d")

		for name := range s.root.Files(dir) {
			text = append(text, unitText(s.root, path.Join(dir, name)))
		}
	}

	return strings.Join(text, "\n")
}

// changed tells whether the file sets something and is not as its package installed it.
func (s *system) changed(file string) bool {
	if !effective.MatchString(unitText(s.root, file)) {
		return false
	}

	sum, err := pkgdb.MD5(s.root, file)

	return err == nil && sum != s.owners[file].Entry.MD5
}

// ordered are the services whose settings of OpenRC order them among others, which their units do not know.
func (s *system) ordered() []string {
	var found []string

	for _, item := range s.items {
		if item.kind == native || strings.HasPrefix(item.name, netPrefix) {
			continue
		}

		for _, match := range order.FindAllStringSubmatch(confText(s.root, item.name), -1) {
			if match[1] == "" {
				found = append(found, item.name+": rc_"+match[2])
			}
		}
	}

	return found
}

// strays are the services that run though no runlevel starts them and none of those that one starts needs them.
func (s *system) strays() []string {
	var found []string

	for _, name := range running(s.root) {
		if s.starts(name) {
			continue
		}

		item := s.resolve(name, "")
		if item.kind == converted {
			found = append(found, name+": "+unitList(item.units))
		}
	}

	return found
}

func unitList(units []unit) string {
	names := make([]string, 0, len(units))
	for _, item := range units {
		names = append(names, item.name)
	}

	return strings.Join(names, ", ")
}
