package lostfiles

import (
	"bufio"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
)

const (
	unitSuffix = ".service"
	// serviceSection holds the settings of the processes of a service, the directories among them.
	serviceSection         = "[Service]"
	configurationDirectory = "ConfigurationDirectory"
	// privateDir holds the state, cache and log directories of a service with DynamicUser=.
	privateDir = "private"
)

// unitDirectoryBase is the directory below which systemd creates the directories that a setting of a service
// names when it starts the service, or empty for another setting.
func unitDirectoryBase(key string) string {
	switch key {
	case configurationDirectory:
		return etcDir
	case "StateDirectory":
		return stateDir
	case "CacheDirectory":
		return cacheDir
	case "LogsDirectory":
		return logDir
	default:
		return ""
	}
}

// unitDirs are the directories of systemd's system units by priority: a unit replaces those of the same name in
// later directories. Those below /run are left out, since the running system generates what they hold.
func unitDirs() []string {
	return []string{
		"/etc/systemd/system", "/usr/local/lib/systemd/system", "/usr/lib/systemd/system",
		"/lib/systemd/system",
	}
}

// unitSetting is the value of a directory setting of a unit, with the number of its line.
type unitSetting struct {
	value string
	line  int
}

// noteUnits expects the directories that the service units of installed packages make systemd create when it
// starts them, as ConfigurationDirectory= makes /etc/colord for colord.service, and collects them in dirs as
// tmpfiles.d entries. Drop-ins are not read.
func (s *Scanner) noteUnits(dirs map[string]*tmpfilesDir) {
	for _, config := range s.packageConfigs(unitDirs(), unitSuffix) {
		owner := s.index.Packages()[config.pkg].CPV

		for _, entry := range readUnitDirectories(s.cfg.Root, config.name) {
			reason := "systemd unit " + config.name + ":" + strconv.Itoa(entry.line) + " of " + owner.String()
			s.noteTmpfilesEntry(entry, config.pkg, reason, dirs)
		}
	}
}

// readUnitDirectories returns the directories, and the links to them, that the settings of the [Service] section
// of a unit make systemd create; an unreadable unit creates nothing.
func readUnitDirectories(root *fsroot.Root, name string) []tmpfilesEntry {
	file, err := root.Open(name)
	if err != nil {
		return nil
	}

	settings := map[string][]unitSetting{}
	dynamic, inService := false, false
	lines := bufio.NewScanner(file)

	for number := 1; lines.Scan(); number++ {
		line := strings.TrimSpace(lines.Text())
		if strings.HasPrefix(line, "[") {
			inService = line == serviceSection

			continue
		}

		key, value, found := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)

		switch {
		case !inService || !found:
		case key == "DynamicUser":
			dynamic = slices.Contains([]string{"1", "yes", "y", "true", "t", "on"}, strings.ToLower(value))
		case unitDirectoryBase(key) == "":
		case value == "":
			// An empty assignment drops the earlier ones.
			settings[key] = nil
		default:
			settings[key] = append(settings[key], unitSetting{value: value, line: number})
		}
	}

	err = lines.Err()
	closeErr := file.Close()

	if err != nil || closeErr != nil {
		return nil
	}

	var entries []tmpfilesEntry

	for _, key := range []string{configurationDirectory, "StateDirectory", "CacheDirectory", "LogsDirectory"} {
		for _, setting := range settings[key] {
			entries = append(entries, unitEntries(key, setting, dynamic && key != configurationDirectory)...)
		}
	}

	return entries
}

// unitEntries are what a directory setting makes systemd create: each word is a directory below the base of the
// setting, and "dir:link" also makes link a link to dir. In private, as with DynamicUser=, the directory goes below
// private/ of the base, and its name is a link to it.
func unitEntries(key string, setting unitSetting, private bool) []tmpfilesEntry {
	base := unitDirectoryBase(key)

	var entries []tmpfilesEntry

	for word := range strings.FieldsSeq(setting.value) {
		dir, link, linked := strings.Cut(word, ":")
		if !unitPath(dir) || linked && !unitPath(link) {
			continue
		}

		created := path.Join(base, dir)
		if private {
			entries = append(entries, tmpfilesEntry{name: created, line: setting.line, kind: 'L'})
			created = path.Join(base, privateDir, dir)
		}

		entries = append(entries, tmpfilesEntry{name: created, line: setting.line, kind: 'd'})

		if linked {
			entries = append(entries, tmpfilesEntry{name: path.Join(base, link), line: setting.line, kind: 'L'})
		}
	}

	return entries
}

// unitPath reports whether word is a path that a directory setting takes below its base: relative and without
// "..". A quoted or escaped word and a specifier, such as %i of an instance, are left out.
func unitPath(word string) bool {
	return word != "" && !strings.HasPrefix(word, "/") && !strings.ContainsAny(word, `%"'\`) &&
		!slices.Contains(strings.Split(word, "/"), "..")
}
