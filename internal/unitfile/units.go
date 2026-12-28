// Package unitfile finds the units of systemd in a tree, tells the links that enable them and quotes their values.
package unitfile

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/lostfiles"
)

const (
	// ServiceSuffix ends the name of a service.
	ServiceSuffix = ".service"
	// TimerSuffix ends the name of a timer.
	TimerSuffix = ".timer"
	// WantsSuffix ends the name of the directory with the links of the units that another one wants.
	WantsSuffix = ".wants"
	// Masked is what the link of a unit that must not start leads to.
	Masked = "/dev/null"
	// Limit bounds how much of a unit is read.
	Limit = 1 << 20
)

// Name matches the name of a unit that can be enabled, or an instance of a template.
var Name = regexp.MustCompile(`^[\w:.\\-]+(@[\w:.\\-]+)?\.(service|socket|target|path|timer|mount)$`)

// Unit is a unit to enable: its name, with its instance, and its file, which is that of its template for an
// instance without a file of its own.
type Unit struct {
	Name, File string
}

// Link is a symbolic link to make.
type Link struct {
	Name, Target string
}

// TemplateOf is the template of the instance name, such as net@.service for net@eth0.service, and the instance, or
// empty when name is no instance.
func TemplateOf(name string) (string, string) {
	prefix, rest, found := strings.Cut(name, "@")
	suffix := path.Ext(rest)
	instance := strings.TrimSuffix(rest, suffix)

	if !found || instance == "" {
		return "", ""
	}

	return prefix + "@" + suffix, instance
}

// Find is the unit called name in the directories of systemd, an instance by its own file or else by its
// template. A unit that is a link to another one is the other, since systemctl does not enable an alias. A masked
// unit is none.
func Find(root *fsroot.Root, name string) (Unit, bool) {
	file, target := File(root, name)
	if file != "" {
		if target == Masked {
			return Unit{Name: "", File: ""}, false
		}

		resolved, err := root.Realpath(file)
		// A link that leaves the directories of units is the unit itself, kept somewhere else.
		if err == nil && target != "" && path.Ext(resolved) == path.Ext(name) &&
			!strings.Contains(path.Base(resolved), "@") && slices.Contains(lostfiles.UnitDirs(), path.Dir(resolved)) {
			return Unit{Name: path.Base(resolved), File: resolved}, true
		}

		return Unit{Name: name, File: file}, true
	}

	template, _ := TemplateOf(name)
	if template == "" {
		return Unit{Name: "", File: ""}, false
	}

	file, target = File(root, template)
	if file == "" || target == Masked {
		return Unit{Name: "", File: ""}, false
	}

	return Unit{Name: name, File: file}, true
}

// File is the first file called name in the directories of systemd, and its target if it is a link. A link that
// leads nowhere counts only when it masks the unit.
func File(root *fsroot.Root, name string) (string, string) {
	for _, dir := range lostfiles.UnitDirs() {
		file := path.Join(dir, name)

		target, err := root.Readlink(file)
		if err != nil {
			target = ""
		}

		_, err = root.Stat(file)
		if err == nil || target == Masked {
			return file, target
		}
	}

	return "", ""
}

// starters are the settings of [Install] that name the units whose start starts a unit, with the suffix of the
// directories that hold the links of each.
func starters() []struct{ setting, suffix string } {
	return []struct{ setting, suffix string }{
		{setting: "WantedBy", suffix: WantsSuffix},
		{setting: "RequiredBy", suffix: ".requires"},
		{setting: "UpheldBy", suffix: ".upholds"},
	}
}

// installed are the names that a setting of the [Install] section of the unit gives.
func (s Settings) installed(setting, instance string) []string {
	return strings.Fields(strings.ReplaceAll(strings.Join(s["Install."+setting], " "), "%i", instance))
}

// Installs tells whether enabling the unit does something. Another unit, udev or D-Bus starts one that does not.
func (s Settings) Installs() bool {
	names := slices.Concat(s.installed("Alias", ""), s.installed("Also", ""))
	for _, starter := range starters() {
		names = append(names, s.installed(starter.setting, "")...)
	}

	return len(names) > 0
}

// Text is the text of the unit file, or empty.
func Text(root *fsroot.Root, file string) string {
	content, err := root.ReadFileLimit(file, Limit)
	if err != nil {
		return ""
	}

	return string(content)
}

// Enabling are the links that enable the unit, as systemctl enable makes them, with those of the units that its
// Also= names. seen are the units already enabled.
func Enabling(root *fsroot.Root, item Unit, seen map[string]bool) []Link {
	if seen[item.Name] {
		return nil
	}

	seen[item.Name] = true
	_, instance := TemplateOf(item.Name)
	settings := ReadSettings(root, item)

	var links []Link

	for _, starter := range starters() {
		for _, name := range settings.installed(starter.setting, instance) {
			links = append(links, Link{
				Name: path.Join(initsys.Units, name+starter.suffix, item.Name), Target: item.File,
			})
		}
	}

	for _, name := range settings.installed("Alias", instance) {
		if instance != "" {
			name = strings.Replace(name, "@.", "@"+instance+".", 1)
		}

		links = append(links, Link{Name: path.Join(initsys.Units, name), Target: item.File})
	}

	for _, name := range settings.installed("Also", instance) {
		other, found := Find(root, name)
		if found {
			links = append(links, Enabling(root, other, seen)...)
		}
	}

	return links
}

// Missing are the links of links that the system lacks.
func Missing(root *fsroot.Root, links []Link) []Link {
	return slices.DeleteFunc(slices.Clone(links), func(item Link) bool {
		_, err := root.Lstat(item.Name)

		return err == nil
	})
}

// Links are the links of dir, a directory of units, that start the unit called name, by this name or another of its.
func Links(root *fsroot.Root, dir, name string) []string {
	return slices.DeleteFunc(starting(root, dir), func(link string) bool {
		unit, found := Find(root, path.Base(link))

		return path.Base(link) != name && (!found || unit.Name != name)
	})
}

// Enabled are the units that the links of /etc/systemd/system start, sorted.
func Enabled(root *fsroot.Root) []string {
	links := starting(root, initsys.Units)
	names := make([]string, 0, len(links))

	for _, link := range links {
		names = append(names, path.Base(link))
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// starting are the links of dir, a directory of units, that start units.
func starting(root *fsroot.Root, dir string) []string {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var links []string

	for _, entry := range entries {
		if !initsys.StartsUnits(entry.Name()) {
			continue
		}

		started, err := root.ReadDir(path.Join(dir, entry.Name()))
		if err != nil {
			continue
		}

		for _, item := range started {
			link := path.Join(dir, entry.Name(), item.Name())

			if !hidden(root, link) {
				links = append(links, link)
			}
		}
	}

	return links
}

// hidden tells whether link starts nothing, as /etc has one of its name that leads to /dev/null.
func hidden(root *fsroot.Root, link string) bool {
	target, err := root.Readlink(path.Join(initsys.Units, path.Base(path.Dir(link)), path.Base(link)))

	return err == nil && target == Masked
}

// Escaped is name as systemd writes it in the name of a unit: a "/" becomes "-", so a "-" becomes \x2d.
func Escaped(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "-", `\x2d`), "/", "-")
}
