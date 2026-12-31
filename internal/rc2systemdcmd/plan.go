package rc2systemdcmd

import (
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/migration"
	"github.com/inode64/glus/internal/unitfile"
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
	links []unitfile.Link
	// awaited are the services whose units a package installs once it is built again.
	awaited []string
	// blockers keep the conversion from starting, and notes tell what to look at.
	blockers, notes []migration.Remark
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
		profile:  change,
		rebuilt:  rebuilt,
		settings: settings,
		services: s.items,
		links:    unitfile.Missing(s.root, links),
		awaited:  s.named(awaited),
		blockers: slices.Concat(blockers, lacking, failing, migration.Remarks(
			migration.Remark{
				Text: "Services without a unit: give it with --unit, write it in " + initsys.Units + ", or leave the " +
					"service with --skip",
				Items: s.named(unmatched),
			},
			migration.Remark{Text: "Settings that cannot be read", Items: problems},
			migration.Remark{Text: "Files that OpenRC reads and the units do not", Items: s.unseen()},
		)),
		notes: slices.Concat(recommended, waiting, s.serviceNotes(links), s.hostNotes(), migration.Remarks(
			migration.Remark{Text: "Packages that the configuration builds without systemd", Items: kept},
		)),
	}
}

// links enable the units of the services.
func (s *system) links() []unitfile.Link {
	var (
		links []unitfile.Link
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
func (s *system) serviceNotes(links []unitfile.Link) []migration.Remark {
	return migration.Remarks(
		migration.Remark{Text: "Services that --skip leaves without a unit", Items: s.named(skipped)},
		migration.Remark{
			Text:  "Settings of services that their units do not read: carry them over with systemctl edit",
			Items: s.ignored(),
		},
		migration.Remark{
			Text:  "Settings of OpenRC that order services, which glus cannot give to their units",
			Items: s.ordered(),
		},
		migration.Remark{
			Text:  "Services that run without a runlevel: enable their units if nothing else starts them",
			Items: s.strays(),
		},
		migration.Remark{
			Text:  "Units enabled already, which systemd starts and no service of the runlevels has",
			Items: s.leftovers(links),
		},
	)
}

// hostNotes tell what else of the system counts on OpenRC, sysvinit or another udev.
func (s *system) hostNotes() []migration.Remark {
	const eudev = "sys-fs/eudev"

	var replaced []string
	if s.installed(eudev) {
		replaced = []string{eudev}
	}

	_, programs := respawns(s.root)

	return migration.Remarks(
		migration.Remark{Text: "Files that call OpenRC", Items: callers(s.root)},
		migration.Remark{Text: "Programs that inittab keeps running, which need a unit", Items: programs},
		migration.Remark{
			Text:  "Settings that PAM gives to the daemons of a user in OpenRC, and systemd does not: give them to their units",
			Items: s.sessions(),
		},
		migration.Remark{
			Text:  "The udev of systemd takes the place of this one: check that it gives the interfaces the same names",
			Items: replaced,
		},
	)
}

// enable are the links that enable the unit of the service.
func (s *system) enable(item service, used unitfile.Unit, seen map[string]bool) []unitfile.Link {
	// The units that glus writes may not be there yet.
	if item.daemon != nil || item.name == localService && used.Name == localUnit {
		wants := path.Join(initsys.Units, multiUser+unitfile.WantsSuffix)

		return []unitfile.Link{{Name: path.Join(wants, used.Name), Target: used.File}}
	}

	return unitfile.Enabling(s.root, used, seen)
}

// leftovers are the units that links enable already and that are not among those of links, but for those that the
// package of systemd enables.
func (s *system) leftovers(links []unitfile.Link) []string {
	return slices.DeleteFunc(unitfile.Enabled(s.root), func(name string) bool {
		return strings.HasPrefix(name, "getty@") || name == "remote-fs.target" ||
			slices.ContainsFunc(links, func(item unitfile.Link) bool { return path.Base(item.Name) == name })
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
		lines = append(lines, migration.Indented(p.rebuilt)...)
	}

	lines = append(lines, p.settingLines()...)
	lines = append(lines, p.serviceLines()...)

	lines = append(lines, migration.Lines("In the way: ", p.blockers)...)
	lines = append(lines, migration.Lines("Note: ", p.notes)...)

	// A single remark can list many mounts or services. Count those individually and leave the notes out.
	blocked := 0
	for _, group := range p.blockers {
		blocked += len(group.Items)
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

		inEnv := strings.HasSuffix(item.name, envSuffix)

		for text := range strings.Lines(item.content) {
			text = strings.TrimSuffix(text, "\n")
			if exportsVariable(item, text) {
				text = variableValue.ReplaceAllString(text, "$1…")
				if inEnv && !variableValue.MatchString(text) && strings.TrimSpace(text) != "" {
					text = "…"
				}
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
