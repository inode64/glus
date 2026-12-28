package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/atom"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

const (
	// gccConfigDir holds the compiler that gcc-config selects for each CHOST, in the CURRENT of config-CHOST.
	gccConfigDir = "/etc/env.d/gcc"
	gccPackage   = "sys-devel/gcc"
	// shownNeeders are the packages that a line of old-slots names as needing a slot.
	shownNeeders = 3
)

// toolchainPackages are the packages whose older slots stay installed after an update, until emerge --depclean
// removes them: the compiler, Python and LLVM, under its old category too.
func toolchainPackages() []string {
	return []string{gccPackage, "dev-lang/python", "llvm-core/llvm", "sys-devel/llvm"}
}

// boot tells whether /boot is mounted when fstab mounts it, and whether it has room for one more kernel: as much as
// the largest kernel there takes, with its initramfs.
func (d *doctor) boot() finding {
	const name = "boot"

	if distro.Container(d.root) {
		return found(name, stateSkipped, "a container has no "+kernels.BootDir+" of its own", "", nil)
	}

	mount := kernels.BootMount(d.root, d.sys.mountInfo)
	if mount.Known && mount.Listed && !mount.Mounted {
		if mount.OnDemand {
			return found(name, stateOK, kernels.BootDir+" is not mounted: fstab mounts it only when asked (noauto)", "",
				nil)
		}

		return found(name, stateAttention, kernels.BootDir+" is not mounted, though fstab mounts it when the system "+
			"starts: a kernel installed now goes to the root file system", "mount "+kernels.BootDir, nil)
	}

	_, err := d.root.Stat(kernels.BootDir)
	if errors.Is(err, fs.ErrNotExist) {
		return found(name, stateSkipped, "no "+kernels.BootDir, "", nil)
	}

	free, err := d.sys.freeSpace(d.root.Host(kernels.BootDir))
	if err != nil {
		return unknown(name, err)
	}

	list, err := kernels.Find(d.root)
	if err != nil {
		return unknown(name, err)
	}

	_, largest := largestKernel(d.root, list)

	summary := cli.Human(int64(free)) + " free"
	if largest == 0 {
		return found(name, stateOK, summary, "", nil)
	}

	summary += ", and a kernel takes " + cli.Human(largest)
	if free < float64(largest) {
		hint := "glus kernel clean"
		if d.debian {
			// It removes the kernels that newer ones replaced.
			hint = "apt-get autoremove"
		}

		return found(name, stateAttention, summary, hint, nil)
	}

	return found(name, stateOK, summary, "", nil)
}

// largestKernel is the kernel of list whose files take the most room in /boot, and how much, or none and 0.
func largestKernel(root *fsroot.Root, list []kernels.Kernel) (kernels.Kernel, int64) {
	var largest kernels.Kernel

	size := int64(0)

	for _, kernel := range list {
		if kernelSize := bootSize(root, kernel); kernelSize > size {
			largest, size = kernel, kernelSize
		}
	}

	return largest, size
}

// bootSize is how much the files of kernel in /boot take, without the .old copies that make install keeps when it
// installs a release again: another release takes room for its files once.
func bootSize(root *fsroot.Root, kernel kernels.Kernel) int64 {
	size := int64(0)

	for _, file := range kernel.Boot {
		if !strings.HasSuffix(file, ".old") {
			size += kernels.Size(root, file)
		}
	}

	return size
}

func (d *doctor) installedPackages(ctx context.Context) (*vdb.DB, []vdb.Package, error) {
	database, err := vdb.Open(d.root)
	if err != nil {
		return nil, nil, err
	}

	installed, err := database.Packages(ctx)

	return database, installed, err
}

// eapi tells the installed packages built with an EAPI that the layout.conf of the main repository bans: Portage
// drops the EAPIs that the tree no longer uses, and an installed package keeps its EAPI until it is built again.
// Those of a deprecated EAPI, which the tree still uses, are only counted.
func (d *doctor) eapi(ctx context.Context) finding {
	const name = "eapi"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	if d.main == nil {
		return found(name, stateUnknown, d.mainProblem, "", nil)
	}

	layout := repo.Layout(d.root, d.main.Location)
	banned, deprecated := strings.Fields(layout["eapis-banned"]), strings.Fields(layout["eapis-deprecated"])

	if len(banned)+len(deprecated) == 0 {
		// Layout has no keys either for a file that it cannot read.
		_, err := d.root.ReadFile(path.Join(d.main.Location, "metadata", "layout.conf"))
		if err != nil && !fsroot.Absent(err) {
			return unknown(name, err)
		}

		return found(name, stateSkipped, "the layout.conf of "+d.main.Name+" bans and deprecates no EAPI", "", nil)
	}

	database, installed, err := d.installedPackages(ctx)
	if err != nil {
		return unknown(name, err)
	}

	var items []string

	old := 0

	for _, pkg := range installed {
		eapi := cmp.Or(database.Var(pkg, "EAPI"), "0")

		switch {
		case slices.Contains(banned, eapi):
			items = append(items, "="+pkg.CPV.String()+" (EAPI "+eapi+")")
		case slices.Contains(deprecated, eapi):
			old++
		}
	}

	bannedEAPI := "an EAPI that " + d.main.Name + " bans"

	result := tally(name, "no package with "+bannedEAPI, "package built with "+bannedEAPI,
		"packages built with "+bannedEAPI, "emerge --oneshot them again, or update them", items)
	if old > 0 {
		result.Summary += "; " + strconv.Itoa(old) + " with a deprecated EAPI (" + strings.Join(deprecated, " ") + ")"
	}

	return result
}

