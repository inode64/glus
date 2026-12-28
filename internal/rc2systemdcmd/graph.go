package rc2systemdcmd

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/lostfiles"
)

const (
	basicTarget   = "basic.target"
	sysinitTarget = "sysinit.target"
	networkTarget = "network.target"
	networkPre    = "network-pre.target"
	remoteTarget  = "remote-fs.target"
	targetSuffix  = ".target"
)

var (
	// placing matches the settings of a unit that order it among the others, by themselves or by those that a target
	// has by default.
	placing = regexp.MustCompile(`(?m)^\s*(After|Before|Wants|Requires)\s*=(.*)$`)
	// early matches the units without the order that systemd gives by default.
	early = regexp.MustCompile(`(?m)^\s*DefaultDependencies\s*=\s*(no|false|0|off)\b`)
)

// graph is the order of the units: those that each one starts after. systemd breaks a circle by leaving one of its
// units without starting, so none of the settings that glus adds may close one.
type graph struct {
	system *system
	after  map[string]map[string]bool
	// names are those of the units by any of their names, and active the units that systemd starts for sure: only
	// through them does the order of two others hold.
	names  map[string]string
	active map[string]bool
}

// readGraph reads the order of the units of the system, but for what glus writes, which it adds afterwards.
func (s *system) readGraph() *graph {
	result := &graph{
		system: s, after: map[string]map[string]bool{}, names: map[string]string{},
		active: map[string]bool{basicTarget: true, sysinitTarget: true, networkTarget: true},
	}

	// These hold too while systemd is not installed. The mounts of the network wait for it.
	result.add(basicTarget, sysinitTarget)
	result.add(networkTarget, networkPre)
	result.add(networkOnline, networkTarget)
	result.add(remoteTarget, networkOnline)

	read := map[string]bool{}

	for _, item := range s.items {
		for _, used := range item.units {
			result.active[used.Name], read[used.Name] = true, true
			result.read(used)
		}
	}

	for _, dir := range lostfiles.UnitDirs() {
		for name := range s.root.Files(dir) {
			used, found := unitfile.Find(s.root, name)
			if found && !read[used.Name] && unitfile.Name.MatchString(used.Name) {
				read[used.Name] = true

				result.read(used)
			}
		}
	}

	return result
}

// read adds the order that the unit gives itself, and that systemd gives it by default.
func (g *graph) read(used unitfile.Unit) {
	text := g.system.textOf([]unitfile.Unit{used})

	switch {
	case used.Name == localUnit:
		text = localUnitText
	case strings.HasPrefix(text, written):
		text = ""
	}

	_, instance := unitfile.TemplateOf(used.Name)
	kind := path.Ext(used.Name)
	defaults := !early.MatchString(text)

	for _, match := range placing.FindAllStringSubmatch(strings.ReplaceAll(text, "\\\n", " "), -1) {
		for other := range strings.FieldsSeq(strings.ReplaceAll(match[2], "%i", instance)) {
			switch key := match[1] + "="; {
			case key == orderBefore:
				g.add(other, used.Name)
			case key == orderAfter, defaults && kind == targetSuffix && !g.isEarly(other):
				g.add(used.Name, other)
			}
		}
	}

	if kind == ".socket" {
		g.add(strings.TrimSuffix(used.Name, kind)+unitfile.ServiceSuffix, used.Name)
	}

	switch {
	case !defaults || kind == targetSuffix:
	case kind == unitfile.ServiceSuffix:
		g.add(used.Name, basicTarget)
	default:
		// sockets.target, timers.target and paths.target wait for theirs.
		g.add(used.Name, sysinitTarget)
		g.add(strings.TrimPrefix(kind, ".")+"s"+targetSuffix, used.Name)
	}
}

// isEarly tells whether the unit called name has no order by default.
func (g *graph) isEarly(name string) bool {
	used, found := unitfile.Find(g.system.root, name)

	return found && early.MatchString(unitfile.Text(g.system.root, used.File))
}

// name is the name of the unit that other names, which may be an alias.
func (g *graph) name(other string) string {
	if g.names[other] == "" {
		g.names[other] = other

		used, found := unitfile.Find(g.system.root, other)
		if found {
			g.names[other] = used.Name
		}
	}

	return g.names[other]
}

// add makes the unit called name start after other.
func (g *graph) add(name, other string) {
	name, other = g.name(name), g.name(other)
	if g.after[name] == nil {
		g.after[name] = map[string]bool{}
	}

	g.after[name][other] = true
}

// follows tells whether the unit called name starts after other, by itself or by the units between them, which with
// surely have to be active.
func (g *graph) follows(name, other string, surely bool) bool {
	name, other = g.name(name), g.name(other)
	seen := map[string]bool{name: true}

	for pending := []string{name}; len(pending) > 0; pending = pending[1:] {
		if g.after[pending[0]][other] {
			return true
		}

		for next := range g.after[pending[0]] {
			if !seen[next] && (!surely || g.active[next]) {
				seen[next] = true
				pending = append(pending, next)
			}
		}
	}

	return false
}

