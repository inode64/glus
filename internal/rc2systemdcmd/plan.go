package rc2systemdcmd

import (
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/initsys"
)

// systemdProgram is the init of systemd, which init= on the command line of the kernel starts.
const systemdProgram = "/usr/lib/systemd/systemd"

// plan is what the conversion does, what is in its way and what it leaves to whoever runs it.
type plan struct {
	profile  profileChange
	rebuilt  []string
	settings []setting
	services []service
	// links enable the units of the services, those that are there already left out.
	links []link
	// awaited are the services whose units a package installs once it is built again.
	awaited []string
	// blockers keep the conversion from starting, and notes tell what to look at.
	blockers, notes []remark
}

// makePlan tells what the conversion of the system does.
func (s *system) makePlan() *plan {
	settings, problems := s.settings()
	change, blockers := s.profile()
	rebuilt, kept := s.flags()
	lacking, recommended := s.kernel()
	failing, waiting := s.mounts()
	links := s.links()

	return &plan{
		profile: change, rebuilt: rebuilt, settings: settings, services: s.items, links: missing(s.root, links),
		awaited: s.named(awaited),
		blockers: slices.Concat(blockers, lacking, failing, remarks(
			remark{
				text: "Services without a unit: give it with --unit, write it in " + initsys.Units + ", or leave the " +
					"service with --skip",
				items: s.named(unmatched),
			},
			remark{text: "Settings that cannot be read", items: problems},
		)),
		notes: slices.Concat(recommended, waiting, s.serviceNotes(links), s.hostNotes(), remarks(
			remark{text: "Packages that the configuration builds without systemd", items: kept},
		)),
	}
}

// links enable the units of the services.
func (s *system) links() []link {
	var (
		links []link
		seen  = map[string]bool{}
	)

	for _, item := range s.items {
		if item.kind != converted {
			continue
		}

		for _, used := range item.units {
			links = append(links, s.enable(item, used, seen)...)
		}
	}

	return links
}

// named are the services of a kind, each with why it is of that kind.
func (s *system) named(which kind) []string {
	var names []string

	for _, item := range s.items {
		if item.kind == which {
			names = append(names, strings.TrimSuffix(item.name+": "+item.why, ": "))
		}
	}

	return names
}

// serviceNotes tell what differs between the services and their units, which links enable.
func (s *system) serviceNotes(links []link) []remark {
	return remarks(
		remark{text: "Services that --skip leaves without a unit", items: s.named(skipped)},
		remark{
			text:  "Settings of services that their units do not read: carry them over with systemctl edit",
			items: s.ignored(),
		},
		remark{
			text:  "Settings of OpenRC that order services, which glus cannot give to their units",
			items: s.ordered(),
		},
		remark{
			text:  "Services that run without a runlevel: enable their units if nothing else starts them",
			items: s.strays(),
		},
		remark{
			text:  "Units enabled already, which systemd starts and no service of the runlevels has",
			items: s.leftovers(links),
		},
	)
}

// hostNotes tell what else of the system counts on OpenRC, sysvinit or another udev.
func (s *system) hostNotes() []remark {
	const eudev = "sys-fs/eudev"

	var replaced []string
	if s.installed(eudev) {
		replaced = []string{eudev}
	}

	_, programs := respawns(s.root)

	return remarks(
		remark{text: "Files that call OpenRC", items: callers(s.root)},
		remark{text: "Programs that inittab keeps running, which need a unit", items: programs},
		remark{
			text:  "The udev of systemd takes the place of this one: check that it gives the interfaces the same names",
			items: replaced,
		},
	)
}

// enable are the links that enable the unit of the service.
func (s *system) enable(item service, used unit, seen map[string]bool) []link {
	// The units that glus writes may not be there yet.
	if item.daemon != nil || item.name == localService && used.name == localUnit {
		return []link{{name: path.Join(initsys.Units, multiUser+linkKind("WantedBy"), used.name), target: used.file}}
	}

	return enabling(s.root, used, seen)
}