// oldSlot is an older slot of a package of the toolchain, and what keeps it installed.
type oldSlot struct {
	pkg vdb.Package
	// needers are the installed packages whose dependencies need this slot, and no newer one would do.
	needers []string
	// selected tells that the world file asks for it.
	selected bool
}

// oldSlots tells the older slots of gcc, Python and LLVM that stay installed after an update: emerge --depclean
// removes those that nothing needs. It tells too a gcc-config that selects an older gcc than the newest installed.
func (d *doctor) oldSlots(ctx context.Context) finding {
	const name = "old-slots"

	database, installed, err := d.installedPackages(ctx)
	if err != nil {
		return unknown(name, err)
	}

	byCP := vdb.ByCP(installed)
	olds := olderSlots(byCP)
	selected, profile := d.selectedGCC(byCP[gccPackage])

	if len(olds) == 0 && selected == "" {
		return found(name, stateOK, "one slot each of gcc, Python and LLVM", "", nil)
	}

	unread, err := findNeeders(ctx, database, installed, byCP, olds)
	if err != nil {
		return unknown(name, err)
	}

	world, worldErr := worldAtoms(d.root)
	items, unneeded := wordOldSlots(olds, world, byCP)

	// The world file, which only root may read, may ask for a slot that no installed package needs.
	if worldErr != nil && unneeded > 0 {
		return found(name, stateUnknown, cli.Plural(unneeded, "older slot", "older slots")+
			" that no installed package needs; the world file could not be read", asRoot, items)
	}

	if unread != nil && unneeded > 0 {
		return found(name, stateUnknown, cli.Plural(unneeded, "older slot", "older slots")+
			" that nothing seems to need: "+unread.Error(), "", items)
	}

	var parts, hints []string

	if unneeded > 0 {
		parts = append(parts, cli.Plural(unneeded, "older slot that nothing needs", "older slots that nothing needs"))
		hints = append(hints, "emerge --depclean removes them")
	}

	if selected != "" {
		parts = append(parts, selected)
		hints = append(hints, "gcc-config "+profile)
	}

	if len(parts) > 0 {
		return found(name, stateAttention, strings.Join(parts, "; "), strings.Join(hints, "; "), items)
	}

	return found(name, stateOK, cli.Plural(len(olds), "older slot", "older slots")+", which installed packages "+
		"need or the world file asks for", "", items)
}

// selectedBy tells whether an atom of world, the world file, asks for the slot, among slots, the installed slots of
// its package: emerge --depclean keeps for an atom the newest slot that it matches, as for a dependency, so
// dev-lang/python keeps no older slot.
func (o *oldSlot) selectedBy(world []atom.Dep, slots []vdb.Package) bool {
	return slices.ContainsFunc(world, func(dep atom.Dep) bool {
		return dep.Matches(o.pkg.Match()) && !matchesNewer(dep, slots, o.pkg)
	})
}

// words tell the slot, its version and what keeps it installed, and whether something does.
func (o *oldSlot) words() (string, bool) {
	item := o.pkg.SlotAtom() + " (" + o.pkg.CPV.VR() + "): "

	switch {
	case o.selected:
		return item + "the world file asks for it", true
	case len(o.needers) > 0:
		// The packages of other categories first: those of its own, such as clang for llvm, are of its slot too,
		// and go with it.
		own := o.pkg.CPV.Category + "/"
		slices.SortStableFunc(o.needers, func(one, other string) int {
			return cmp.Compare(boolRank(strings.HasPrefix(one, own)), boolRank(strings.HasPrefix(other, own)))
		})

		item += "needed by " + strings.Join(o.needers[:min(len(o.needers), shownNeeders)], ", ")
		if left := len(o.needers) - shownNeeders; left > 0 {
			item += " and " + strconv.Itoa(left) + " more"
		}

		return item, true
	default:
		return item + "nothing installed needs it", false
	}
}

// olderSlots are the installed slots of the packages of the toolchain that are older than the newest of each.
func olderSlots(byCP map[string][]vdb.Package) []oldSlot {
	var olds []oldSlot

	for _, cp := range toolchainPackages() {
		newest := newestSlot(byCP[cp])

		for _, pkg := range byCP[cp] {
			if pkg.CPV != newest.CPV {
				olds = append(olds, oldSlot{pkg: pkg, needers: nil, selected: false})
			}
		}
	}

	return olds
}

// newestSlot is the newest of slots, the installed versions of a package, or none.
func newestSlot(slots []vdb.Package) vdb.Package {
	if len(slots) == 0 {
		return vdb.Package{}
	}

	return slices.MaxFunc(slots, func(one, other vdb.Package) int { return one.CPV.Compare(other.CPV) })
}

