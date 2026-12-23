package rc2systemdcmd

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
)

const (
	serviceSuffix = ".service"
	// systemUnits is where the links that enable the units go, with the units and the drop-ins of the host.
	systemUnits = "/etc/systemd/system"
	// masked is what the link of a unit that must not start leads to.
	masked    = "/dev/null"
	multiUser = "multi-user.target"
	// unitLimit bounds how much of a unit is read.
	unitLimit = 1 << 20
)

// unitName matches the name of a unit that can be enabled, or an instance of a template.
var unitName = regexp.MustCompile(`^[\w:.\\-]+(@[\w:.\\-]+)?\.(service|socket|target|path|timer|mount)$`)

// unit is a unit to enable: its name, with its instance, and its file, which is that of its template for an
// instance without a file of its own.
type unit struct {
	name, file string
}

// link is a symbolic link to make.
type link struct {
	name, target string
}

// templateOf is the template of the instance name, such as net@.service for net@eth0.service, and the instance, or
// empty when name is no instance.
func templateOf(name string) (string, string) {
	prefix, rest, found := strings.Cut(name, "@")
	suffix := path.Ext(rest)
	instance := strings.TrimSuffix(rest, suffix)

	if !found || instance == "" {
		return "", ""
	}

	return prefix + "@" + suffix, instance
}

// findUnit is the unit called name in the directories of systemd, an instance by its own file or else by its
// template. A unit that is a link to another one is the other, since systemctl does not enable an alias. A masked
// unit is none.
func findUnit(root *fsroot.Root, name string) (unit, bool) {
	file, target := unitFile(root, name)
	if file != "" {
		if target == masked {
			return unit{name: "", file: ""}, false
		}

		resolved, err := root.Realpath(file)
		if err == nil && target != "" && path.Ext(resolved) == path.Ext(name) &&
			!strings.Contains(path.Base(resolved), "@") {
			return unit{name: path.Base(resolved), file: resolved}, true
		}

		return unit{name: name, file: file}, true
	}

	template, _ := templateOf(name)
	if template == "" {
		return unit{name: "", file: ""}, false
	}

	file, target = unitFile(root, template)
	if file == "" || target == masked {
		return unit{name: "", file: ""}, false
	}

	return unit{name: name, file: file}, true
}

// unitFile is the first file called name in the directories of systemd, and its target if it is a link. A link that
// leads nowhere counts only when it masks the unit.
func unitFile(root *fsroot.Root, name string) (string, string) {
	for _, dir := range lostfiles.UnitDirs() {
		file := path.Join(dir, name)

		target, err := root.Readlink(file)
		if err != nil {
			target = ""
		}

		_, err = root.Stat(file)
		if err == nil || target == masked {
			return file, target
		}
	}

	return "", ""
}

// installation is the [Install] section of a unit: the units whose start starts it, by the kind of the link that
// tells it, its other names, and the units enabled with it.
type installation struct {
	wanted      map[string][]string
	alias, also []string
}

// installs tells whether enabling the unit does something. Another unit, udev or D-Bus starts one that does not.
func (i *installation) installs() bool {
	return len(i.wanted)+len(i.alias)+len(i.also) > 0
}

// linkKind is the suffix of the directory of a unit that holds the links of a setting of [Install], or empty.
func linkKind(key string) string {
	switch key {
	case "WantedBy":
		return ".wants"
	case "RequiredBy":
		return ".requires"
	case "UpheldBy":
		return ".upholds"
	default:
		return ""
	}
}

// readInstall reads the [Install] section of content, the text of a unit, for instance.
func readInstall(content, instance string) installation {
	result := installation{wanted: map[string][]string{}, alias: nil, also: nil}
	inside := false

	for line := range strings.Lines(strings.ReplaceAll(content, "\\\n", " ")) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inside = line == "[Install]"

			continue
		}

		key, value, found := strings.Cut(line, "=")
		if !inside || !found || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		names := strings.Fields(strings.ReplaceAll(value, "%i", instance))

		switch key = strings.TrimSpace(key); {
		case linkKind(key) != "" && len(names) > 0:
			result.wanted[linkKind(key)] = append(result.wanted[linkKind(key)], names...)
		case linkKind(key) != "":
			// An empty assignment drops the earlier ones.
			delete(result.wanted, linkKind(key))
		case key == "Alias":
			result.alias = append(result.alias, names...)
		case key == "Also":
			result.also = append(result.also, names...)
		}
	}

	return result
}

// unitText is the text of the unit file, or empty.
func unitText(root *fsroot.Root, file string) string {
	content, err := root.ReadFileLimit(file, unitLimit)
	if err != nil {
		return ""
	}

	return string(content)
}

// enabling are the links that enable the unit, as systemctl enable makes them, with those of the units that its
// Also= names. seen are the units already enabled.
func enabling(root *fsroot.Root, item unit, seen map[string]bool) []link {
	if seen[item.name] {
		return nil
	}

	seen[item.name] = true
	_, instance := templateOf(item.name)
	install := readInstall(unitText(root, item.file), instance)

	var links []link

	for _, kind := range []string{linkKind("WantedBy"), linkKind("RequiredBy"), linkKind("UpheldBy")} {
		for _, starter := range install.wanted[kind] {
			links = append(links, link{name: path.Join(systemUnits, starter+kind, item.name), target: item.file})
		}
	}

	for _, name := range install.alias {
		if instance != "" {
			name = strings.Replace(name, "@.", "@"+instance+".", 1)
		}

		links = append(links, link{name: path.Join(systemUnits, name), target: item.file})
	}

	for _, name := range install.also {
		other, found := findUnit(root, name)
		if found {
			links = append(links, enabling(root, other, seen)...)
		}
	}

	return links
}

// missing are the links of links that the system lacks.
func missing(root *fsroot.Root, links []link) []link {
	return slices.DeleteFunc(slices.Clone(links), func(item link) bool {
		_, err := root.Lstat(item.name)

		return err == nil
	})
}

// enabledUnits are the units that the links of /etc/systemd/system start, sorted.
func enabledUnits(root *fsroot.Root) []string {
	var names []string

	entries, err := root.ReadDir(systemUnits)
	if err != nil {
		return nil
	}

	for _, entry := range entries {
		if !slices.Contains([]string{".wants", ".requires", ".upholds"}, path.Ext(entry.Name())) {
			continue
		}

		started, err := root.ReadDir(path.Join(systemUnits, entry.Name()))
		if err != nil {
			continue
		}

		for _, item := range started {
			names = append(names, item.Name())
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// escaped is name as systemd writes it in the name of a unit: a "/" becomes "-", so a "-" becomes \x2d.
func escaped(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "-", `\x2d`), "/", "-")
}
