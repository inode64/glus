package rc2systemdcmd

import (
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
)

const (
	networkOnline = "network-online.target"
	orderAfter    = "After="
	orderBefore   = "Before="
	orderRequires = "Requires="
	orderWants    = "Wants="
	// needKey and provideKey are what OpenRC calls the services that one needs, and the names that it answers to.
	needKey    = "need"
	provideKey = "provide"
	beforeKey  = "before"
)

// dependency matches the lines of the tree of dependencies that name a service, and those that relate it to others.
var dependency = regexp.MustCompile(
	`^depinfo_(\d+)_(service|i(?:need|use|want|after|before|provide))(?:_\d+)?='([^']*)'$`,
)

// tree holds how OpenRC relates the services.
type tree struct {
	// related are the names that each service relates to, by service and by need, use, want, after or before.
	related map[string]map[string][]string
	// providers are the services that answer to each name.
	providers map[string][]string
}

// readTree reads the tree of dependencies that OpenRC keeps while it runs.
func readTree(root *fsroot.Root) tree {
	result := tree{related: map[string]map[string][]string{}, providers: map[string][]string{}}
	names := map[string]string{}

	content, err := root.ReadFileLimit(openRCTree, treeLimit)
	if err != nil {
		return result
	}

	// The line that names a service comes before those that tell of it.
	for line := range strings.Lines(string(content)) {
		match := dependency.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}

		key, name, value := strings.TrimPrefix(match[2], "i"), names[match[1]], match[3]

		switch key {
		case "service":
			names[match[1]] = value
			result.related[value] = map[string][]string{}
		case provideKey:
			result.providers[value] = append(result.providers[value], name)
		default:
			if of, found := result.related[name]; found {
				of[key] = append(of[key], value)
			}
		}
	}

	return result
}

// relations are the settings of [Unit] that order the service called name among the others as OpenRC does, by its
// tree of dependencies and the files that may have changed since OpenRC made it.
func (s *system) relations(name string) []string {
	var lines []string

	for _, key := range []string{needKey, "want", "use", "after", beforeKey} {
		for _, other := range s.tree.related[name][key] {
			lines = append(lines, s.relation(key, other)...)
		}
	}

	for _, setting := range s.ordering(name) {
		for other := range strings.FieldsSeq(setting.names) {
			lines = append(lines, s.relation(setting.key, other)...)
		}
	}

	return joined(lines)
}

// joined puts the values of each setting of lines in one line, without those that are repeated.
func joined(lines []string) []string {
	var result []string

	for _, key := range []string{orderRequires, orderWants, orderAfter, orderBefore} {
		var values []string

		for _, line := range lines {
			value, found := strings.CutPrefix(line, key)
			if found && !slices.Contains(values, value) {
				values = append(values, value)
			}
		}

		if len(values) > 0 {
			result = append(result, key+strings.Join(values, " "))
		}
	}

	return result
}

// relation are the settings of a unit for another service, or for one of the names that several services of OpenRC
// answer to and that are targets for systemd.
func (s *system) relation(key, name string) []string {
	target := map[string]string{
		netifrc: networkOnline, "net-online": networkOnline, "netmount": "remote-fs.target", "dns": "nss-lookup.target",
	}[name]

	switch {
	// The journal takes the messages from the start on.
	case name == "logger":
		return nil
	case target != "" && key == beforeKey:
		return map[string][]string{
			networkOnline: {orderWants + "network-pre.target", orderBefore + "network-pre.target"},
		}[target]
	case target == networkOnline:
		return []string{orderWants + target, orderAfter + target}
	case target != "":
		return []string{orderAfter + target}
	}

	lines := s.orderLines(key, name)
	for _, provider := range s.tree.providers[name] {
		lines = append(lines, s.orderLines(key, provider)...)
	}

	return lines
}

// orderLines are the settings of a unit for the one of the service called name, as OpenRC orders them with key, or
// none for a service without a unit.
func (s *system) orderLines(key, name string) []string {
	index := slices.IndexFunc(s.items, func(item service) bool { return item.name == name && len(item.units) > 0 })
	if index < 0 {
		return nil
	}

	unit := s.items[index].units[0].name

	switch key {
	case needKey:
		return []string{orderRequires + unit, orderAfter + unit}
	case "want", "use":
		return []string{orderWants + unit, orderAfter + unit}
	case "after":
		return []string{orderAfter + unit}
	case beforeKey:
		return []string{orderBefore + unit}
	default:
		return nil
	}
}