// findNeeders notes in olds the installed packages that need each one: a dependency that only it satisfies of the
// installed slots of its package. An atom of a "|| ( )" group does not count, as another member may satisfy it. The
// first error tells the first dependencies that could not be read, and the second one that ctx ended.
func findNeeders(ctx context.Context, database *vdb.DB, installed []vdb.Package, byCP map[string][]vdb.Package,
	olds []oldSlot,
) (error, error) {
	var unread error

	for _, pkg := range installed {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find what needs the older slots: %w", err)
		}

		problem := func(key string, err error) {
			if unread == nil {
				unread = fmt.Errorf("%s of %s: %w", key, pkg.CPV, err)
			}
		}

		for _, tree := range database.Dependencies(pkg, problem) {
			eachStrictAtom(tree, func(text string) { noteNeeder(olds, byCP, pkg, text) })
		}
	}

	return unread, nil
}

// noteNeeder notes pkg as needing the slots of olds that the atom text of its dependencies matches, and no newer
// installed slot does.
func noteNeeder(olds []oldSlot, byCP map[string][]vdb.Package, pkg vdb.Package, text string) {
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil || dep.Blocker {
		return
	}

	// The sub-slot that := recorded is the one built against, which a newer one replaced.
	dep.SubSlot = ""

	for index := range olds {
		old := &olds[index]
		if old.pkg.CPV.CP() == dep.CP() && dep.Matches(old.pkg.Match()) &&
			!matchesNewer(dep, byCP[dep.CP()], old.pkg) && !slices.Contains(old.needers, pkg.CPV.String()) {
			old.needers = append(old.needers, pkg.CPV.String())
		}
	}
}

// boolRank orders false before true.
func boolRank(value bool) int {
	if value {
		return 1
	}

	return 0
}

// matchesNewer tells whether dep matches an installed slot of the package of old that is newer than it.
func matchesNewer(dep atom.Dep, slots []vdb.Package, old vdb.Package) bool {
	return slices.ContainsFunc(slots, func(pkg vdb.Package) bool {
		return pkg.CPV.Compare(old.CPV) > 0 && dep.Matches(pkg.Match())
	})
}

// eachStrictAtom calls visit for each atom of node outside the "|| ( )" groups.
func eachStrictAtom(node atom.Node, visit func(text string)) {
	switch {
	case node.Leaf != "":
		visit(node.Leaf)
	case node.AnyOf:
	default:
		for _, child := range node.Children {
			eachStrictAtom(child, visit)
		}
	}
}

// wordOldSlots marks the slots of olds that world asks for, and words each, with how many of them nothing needs.
func wordOldSlots(olds []oldSlot, world []atom.Dep, byCP map[string][]vdb.Package) ([]string, int) {
	items := make([]string, 0, len(olds))
	unneeded := 0

	for index := range olds {
		old := &olds[index]
		old.selected = old.selectedBy(world, byCP[old.pkg.CPV.CP()])

		item, needed := old.words()
		if !needed {
			unneeded++
		}

		items = append(items, item)
	}

	return items, unneeded
}

// worldAtoms are the packages of the world file of root, without the sets of world_sets.
func worldAtoms(root *fsroot.Root) ([]atom.Dep, error) {
	selected, err := portageconfig.Selected(root, portageconfig.WorldFile)
	if err != nil {
		return nil, fmt.Errorf("world: %w", err)
	}

	var deps []atom.Dep

	for _, line := range selected {
		dep, err := atom.ParseDep(line, atom.DepOptions{Wildcards: false, Blockers: false})
		if err == nil {
			deps = append(deps, dep)
		}
	}

	return deps, nil
}

// selectedGCC words the gcc that gcc-config selects when it is installed and older than the newest of slots, the
// installed versions of gcc, with the profile of the newest to select instead, or is empty. gcc-config takes a
// profile by its name, CHOST-SLOT, as it takes a bare number for a position in its list. A CHOST without a profile
// of the newest slot, as that of a cross compiler of crossdev, does not count.
func (d *doctor) selectedGCC(slots []vdb.Package) (string, string) {
	newest := newestSlot(slots)
	if newest.CPV.Name == "" {
		return "", ""
	}

	entries, err := d.root.ReadDir(gccConfigDir)
	if err != nil {
		return "", ""
	}

	for _, entry := range entries {
		chost, isConfig := strings.CutPrefix(entry.Name(), "config-")
		if !isConfig {
			continue
		}

		current := repo.KeyValues(d.root, path.Join(gccConfigDir, entry.Name()))["CURRENT"]
		slot, named := strings.CutPrefix(current, chost+"-")
		profile := chost + "-" + newest.Slot.Main
		_, err := d.root.Lstat(path.Join(gccConfigDir, profile))

		if named && slot != newest.Slot.Main && err == nil && slices.ContainsFunc(slots, func(pkg vdb.Package) bool {
			return pkg.Slot.Main == slot
		}) {
			return "gcc-config selects gcc " + slot + ", not the newest, " + newest.Slot.Main, profile
		}
	}

	return "", ""
}