// closes tells whether one of lines, settings for the unit called name, would close a circle.
func (g *graph) closes(name string, lines []string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		key, other, _ := strings.Cut(line, "=")

		switch key + "=" {
		case orderAfter:
			return g.name(other) == g.name(name) || g.follows(other, name, false)
		case orderBefore:
			return g.name(other) == g.name(name) || g.follows(name, other, false)
		default:
			return false
		}
	})
}

// holds tells whether the unit called name has the order of the setting line already. The interfaces of netifrc are
// up when network.target is reached.
func (g *graph) holds(name, line string) bool {
	key, other, _ := strings.Cut(line, "=")

	switch {
	case other == networkOnline:
		return g.follows(name, networkTarget, true) || g.follows(name, networkOnline, true)
	case key+"=" == orderBefore, other == networkPre:
		return g.follows(other, name, true)
	default:
		return g.follows(name, other, true)
	}
}

// lacking are those of lines that give the unit called name an order that it does not have. They start no service:
// the runlevels do.
func (g *graph) lacking(name string, lines []string) []string {
	return slices.DeleteFunc(lines, func(line string) bool {
		key, other, _ := strings.Cut(line, "=")
		starts := key+"=" == orderRequires || key+"=" == orderWants

		return starts && path.Ext(other) != targetSuffix || g.holds(name, line)
	})
}

// put adds the order of lines, settings for the unit called name.
func (g *graph) put(name string, lines []string) {
	for _, line := range lines {
		key, others, _ := strings.Cut(line, "=")

		for other := range strings.FieldsSeq(others) {
			switch key + "=" {
			case orderAfter:
				g.add(name, other)
			case orderBefore:
				g.add(other, name)
			}
		}
	}
}

// arrange orders the unit of each service among the others as OpenRC does: first by the settings of the host, then
// by what the scripts tell of themselves.
func (s *system) arrange() {
	order := s.readGraph()

	for _, item := range s.items {
		if name, found := strings.CutPrefix(item.name, netPrefix); found && len(item.units) > 0 {
			order.put(item.units[0].Name, strings.Split(s.interfaceOrder(name), "\n"))
		}
	}

	for index := range s.items {
		if item := &s.items[index]; item.takesOrder() {
			s.arrangeBySettings(order, item)
		}
	}

	for index := range s.items {
		if item := &s.items[index]; item.takesOrder() {
			s.arrangeByScript(order, item)
			item.order = joined(item.order)
		}
	}
}

// takesOrder tells whether glus orders the units of the service, as the drop-ins of the interfaces do for theirs.
func (i *service) takesOrder() bool {
	return len(i.units) > 0 && !strings.HasPrefix(i.name, netPrefix)
}

// arrangeBySettings gives the service the order of rc_need and the like in its files of OpenRC, or keeps those that
// its unit cannot have.
func (s *system) arrangeBySettings(order *graph, item *service) {
	name := item.serviceUnit()

	for _, setting := range s.ordering(item.name) {
		for other := range strings.FieldsSeq(setting.names) {
			// A service of systemd needs nothing that a "!" would take from it.
			if setting.key == provideKey || strings.HasPrefix(other, "!") {
				continue
			}

			lines := s.relation(setting.key, other)

			switch {
			case len(lines) == 0 && s.isSettled(setting.key, other):
			case len(lines) == 0 || name == "" || order.closes(name, lines):
				item.lost = append(item.lost, "rc_"+setting.key+"="+other)
			default:
				item.order = append(item.order, lines...)
				order.put(name, lines)
			}
		}
	}

	item.lost = slices.Compact(item.lost)
}

// arrangeByScript gives the service the order that its script tells OpenRC. The unit of a package knows what it
// needs, but often not what it has to wait for: it only gets the order that it lacks.
func (s *system) arrangeByScript(order *graph, item *service) {
	name := item.serviceUnit()
	if name == "" {
		return
	}

	for _, key := range []string{needKey, wantKey, useKey, afterKey, beforeKey} {
		for _, other := range s.tree.related[item.name][key] {
			// OpenRC tells the order of two services on both of them.
			if key == beforeKey && s.isArranged(other) {
				continue
			}

			lines := s.relation(key, other)
			if item.daemon == nil {
				lines = order.lacking(name, lines)
			}

			if !order.closes(name, lines) {
				item.order = append(item.order, lines...)
				order.put(name, lines)
			}
		}
	}
}

// isArranged tells whether glus gives the service called name its order.
func (s *system) isArranged(name string) bool {
	return slices.ContainsFunc(s.items, func(item service) bool {
		return item.name == name && item.takesOrder() && item.serviceUnit() != ""
	})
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
