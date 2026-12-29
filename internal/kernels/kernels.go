// Package kernels finds the kernels of a Gentoo system: their files in /boot, their modules in /lib/modules and the
// source trees in /usr/src that they were built from, by the release that each kernel reports, as uname -r.
package kernels

import (
	"cmp"
	"errors"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/bootfiles"
	"github.com/inode64/glus/lostfiles"
)

// The directories that hold the kernels.
const (
	BootDir    = bootfiles.Dir
	ModulesDir = "/lib/modules"
	SourcesDir = "/usr/src"
	// SelectedLink is the source tree that eselect kernel selects, which external modules build against.
	SelectedLink = "/usr/src/linux"
	// RunningFile tells the release of the running kernel.
	RunningFile = "/proc/sys/kernel/osrelease"
	// releaseFile is where a source tree that was built keeps the release of its kernel, as kbuild writes it.
	releaseFile = "include/config/kernel.release"
	// releaseLimit bounds what is read of a file that holds a release.
	releaseLimit = 4096
	efiSuffix    = ".efi"
)

// numbered is a name that begins with two numbers of a version, as every release does.
var numbered = regexp.MustCompile(`^\d+\.\d`)

// suffixed is a name that ends in a suffix that is no number of a version, as 6.12.9-gentoo.sig.
var suffixed = regexp.MustCompile(`\.[A-Za-z][^.]*$`)

// Kernel is a release of the kernel and the paths of the tree that hold it.
type Kernel struct {
	Release string
	// Modules is the directory of its modules, or empty.
	Modules string
	// Sources is the source tree it was built from, within /usr/src, or empty: the tree that the build link of its
	// modules leads to, or one whose build records its release.
	Sources string
	// Origin is the source tree within /usr/src that Sources, a directory where it was built with O=, takes its files
	// from, or empty: its external modules build against both.
	Origin string
	// Boot are the files of /boot named after the release: its image, System.map, config and initramfs, and the
	// .old copies that make install keeps of them, or the -old.efi one that installkernel keeps.
	Boot []string
	// Links are the links of /boot that lead to one of its files, such as vmlinuz and vmlinuz.old.
	Links []string
	// Selected tells that /usr/src/linux leads to its sources.
	Selected bool
}

// HasImage tells whether /boot holds the image of the kernel, without which it does not boot, as one built and not
// installed. The copy that ImageRelease leaves out does not count, nor what accompanies an image, as its signature.
// One named after the version alone, which joinShortNames gives it, does.
func (k *Kernel) HasImage() bool {
	return slices.ContainsFunc(k.Boot, func(name string) bool {
		release, isImage := ImageRelease(path.Base(name))

		return isImage && (release == k.Release || release == version(k.Release))
	})
}

// bootPrefixes start the names of the files of /boot that make install, installkernel, dracut, ugrd and genkernel
// write for a release.
func bootPrefixes() []string {
	return append(bootfiles.ImagePrefixes(),
		"System.map-", "config-", "initramfs-", "initrd-", "initrd.img-",
	)
}

// Find lists the kernels of the system at root, the newest first. A kernel may have only some of its paths, such as
// a release that was built but not installed, whose modules wait without an image in /boot. /boot is read as it is:
// see Mount for one that fstab mounts and that is not mounted.
func Find(root *fsroot.Root) ([]Kernel, error) {
	found := map[string]*Kernel{}

	kernel := func(release string) *Kernel {
		if found[release] == nil {
			found[release] = &Kernel{
				Release: release, Modules: "", Sources: "", Origin: "", Boot: nil, Links: nil, Selected: false,
			}
		}

		return found[release]
	}

	err := errors.Join(readBoot(root, kernel), readModules(root, kernel), readSources(root, kernel))

	running := Running(root)
	joinCompanions(found, running)
	joinShortNames(found, running)

	selected, selectErr := root.Realpath(SelectedLink)

	list := make([]Kernel, 0, len(found))

	for _, item := range found {
		item.Selected = selectErr == nil && item.Sources != "" && item.Sources == selected
		list = append(list, *item)
	}

	slices.SortFunc(list, func(one, other Kernel) int { return Compare(other.Release, one.Release) })

	return list, err
}

