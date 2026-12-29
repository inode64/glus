package kernelcmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/bootfiles"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
)

// kernelPath is a path of a kernel, how much it takes, the package that installed it, if one did, and the kernel
// kept that shares it, if one does, as two builds of one source tree do.
type kernelPath struct {
	name, owner, sharedWith string
	size                    int64
	// remove tells that clean removes it.
	remove bool
}

// image tells whether the path is the image of the kernel in /boot.
func (p kernelPath) image() bool {
	base, inBoot := strings.CutPrefix(p.name, bootfiles.Dir+"/")

	return inBoot && bootfiles.IsImage(base)
}

// kernelPlan is what clean does with a kernel.
type kernelPlan struct {
	release string
	// reasons are why it is kept, or none.
	reasons []string
	// modulesOwner is the package whose files its modules hold, which keeps it whole.
	modulesOwner string
	// origin is the source tree that the directory where it was built with O= needs, or empty.
	origin string
	paths  []kernelPath
}

// plan tells what clean does with each kernel, the newest first.
func (s *system) plan(keep int) []kernelPlan {
	plans := make([]kernelPlan, 0, len(s.kernels))
	newest := s.countNewest(keep)

	for position, item := range s.kernels {
		plan := kernelPlan{
			release: item.Release, reasons: s.reasons(item, s.newReason(position, newest, keep)), modulesOwner: "",
			origin: item.Origin, paths: s.kernelPaths(item),
		}

		if item.Modules != "" {
			plan.modulesOwner = s.owner(item.Modules)
		}

		plans = append(plans, plan)
	}

	decide(plans)

	return plans
}

// decide tells which paths of plans clean removes: those of a kernel that it does not keep whole, unless a package
// installed them or a kernel kept uses them.
func decide(plans []kernelPlan) {
	for _, plan := range plans {
		whole := plan.whole()

		for index := range plan.paths {
			item := &plan.paths[index]

			item.sharedWith = ""
			if !whole {
				item.sharedWith = user(plans, item.name)
			}

			item.remove = !whole && item.owner == "" && item.sharedWith == ""
		}
	}
}

// user is the newest of the kernels of plans that clean keeps whole and that use name or a path below it, as the
// directory of a build with O= in its source tree, or whose build with O= took its files from there, or empty.
func user(plans []kernelPlan, name string) string {
	for _, plan := range plans {
		uses := func(item kernelPath) bool { return fsroot.Within(item.name, name) }
		if plan.whole() && (slices.ContainsFunc(plan.paths, uses) ||
			plan.origin != "" && fsroot.Within(plan.origin, name)) {
			return plan.release
		}
	}

	return ""
}

// whole tells that clean keeps the kernel whole: it is kept, or its modules hold the files of a package.
func (p *kernelPlan) whole() bool {
	return len(p.reasons) > 0 || p.modulesOwner != ""
}

// kernelPaths are the paths of the kernel, for decide to tell what clean does with them.
func (s *system) kernelPaths(item kernels.Kernel) []kernelPath {
	names := paths(item)
	list := make([]kernelPath, 0, len(names))

	for _, name := range names {
		list = append(list, kernelPath{
			name: name, owner: s.owner(name), sharedWith: "", size: kernels.Size(s.root, name), remove: false,
		})
	}

	return list
}

// removes tells whether clean removes a path of the kernel, and freed how much it frees.
func (p *kernelPlan) removes() bool {
	for _, item := range p.paths {
		if item.remove {
			return true
		}
	}

	return false
}

func (p *kernelPlan) freed() int64 {
	var total int64

	for _, item := range p.paths {
		if item.remove {
			total += item.size
		}
	}

	return total
}

// room is how much removing paths frees. Several kernels may share a path, or have one below that of another, as the
// directory of a build with O= in a source tree: it frees once.
type room struct {
	// counted are the paths, each with what it added to total.
	counted []kernelPath
	total   int64
}

func (r *room) add(item kernelPath) {
	for _, other := range r.counted {
		if fsroot.Within(item.name, other.name) {
			return
		}

		if fsroot.Within(other.name, item.name) {
			item.size -= other.size
		}
	}

	r.counted = append(r.counted, item)
	r.total += item.size
}

