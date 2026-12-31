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
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/unitfile"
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

// localFunction matches the functions that the service local of OpenRC runs after the scripts of /etc/local.d.
var localFunction = regexp.MustCompile(`(?m)^\s*(function\s+)?local_(start|stop)\b`)

// tagLinkDir is the directory of the links that udev makes for a tag of fstab.
func tagLinkDir(tag string) (string, bool) {
	switch tag {
	case "LABEL":
		return "by-label", true
	case "UUID":
		return "by-uuid", true
	case "PARTLABEL":
		return "by-partlabel", true
	case "PARTUUID":
		return "by-partuuid", true
	case "ID":
		return "by-id", true
	default:
		return "", false
	}
}

// profileChange is the change of the profile to its variant for systemd: the link that selects it and its new
// target. It is empty when the profile is one of systemd already.
type profileChange struct {
	from, to, link, target string
}

// profile finds the variant for systemd of the profile, or tells why it cannot be selected.
func (s *system) profile() (profileChange, []migration.Remark) {
	dir, err := config.ProfileDir(s.root)
	if err != nil {
		return profileChange{}, []migration.Remark{{Text: "The profile cannot be read", Items: []string{err.Error()}}}
	}

	name := config.ProfileName(dir)
	if slices.Contains(strings.Split(name, "/"), systemdFlag) {
		return profileChange{}, nil
	}

	if !isDir(s.root, path.Join(dir, systemdFlag)) {
		return profileChange{}, []migration.Remark{
			{
				Text:  "The profile has no variant for systemd: select another one with eselect profile",
				Items: []string{name},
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

	return profileChange{}, []migration.Remark{{
		Text: "make.profile is no link: add the profile of systemd to its parents", Items: []string{dir},
	}}
}

// flags tells the packages to build again with USE=systemd, and those that the configuration keeps without it.
func (s *system) flags() ([]string, []string) {
	var rebuilt, kept []string

	for _, name := range sortedKeys(s.off) {
		where := s.turnedOff(s.off[name], systemdFlag)
		if where == "" || s.turnsOn(name) {
			rebuilt = append(rebuilt, name)
		} else {
			kept = append(kept, name+": "+where)
		}
	}

	return rebuilt, kept
}

// kernel tells what the running kernel lacks for systemd: what it needs, and what it recommends.
func (s *system) kernel() ([]migration.Remark, []migration.Remark) {
	release := kernels.Running(s.root)
	if release == "" || distro.Container(s.root) {
		return nil, nil
	}

	if kernels.CompareVersions(release, oldestKernel) < 0 {
		return []migration.Remark{
			{
				Text:  "The kernel is older than " + oldestKernel + ", the oldest that systemd supports",
				Items: []string{release},
			},
		}, nil
	}

	options := kernelOptions(s.root, release)
	if len(options) == 0 {
		return nil, []migration.Remark{
			{Text: "The configuration of the kernel was not found, and is not checked", Items: []string{release}},
		}
	}

	lacks := func(names ...string) []string {
		return slices.DeleteFunc(names, func(name string) bool { return options[name] })
	}

	return migration.Remarks(migration.Remark{
			Text: "The kernel " + release + " lacks options that systemd needs",
			Items: lacks(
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
		}), migration.Remarks(migration.Remark{
			Text: "The kernel " + release + " lacks options that systemd recommends",
			Items: lacks(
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
		path.Join(kernels.ModulesDir, release, "build/.config"),
		path.Join(kernels.SourcesDir, "linux-"+release, ".config"),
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
// Those with nofail do not stop the start, and neither do those of the network, which remote-fs.target waits for.
func (s *system) mounts() ([]migration.Remark, []migration.Remark) {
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
		if entry.Option("nofail") || entry.Option("_netdev") {
			faults = waiting
		}

		faults[fault] = append(faults[fault], entry.Point+" ("+entry.Source+")")
	}

	return byText(blocking, "systemd would start in the emergency mode"),
		byText(waiting, "systemd would wait for them, and go on")
}

// byText are the remarks of faults, by their text, with what follows from them.
func byText(faults map[string][]string, outcome string) []migration.Remark {
	list := make([]migration.Remark, 0, len(faults))
	for _, text := range sortedKeys(faults) {
		list = append(list, migration.Remark{Text: text + ": " + outcome, Items: faults[text]})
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

	dir, found := tagLinkDir(tag)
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

	record := unitfile.Text(s.root, path.Join(udevRecords, "b"+number))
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

// unseen are the files of /etc/conf.d that hold what a service does and that its unit does not read: that of one
// interface, since netifrc only reads the one that they all share, and the functions of local.
func (s *system) unseen() []string {
	var found []string

	for _, item := range s.items {
		file := path.Join(initsys.Settings, item.name)
		text := unitfile.Text(s.root, file)

		switch {
		case strings.HasPrefix(item.name, netPrefix) && effective.MatchString(text) &&
			strings.HasPrefix(item.serviceUnit(), "net@"):
			found = append(found, file+": move its settings to "+path.Join(initsys.Settings, netifrc))
		case item.name == localService && localFunction.MatchString(text) &&
			(item.kind == native || item.serviceUnit() == localUnit):
			found = append(found, file+": move its functions to scripts of "+initsys.LocalScripts)
		}
	}

	return found
}

// sessions are the files with settings that PAM gives to a daemon with a user when start-stop-daemon starts it.
func (s *system) sessions() []string {
	const limits = "/etc/security/limits.d"

	_, err := s.root.Stat("/etc/pam.d/start-stop-daemon")
	if err != nil {
		return nil
	}

	files := []string{"/etc/environment", "/etc/security/limits.conf", "/etc/security/pam_env.conf"}
	for name := range s.root.Files(limits) {
		files = append(files, path.Join(limits, name))
	}

	return slices.DeleteFunc(files, func(name string) bool {
		return !effective.MatchString(unitfile.Text(s.root, name))
	})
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

			text := unitfile.Text(root, file)
			if openRCCall.MatchString(text) && !strings.Contains(text, "systemctl") {
				found = append(found, file)
			}
		}
	}

	slices.Sort(found)

	return found
}

// textOf is the text of the units with their drop-ins, but for those that glus writes.
func (s *system) textOf(units []unitfile.Unit) string {
	var text []string

	for _, used := range units {
		text = append(text, unitfile.Text(s.root, used.File))
		dir := path.Join(initsys.Units, used.Name+".d")

		for name := range s.root.Files(dir) {
			if name != ownDropIn {
				text = append(text, unitfile.Text(s.root, path.Join(dir, name)))
			}
		}
	}

	return strings.Join(text, "\n")
}

// changed tells whether the file sets something and is not as its package installed it.
func (s *system) changed(file string) bool {
	if !effective.MatchString(unitfile.Text(s.root, file)) {
		return false
	}

	sum, err := pkgdb.MD5(s.root, file)

	return err == nil && sum != s.owners[file].Entry.MD5
}

// ordered are the services whose settings of OpenRC order them in a way that glus cannot give to their units.
func (s *system) ordered() []string {
	var found []string

	for _, item := range s.items {
		if len(item.lost) > 0 {
			found = append(found, item.name+": "+strings.Join(item.lost, " "))
		}
	}

	return found
}

// strays are the services that run though no runlevel starts them and none of those that one starts needs them.
func (s *system) strays() []string {
	var found []string

	for _, item := range s.extra {
		if item.kind == converted && item.daemon == nil {
			found = append(found, item.name+": "+unitList(item.units))
		}
	}

	return found
}

func unitList(units []unitfile.Unit) string {
	names := make([]string, 0, len(units))
	for _, item := range units {
		names = append(names, item.Name)
	}

	return strings.Join(names, ", ")
}