// joinCompanions gives each kernel the files of /boot named after its release and one more suffix, as the signature
// vmlinuz-6.12.9-gentoo.sig that GRUB checks, or a copy that someone keeps: they are no other kernel, which would count
// among the newest. A release with modules or sources, or that runs, is a kernel whatever its name.
func joinCompanions(found map[string]*Kernel, running string) {
	isKernel := func(item *Kernel) bool { return item.isKernel(running) }

	for release, item := range found {
		if isKernel(item) {
			continue
		}

		var owner *Kernel

		// The nearest one that is a kernel for sure, or else the one of the shortest name.
		for base := release; suffixed.MatchString(base) && (owner == nil || !isKernel(owner)); {
			base = withoutSuffix(base)
			if found[base] != nil {
				owner = found[base]
			}
		}

		if owner != nil {
			owner.join(item)
			delete(found, release)
		}
	}
}

// joinShortNames gives each kernel without an image the files of /boot named after its version alone, as the
// kernel-6.12.9 that someone copied by hand for 6.12.9-gentoo: they are no other kernel, which would go while the one
// that they boot stays. Several kernels of one version without an image share them, as any may be the one.
func joinShortNames(found map[string]*Kernel, running string) {
	joined := map[string]bool{}

	for release, owner := range found {
		short := found[version(release)]
		if short == nil || short == owner || short.isKernel(running) || !owner.isKernel(running) || owner.HasImage() {
			continue
		}

		owner.join(short)

		joined[short.Release] = true
	}

	for release := range joined {
		delete(found, release)
	}
}

// isKernel tells that the release is a kernel for sure, and not only the name of some files of /boot: it has modules
// or sources, or it is the running one.
func (k *Kernel) isKernel(running string) bool {
	return k.Modules != "" || k.Sources != "" || k.Release == running
}

// join gives the kernel the files of /boot of other, and the links that lead to them.
func (k *Kernel) join(other *Kernel) {
	k.Boot = slices.Sorted(slices.Values(append(k.Boot, other.Boot...)))
	k.Links = slices.Sorted(slices.Values(append(k.Links, other.Links...)))
}

// version is what a release begins with, as 6.12.9 of 6.12.9-gentoo-r1.
func version(release string) string {
	number, _, _ := strings.Cut(release, "-")

	return number
}

// withoutSuffix is release without its last suffix, which is -old.efi for the copy that installkernel keeps of a
// unified kernel image.
func withoutSuffix(release string) string {
	if unified, isEFI := strings.CutSuffix(release, efiSuffix); isEFI {
		return strings.TrimSuffix(unified, "-old")
	}

	return strings.TrimSuffix(release, path.Ext(release))
}

// readBoot adds the files of /boot to the kernels of their releases, and the links that lead to them. A /boot that
// does not exist holds none.
func readBoot(root *fsroot.Root, kernel func(string) *Kernel) error {
	entries, err := root.ReadDir(BootDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	for _, entry := range entries {
		name := path.Join(BootDir, entry.Name())

		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			if release, isKernel := linkRelease(root, name); isKernel {
				owner := kernel(release)
				owner.Links = append(owner.Links, name)
			}
		case entry.IsDir():
		default:
			if release, isKernel := BootRelease(entry.Name()); isKernel {
				owner := kernel(release)
				owner.Boot = append(owner.Boot, name)
			}
		}
	}

	return nil
}

// linkRelease is the release of the kernel that the link name of /boot leads to, by the name of its target or, when
// that is another link, by that of the file at the end, and whether it leads to one. A link whose file is gone leads
// to none.
func linkRelease(root *fsroot.Root, name string) (string, bool) {
	file, err := root.Realpath(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}

	target, linkErr := root.Readlink(name)
	if linkErr != nil {
		return "", false
	}

	release, isKernel := BootRelease(path.Base(target))
	if isKernel || err != nil {
		return release, isKernel
	}

	return BootRelease(path.Base(file))
}