// owned counts the paths of the kernel that a package installed.
func (p *kernelPlan) owned() int {
	count := 0

	for _, item := range p.paths {
		count += boolCount(item.owner != "")
	}

	return count
}

func boolCount(value bool) int {
	if value {
		return 1
	}

	return 0
}

// state words what clean does with the kernel.
func (p *kernelPlan) state() string {
	switch {
	case len(p.reasons) > 0:
		return "kept: " + strings.Join(p.reasons, ", ")
	case p.modulesOwner != "":
		return "left to " + p.modulesOwner + ", whose files its modules hold"
	case !p.removes():
		return "left: packages or the kernels kept hold its paths"
	default:
		return "clean removes it"
	}
}

// pathLine words a path of a kernel, with its size, its package and the kernel kept that shares it.
func pathLine(item kernelPath) string {
	line := "  " + cli.Quote(item.name) + " (" + cli.Human(item.size) + ")"
	if item.owner != "" {
		line += ", of " + item.owner
	}

	if item.sharedWith != "" {
		line += ", which " + item.sharedWith + " uses as well"
	}

	return line + "\n"
}

// list tells the kernels, the newest first, with their paths and what clean does with them.
func (s *system) list(out io.Writer, keep int) int {
	plans := s.plan(keep)
	lines := s.notes()

	switch release := s.unseen(plans); {
	case release == "":
	case s.partition != "":
		lines = append(lines, "Note: "+s.partition+" is not mounted: whether "+release+
			", without an image in "+bootfiles.Dir+", boots from it could not be told; mount "+s.partition+"\n")
	default:
		lines = append(lines, "Note: "+s.elsewhere(release).Error()+"\n")
	}

	if len(plans) == 0 {
		return cli.Write(out, strings.Join(append(lines, "No kernel found\n"), ""), cli.ExitOK)
	}

	for _, plan := range plans {
		lines = append(lines, plan.release+": "+plan.state()+"\n")

		for _, item := range plan.paths {
			lines = append(lines, pathLine(item))
		}
	}

	removed, freed := removal(plans)
	lines = append(lines, kernelCount(len(s.kernels))+"; clean would remove "+strconv.Itoa(removed)+" of them, "+
		cli.Human(freed)+"\n")

	return cli.Write(out, strings.Join(lines, ""), cli.ExitOK)
}

// removal counts the kernels of plans that clean removes, and the room that they free.
func removal(plans []kernelPlan) (int, int64) {
	var (
		removed int
		freed   room
	)

	for _, plan := range plans {
		removed += boolCount(plan.removes())

		for _, item := range plan.paths {
			if item.remove {
				freed.add(item)
			}
		}
	}

	return removed, freed.total
}

// notes tell what keeps list from telling every kernel.
func (s *system) notes() []string {
	var lines []string

	switch {
	case s.mount.Listed && !s.mount.Known:
		lines = append(lines, "Note: whether /boot, which fstab mounts, is mounted could not be told\n")
	case s.mount.Listed && !s.mount.Mounted:
		lines = append(lines, "Note: /boot is not mounted: its kernels are not listed; mount /boot\n")
	}

	if s.entries != "" {
		lines = append(lines, "Note: "+s.entries+" holds what boots kernels, which list does not tell\n")
	}

	if s.running == "" {
		lines = append(lines, "Note: which kernel runs could not be told: clean removes none\n")
	}

	return lines
}

// cleaning is a clean in progress: what it told, and what it removed and left.
type cleaning struct {
	out, errOut   io.Writer
	verb          string
	freed         room
	removed, left int
	// failed counts the kernels with a path that could not be removed, which do not count as removed.
	failed      int
	status      int
	pretend     bool
	bootChanged bool
	// stopped tells that the run ended before clean looked at every path.
	stopped bool
}

func (c *cleaning) say(text string) {
	c.status = max(c.status, cli.Write(c.out, text, cli.ExitOK))
}

// stop reports whether ctx ended, which leaves the paths that clean did not reach, and tells it once.
func (c *cleaning) stop(ctx context.Context) bool {
	err := ctx.Err()
	if err != nil && !c.stopped {
		c.stopped = true
		c.status = max(c.status, fail(c.errOut, fmt.Errorf("remove the kernels: %w", err), cli.ExitIncomplete))
	}

	return c.stopped
}