// leftovers are the units that links enable already and that are not among those of links, but for those that the
// package of systemd enables.
func (s *system) leftovers(links []link) []string {
	return slices.DeleteFunc(enabledUnits(s.root), func(name string) bool {
		return strings.HasPrefix(name, "getty@") || name == "remote-fs.target" ||
			slices.ContainsFunc(links, func(item link) bool { return path.Base(item.name) == name })
	})
}

// updates tells whether the conversion updates @world.
func (p *plan) updates() bool {
	return p.profile.to != "" || len(p.rebuilt) > 0
}

// text words the plan.
func (p *plan) text() string {
	lines := []string{}

	if p.profile.to != "" {
		lines = append(lines, "Profile: "+p.profile.from+", to "+p.profile.to)
	}

	if len(p.rebuilt) > 0 {
		lines = append(lines, cli.Plural(len(p.rebuilt), "package", "packages")+" to build again with USE=systemd:")
		lines = append(lines, indented(p.rebuilt)...)
	}

	lines = append(lines, p.settingLines()...)
	lines = append(lines, p.serviceLines()...)

	lines = append(lines, remarkLines("In the way: ", p.blockers)...)
	lines = append(lines, remarkLines("Note: ", p.notes)...)

	// A single remark can list many mounts or services. Count those individually and leave the notes out.
	blocked := 0
	for _, group := range p.blockers {
		blocked += len(group.items)
	}

	if blocked > 0 {
		lines = append(lines, cli.Plural(blocked, "item blocks", "items block")+" the conversion.")
	}

	return strings.Join(lines, "\n") + "\n"
}

// settingLines tell the files to write, with what they will hold.
func (p *plan) settingLines() []string {
	if len(p.settings) == 0 {
		return nil
	}

	lines := []string{"Files to write:"}

	for _, item := range p.settings {
		if item.target != "" {
			lines = append(lines, "  "+cli.Quote(item.name)+", a link to "+item.target+": "+item.from)

			continue
		}

		lines = append(lines, "  "+cli.Quote(item.name)+": "+item.from)

		for text := range strings.Lines(item.content) {
			text = strings.TrimSuffix(text, "\n")
			if exportsVariable(item, text) {
				text = variableValue.ReplaceAllString(text, "$1…")
			}

			lines = append(lines, "    | "+cli.Quote(text))
		}
	}

	return lines
}

// serviceLines tell what becomes of each service with units, and those that systemd does itself.
func (p *plan) serviceLines() []string {
	var lines, own []string

	for _, item := range p.services {
		line := "  " + cli.Quote(item.name) + ": "

		switch item.kind {
		case native:
			own = append(own, item.name)

			continue
		case converted:
			line += unitList(item.units)
			if item.daemon != nil {
				line += ", which glus writes from its script"
			}
		case onDemand:
			line += unitList(item.units) + ", started on demand"
		case awaited:
			line += item.why
		case skipped, unmatched:
			continue
		}

		if item.neededBy != "" {
			line += ", which " + item.neededBy + " needs"
		}

		lines = append(lines, line)
	}

	if len(lines) > 0 {
		lines = append([]string{"Units of the services:"}, lines...)
		lines = append(lines, cli.Plural(len(p.links), "link", "links")+" to make to enable them")
	}

	if len(own) > 0 {
		lines = append(lines, "systemd does the work of: "+strings.Join(own, " "))
	}

	return lines
}

// remarkLines word the remarks of list, each after head.
func remarkLines(head string, list []remark) []string {
	lines := make([]string, 0, len(list))

	for _, item := range list {
		lines = append(lines, head+item.text+":")
		lines = append(lines, indented(item.items)...)
	}

	return lines
}

func indented(items []string) []string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, "  "+cli.Quote(item))
	}

	return lines
}
