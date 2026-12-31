package kernels

import (
	"bytes"
	"cmp"
	"context"
	"debug/elf"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// versionSize is the size of each entry of __versions: the checksum of a symbol, as wide as a word, and its name.
const versionSize = 64

// External is an installed package that builds kernel modules out of the tree of the kernel, as nvidia-drivers or
// DAHDI do, with the releases of the kernels that it holds modules for, the newest first. Refused are those of the
// kernels that were built again since with other options, which do not load the modules.
type External struct {
	Package  string
	Releases []string
	Refused  []string
}

// ExternalModules lists the installed packages that inherit linux-mod-r1, or the older linux-mod, and installed
// modules, with the kernels they built them for, as their files below /lib/modules tell. A kernel that a package
// has no modules for cannot load them: emerge @module-rebuild builds them for another kernel.
func ExternalModules(ctx context.Context, root *fsroot.Root, database *vdb.DB) ([]External, error) {
	installed, err := database.Packages(ctx)
	if err != nil {
		return nil, err
	}

	var list []External

	for _, pkg := range installed {
		eclasses := strings.Fields(database.Var(pkg, "INHERITED"))
		if !slices.Contains(eclasses, "linux-mod-r1") && !slices.Contains(eclasses, "linux-mod") {
			continue
		}

		item, built, err := heldModules(root, database, pkg)
		if err != nil {
			return nil, err
		}

		// A package that may build modules, and was built without them, as nvidia-drivers with USE=-modules.
		if built {
			list = append(list, item)
		}
	}

	return list, nil
}

// heldModules is pkg with the kernels that it holds modules for, as its files tell, and whether it was built with
// modules. Those that are gone, as when the directory of a kernel was removed to install it again, load no more.
func heldModules(root *fsroot.Root, database *vdb.DB, pkg vdb.Package) (External, bool, error) {
	item := External{Package: pkg.CPV.String(), Releases: nil, Refused: nil}
	built := false

	skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
		release := moduleRelease(entry)
		if release == "" || slices.Contains(item.Refused, release) {
			return nil
		}

		// Even a missing driver proves the package was built with modules.
		built = true

		info, err := root.Stat(entry.Path)
		switch {
		case fsroot.Absent(err):
			return nil
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return nil
		case refuses(root, release, entry.Path):
			item.Refused = append(item.Refused, release)
		case !item.HasModules(release):
			item.Releases = append(item.Releases, release)
		}

		return nil
	})
	if err == nil && skipped > 0 {
		err = fmt.Errorf("%s: %w", item.Package, vdb.ErrMalformed)
	}

	// One module that a kernel refuses is enough, among others that record no checksum.
	item.Releases = slices.DeleteFunc(item.Releases, func(release string) bool {
		return slices.Contains(item.Refused, release)
	})
	newestFirst(item.Releases)

	return item, built, err
}

func newestFirst(releases []string) {
	slices.SortFunc(releases, func(one, other string) int { return CompareVersions(other, one) })
}

// refuses tells whether the kernel release does not load the module name, which was built for it: the kernel was
// built again since, and the module records another checksum of its symbols than the modules of the kernel do. What
// cannot be compared is not refused, as without CONFIG_MODVERSIONS or with compressed modules.
func refuses(root *fsroot.Root, release, name string) bool {
	built, found := layout(root, name)
	if !found {
		return false
	}

	tree := path.Join(ModulesDir, release, "kernel")

	for file := range root.Files(tree) {
		if own, found := layout(root, path.Join(tree, file)); found {
			return own != built
		}
	}

	return false
}

// layout is the checksum of module_layout, the symbol that the kernel compares first, that the module name records.
func layout(root *fsroot.Root, name string) (uint64, bool) {
	if path.Ext(name) != ".ko" {
		return 0, false
	}

	file, err := root.Open(name)
	if err != nil {
		return 0, false
	}

	checksum, found := parseLayout(file)
	if file.Close() != nil {
		return 0, false
	}

	return checksum, found
}

// parseLayout reads the checksum of module_layout from the module that reader holds.
func parseLayout(reader io.ReaderAt) (uint64, bool) {
	module, err := elf.NewFile(reader)
	if err != nil {
		return 0, false
	}

	versions := module.Section("__versions")
	if versions == nil {
		return 0, false
	}

	data, err := versions.Data()
	if err != nil {
		return 0, false
	}

	word := 8
	if module.Class == elf.ELFCLASS32 {
		word = 4
	}

	for entry := range slices.Chunk(data, versionSize) {
		if len(entry) < versionSize || !bytes.HasPrefix(entry[word:], []byte("module_layout\x00")) {
			continue
		}

		if module.Class == elf.ELFCLASS32 {
			return uint64(module.ByteOrder.Uint32(entry)), true
		}

		return module.ByteOrder.Uint64(entry), true
	}

	return 0, false
}

// moduleRelease is the release of the kernel whose modules hold the file of entry, or empty: the directory below
// /lib/modules, or /usr/lib/modules where /lib is merged into /usr.
func moduleRelease(entry pkgdb.Entry) string {
	name := entry.Path
	switch ext := path.Ext(name); ext {
	case ".gz", ".xz", ".zst":
		name = strings.TrimSuffix(name, ext)
	}

	if entry.Type != pkgdb.Obj || path.Ext(name) != ".ko" {
		return ""
	}

	for _, dir := range []string{ModulesDir, "/usr" + ModulesDir} {
		if rest, found := strings.CutPrefix(entry.Path, dir+"/"); found {
			release, _, file := strings.Cut(rest, "/")
			if file {
				return release
			}
		}
	}

	return ""
}

// HasModules tells whether the package has modules for release that the kernel has not refused.
func (e External) HasModules(release string) bool {
	return slices.Contains(e.Releases, release)
}

// Lacking are the packages of list that hold no modules that the kernel release loads.
func Lacking(list []External, release string) []External {
	return slices.DeleteFunc(slices.Clone(list), func(item External) bool {
		return item.HasModules(release)
	})
}

// Kernels are the kernels that the package holds modules for, the newest first, as "6.12.5-gentoo refused,
// 6.12.4-gentoo": the first one does not load them. Without modules left, they are "no kernel".
func (e External) Kernels() string {
	all := slices.Concat(e.Releases, e.Refused)
	newestFirst(all)

	for i, release := range all {
		if slices.Contains(e.Refused, release) {
			all[i] += " refused"
		}
	}

	return cmp.Or(strings.Join(all, ", "), "no kernel")
}

// String names the package with the kernels it holds modules for, as "=sys-kernel/driver-1 (6.12.4-gentoo)".
func (e External) String() string {
	return "=" + e.Package + " (" + e.Kernels() + ")"
}