// BootRelease is the release that the name of a file of /boot holds, such as 6.12.9-gentoo for vmlinuz-6.12.9-gentoo,
// initramfs-6.12.9-gentoo.img.old or kernel-genkernel-x86_64-6.12.9-gentoo, and whether it names one. installkernel
// ends the name of a unified kernel image in .efi, as vmlinuz-6.12.9-gentoo.efi, and that of its copy in -old.efi.
func BootRelease(name string) (string, bool) {
	for _, prefix := range bootPrefixes() {
		release, found := strings.CutPrefix(name, prefix)
		if !found {
			continue
		}

		if rest, genkernel := strings.CutPrefix(release, "genkernel-"); genkernel {
			// genkernel puts the architecture first, as x86_64.
			_, release, _ = strings.Cut(rest, "-")
		}

		if unified, isEFI := strings.CutSuffix(release, efiSuffix); isEFI {
			release = strings.TrimSuffix(unified, "-old")
		}

		release = strings.TrimSuffix(strings.TrimSuffix(release, ".old"), ".img")
		if IsRelease(release) {
			return release, true
		}
	}

	return "", false
}

// ImageRelease is the release of the kernel whose image is the file name of /boot, and whether it is one. The copies
// that make install and installkernel keep of the image before, in .old or -old.efi, are not.
func ImageRelease(name string) (string, bool) {
	if !bootfiles.IsImage(name) || IsCopy(name) {
		return "", false
	}

	return BootRelease(name)
}

// IsCopy tells whether the file name of /boot is the copy that make install, in .old, or installkernel, in -old.efi,
// keeps of the one before when it installs a release again.
func IsCopy(name string) bool {
	return strings.HasSuffix(name, ".old") || strings.HasSuffix(name, "-old"+efiSuffix)
}

// IsRelease tells whether name may be a release of the kernel, which begins with its version, as 6.12. The rescue
// kernel that dracut keeps, 0-rescue-ID, is none that a newer one replaces, nor is a copy named after its date.
func IsRelease(name string) bool {
	return numbered.MatchString(name)
}

// readModules adds the directories of /lib/modules to the kernels of their releases, with the source trees within
// /usr/src that their build links lead to.
func readModules(root *fsroot.Root, kernel func(string) *Kernel) error {
	dir, err := root.Realpath(ModulesDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	entries, err := root.ReadDir(dir)
	if err != nil {
		return err
	}

	sources := root.RealDir(SourcesDir)

	for _, entry := range entries {
		// Another directory, as a copy that someone keeps there, holds the modules of no kernel.
		if !entry.IsDir() || !IsRelease(entry.Name()) {
			continue
		}

		owner := kernel(entry.Name())
		owner.Modules = path.Join(dir, entry.Name())

		tree, err := root.Realpath(path.Join(owner.Modules, "build"))
		if err != nil {
			continue
		}

		if tree != sources && fsroot.Within(tree, sources) {
			owner.Sources = tree
		}

		// kbuild links the sources there from the directory of a build with O=, which may lie elsewhere.
		origin, err := root.Realpath(path.Join(tree, "source"))
		if err == nil && origin != sources && fsroot.Within(origin, sources) {
			owner.Origin = origin
		}
	}

	return nil
}

// readSources adds the source trees of /usr/src that were built to the kernels of the releases that they record,
// unless the modules of the release lead to another tree. The modules of an older release may lead to a tree that was
// built again since. A tree that was never built records no release.
func readSources(root *fsroot.Root, kernel func(string) *Kernel) error {
	dir := root.RealDir(SourcesDir)

	entries, err := root.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		tree := path.Join(dir, entry.Name())

		release, err := readRelease(root, path.Join(tree, releaseFile))
		if err != nil || !IsRelease(release) || strings.ContainsAny(release, "/ \t") {
			continue
		}

		if owner := kernel(release); owner.Sources == "" {
			owner.Sources = tree
		}
	}

	return nil
}

// Size is how much a path of a kernel takes: a file, or the regular files below a directory.
func Size(root *fsroot.Root, name string) int64 {
	info, err := root.Lstat(name)
	if err != nil {
		return 0
	}

	if !info.IsDir() {
		return info.Size()
	}

	var total int64

	for _, file := range root.Files(name) {
		total += file.Size()
	}

	return total
}

// Running is the release of the running kernel, as uname -r tells it, or empty.
func Running(root *fsroot.Root) string {
	release, err := readRelease(root, RunningFile)
	if err != nil {
		return ""
	}

	return release
}