// clean removes the kernels of plans that are not kept, or tells what it would remove. Once ctx ends, it leaves the
// rest.
func (s *system) clean(ctx context.Context, opts *options, plans []kernelPlan, stdout, stderr io.Writer) int {
	run := &cleaning{
		out:         stdout,
		errOut:      stderr,
		verb:        "Removed ",
		removed:     0,
		left:        0,
		failed:      0,
		freed:       room{},
		status:      cli.ExitOK,
		pretend:     opts.pretend,
		bootChanged: false,
		stopped:     false,
	}
	if opts.pretend {
		run.verb = "Would remove "
	}

	for _, plan := range plans {
		if run.stop(ctx) {
			break
		}

		if plan.removes() {
			s.cleanKernel(ctx, run, plan)

			continue
		}

		run.say(plan.release + ": " + plan.state() + "\n")

		// A kernel that is not kept stays for its paths.
		if len(plan.reasons) == 0 {
			run.left += plan.owned()

			for _, item := range plan.paths {
				if plan.modulesOwner == "" {
					run.say(pathLine(item))
				}
			}
		}
	}

	return max(run.status, s.cleanSummary(run))
}

// cleanKernel removes the paths of the kernel of plan that are its own, those of /boot first: when one of them stays,
// as in a /boot mounted read-only, the kernel may still boot, and what is left of it stays too.
func (s *system) cleanKernel(ctx context.Context, run *cleaning, plan kernelPlan) {
	run.say(run.verb + plan.release + ":\n")

	whole, boots := true, false

	for _, item := range plan.paths {
		inBoot := strings.HasPrefix(item.name, kernels.BootDir+"/")

		if !item.remove || boots {
			run.left += boolCount(item.owner != "")
			run.say(strings.TrimSuffix(pathLine(item), "\n") + ": left\n")

			continue
		}

		if run.stop(ctx) {
			whole = false

			break
		}

		if !run.pretend {
			err := s.removePath(item.name)
			if err != nil {
				run.status = max(run.status, fail(run.errOut, err, exitFailed))
				whole, boots = false, inBoot

				continue
			}
		}

		run.freed.add(item)
		run.bootChanged = run.bootChanged || inBoot
		run.say(pathLine(item))
	}

	if whole {
		run.removed++
	} else {
		run.failed++
	}
}

// kernelCount words a count of kernels.
func kernelCount(count int) string {
	return cli.Plural(count, "kernel", "kernels")
}

// cleanSummary tells what clean removed, the kernels that it could not remove whole, what it left to the packages,
// and that the boot loader needs its menu updated when it removed files of /boot.
func (s *system) cleanSummary(run *cleaning) int {
	text := "No kernel to remove\n"
	if run.removed+run.failed > 0 || run.stopped {
		text = run.verb + kernelCount(run.removed) + ", " + cli.Human(run.freed.total)
		if run.failed > 0 {
			text += "; " + kernelCount(run.failed) + " not removed whole"
		}

		text += "\n"
	}

	switch {
	case run.left == 0:
	case s.debian:
		text += "A package installed what was left: apt-get autoremove, which glus clean runs, removes the " +
			"kernels that apt no longer keeps\n"
	default:
		text += "A package installed what was left: emerge --depclean removes it when nothing needs it, and " +
			"emerge @module-rebuild builds external modules for the selected kernel\n"
	}

	if menu := s.bootMenu(); run.bootChanged && !run.pretend && menu != "" {
		text += "Update the menu of the boot loader: " + menu + "\n"
	}

	return cli.Write(run.out, text, cli.ExitOK)
}

// bootMenu is the command that updates the menu of the boot loader after files of /boot went, or empty without a
// boot loader that keeps one: proxmox-boot-tool copies the kernels to the boot partitions that it lists, and grub
// reads the menu that update-grub writes on Debian and Ubuntu.
func (s *system) bootMenu() string {
	_, proxmox := s.root.Lstat(proxmoxBootUUIDs)
	_, grub := s.root.Lstat(grubConfig)

	switch {
	case proxmox == nil:
		return "proxmox-boot-tool refresh"
	case grub != nil:
		return ""
	case s.debian:
		return "update-grub"
	default:
		return "grub-mkconfig -o " + grubConfig
	}
}