// readRelease is the release that the file name holds on its first line.
func readRelease(root *fsroot.Root, name string) (string, error) {
	content, err := root.ReadFileLimit(name, releaseLimit)
	line, _, _ := strings.Cut(string(content), "\n")

	return strings.TrimSpace(line), err
}

// Compare orders releases of the kernel as CompareVersions does, and then by name.
func Compare(one, other string) int {
	return cmp.Or(CompareVersions(one, other), strings.Compare(one, other))
}

// CompareVersions orders releases of the kernel by their numbers, as 6.12.50-gentoo, a release candidate, as
// 7.0.0-rc7, before the release, and then by the revision of their sources, as 6.12.50-gentoo-r1, an empty one
// first: 6.12.50-gentoo and 6.12.50-gentoo-dist are one version.
func CompareVersions(one, other string) int {
	return cmp.Or(
		slices.Compare(releaseNumbers(one), releaseNumbers(other)),
		cmp.Compare(candidate(one), candidate(other)),
		cmp.Compare(revision(one), revision(other)),
	)
}

// candidate is the number of the release candidate that a release names, as 7 for 7.0.0-rc7, or the largest of
// all for the release itself, which comes after its candidates. setlocalversion of the kernel ends in "+" the release
// of a git tree with commits after its tag, as 7.0.0-rc7+.
func candidate(release string) int {
	for part := range strings.SplitSeq(strings.TrimSuffix(release, "+"), "-") {
		if digits, found := strings.CutPrefix(part, "rc"); found {
			number, err := strconv.Atoi(digits)
			if err == nil {
				return number
			}
		}
	}

	return math.MaxInt
}

// revision is the revision of the sources that a release names, as 1 for 6.12.50-gentoo-r1, or 0.
func revision(release string) int {
	for part := range strings.SplitSeq(release, "-") {
		if digits, found := strings.CutPrefix(part, "r"); found {
			number, err := strconv.Atoi(digits)
			if err == nil {
				return number
			}
		}
	}

	return 0
}

// releaseNumbers are the numbers of the version that a release begins with, as 6.12.50 of 6.12.50-gentoo and of
// 6.12.50+deb13-amd64, and then the ABI that Debian, Ubuntu and Proxmox name after it, as 15 of 6.1.0-15-amd64 or
// 100 of 6.8.0-100-generic, which they raise for each new build of one version.
func releaseNumbers(release string) []int {
	numbers := []int{}

	rest := strings.TrimLeft(release, "0123456789.")
	for part := range strings.SplitSeq(release[:len(release)-len(rest)], ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			break
		}

		numbers = append(numbers, number)
	}

	if abi, found := strings.CutPrefix(rest, "-"); found {
		abi, _, _ = strings.Cut(abi, "-")

		number, err := strconv.Atoi(abi)
		if err == nil {
			numbers = append(numbers, number)
		}
	}

	return numbers
}

// Mount tells how the system mounts a directory that holds kernels.
type Mount struct {
	// Listed tells that fstab mounts a file system there, and OnDemand that it does with noauto, only when asked.
	Listed, OnDemand bool
	// Mounted tells that a file system is mounted there now, and Known that the mount table could be read.
	Mounted, Known bool
}

// BootMount tells how fstab of the system at root mounts /boot, and whether the mount table at mountInfo, of the
// running system, has it mounted.
func BootMount(root *fsroot.Root, mountInfo string) Mount {
	return MountOf(root, mountInfo, BootDir)
}

// MountOf is BootMount for the directory dir, as that of an EFI partition.
func MountOf(root *fsroot.Root, mountInfo, dir string) Mount {
	mount := Mount{Listed: false, OnDemand: false, Mounted: false, Known: false}

	for _, entry := range lostfiles.Fstab(root) {
		if entry.Point == dir {
			mount.Listed, mount.OnDemand = true, entry.OnDemand
		}
	}

	table, known := lostfiles.ReadMountTable(mountInfo)
	mount.Known = known

	// mount follows a point that is a link, and the mount table tells where it leads.
	point, resolved := root.Host(dir), root.Host(root.RealDir(dir))
	for _, mounted := range table {
		if mounted.Point == point || mounted.Point == resolved {
			mount.Mounted = true
		}
	}

	return mount
}
