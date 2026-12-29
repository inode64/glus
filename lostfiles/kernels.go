package lostfiles

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/bootfiles"
)

const (
	modulesDir = "/lib/modules"
	sourcesDir = "/usr/src"
	// runningRelease is read only when the tree is the running system.
	runningRelease = "/proc/sys/kernel/osrelease"
	// HintKernelBuild marks a kernel source tree that no installed kernel uses: the lost path stands for the
	// build outputs inside it, which "make clean" or removing the sources package would delete.
	HintKernelBuild = "kernel_build_outputs"
)

var (
	// imageName matches the name of an image in /boot, with a release or without one.
	imageName = regexp.MustCompile(`^(vmlinuz|vmlinux|kernel|bzImage)\w*([.-].*)?$`)
	// versionNumbers are the numbers that the release of a kernel starts with, two at least.
	versionNumbers = regexp.MustCompile(`\d+(\.\d+)+`)
)

// noteKernels prunes the modules and the build trees of the kernels the system can boot: the running one and
// those with an image in /boot, or all while bootImages cannot tell them. "make modules_install" and kernel builds
// leave these files unrecorded.
func (s *Scanner) noteKernels() {
	modules, err := s.cfg.Root.Realpath(modulesDir)
	if err != nil {
		return
	}

	releases, err := s.cfg.Root.ReadDir(modules)
	if err != nil {
		return
	}

	// The modules of every kernel share this directory, which no package may record.
	s.known[modules] = "modules directory of the kernels"

	running := s.runningRelease()
	images, known := s.bootImages(releases)

	for _, entry := range releases {
		// While the images of /boot do not tell every kernel, any may boot.
		release := entry.Name()
		if !entry.IsDir() || (known && release != running && !bootable(images, release)) {
			continue
		}

		dir := path.Join(modules, release)
		s.notePrunedDir(dir, "modules of installed kernel "+release)

		for _, link := range []string{"build", "source"} {
			tree, linkErr := s.cfg.Root.Realpath(path.Join(dir, link))
			if linkErr == nil {
				s.notePrunedDir(tree, "build tree of installed kernel "+release)
			}
		}
	}

	selected, err := s.cfg.Root.Realpath(path.Join(sourcesDir, "linux"))
	if err == nil {
		s.notePrunedDir(selected, "kernel sources selected by eselect kernel")
	}

	s.noteUnusedSources()
}

// noteUnusedSources marks the recorded kernel source trees that no installed kernel uses: a scan reports their
// build outputs as one path instead of thousands.
func (s *Scanner) noteUnusedSources() {
	sources, err := s.cfg.Root.Realpath(sourcesDir)
	if err != nil {
		return
	}

	entries, err := s.cfg.Root.ReadDir(sources)
	if err != nil {
		return
	}

	for _, entry := range entries {
		tree := path.Join(sources, entry.Name())
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "linux-") {
			continue
		}

		_, owned := s.index.Lookup(tree)
		if _, pruned := s.pruned[tree]; owned && !pruned {
			s.unusedSources[tree] = struct{}{}
		}
	}
}

func (s *Scanner) notePrunedDir(dir, reason string) {
	if _, noted := s.pruned[dir]; !noted {
		s.pruned[dir] = reason
	}
}

func (s *Scanner) runningRelease() string {
	if s.cfg.Root.Dir() != "/" {
		return ""
	}

	release, err := os.ReadFile(runningRelease)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(release))
}

// bootImages lists the kernel images in /boot, the entries of the boot loader and the kernels that the firmware boots,
// and tells whether they are all that may boot. They are not when /boot cannot be read, or holds an image whose name
// tells no release; when an entry names none of releases, those with modules, since an entry need not tell its release;
// nor when /boot has no image, or there are entries, and some directory of entries cannot be read: more kernels are
// then likely there. A tree without /boot has no images.
func (s *Scanner) bootImages(releases []fs.DirEntry) ([]string, bool) {
	if s.unread(bootfiles.Dir) {
		return nil, false
	}

	images, told := s.namedImages(releases)
	if !told {
		return nil, false
	}

	dirs := bootfiles.EntryDirs()
	readable := slices.DeleteFunc(slices.Clone(dirs), s.unread)
	entries, entriesErr := bootfiles.Entries(s.cfg.Root, readable...)
	stubs, stubsErr := bootfiles.Stubs(s.cfg.Root)
	entries = append(entries, stubs...)

	namesNone := func(entry string) bool {
		// kernel-install ends the name with the release, before .conf or .efi.
		name := strings.TrimSuffix(entry, path.Ext(entry))

		return !slices.ContainsFunc(releases, func(release fs.DirEntry) bool {
			return strings.HasSuffix(name, "-"+release.Name())
		})
	}

	switch {
	case slices.ContainsFunc(entries, namesNone):
		return nil, false
	case len(images) > 0 && len(entries) == 0:
		return images, true
	default:
		return append(images, entries...), entriesErr == nil && stubsErr == nil && len(readable) == len(dirs)
	}
}

// namedImages lists the kernel images in /boot, and tells whether it could be read and the name of each tells its
// release, as tellsRelease does with releases. The vmlinuz that "make install" writes without installkernel, or a
// bzImage copied by hand, boots any of them.
func (s *Scanner) namedImages(releases []fs.DirEntry) ([]string, bool) {
	files, err := s.cfg.Root.ReadDir(bootfiles.Dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}

	var images []string

	for _, file := range files {
		if file.Type().IsRegular() && imageName.MatchString(file.Name()) && !tellsRelease(file.Name(), releases) {
			return nil, false
		}

		if !file.IsDir() && bootfiles.IsImage(file.Name()) {
			images = append(images, file.Name())
		}
	}

	return images, true
}

// tellsRelease tells whether the name of an image tells the release of its kernel: it ends with one of releases, or
// holds the numbers of none. A kernel-6.6.13 copied by hand may boot 6.6.13-gentoo.
func tellsRelease(image string, releases []fs.DirEntry) bool {
	numbers := versionNumbers.FindString(image)
	if numbers == "" {
		return false
	}

	return slices.ContainsFunc(releases, func(release fs.DirEntry) bool {
		return bootable([]string{image}, release.Name())
	}) || !slices.ContainsFunc(releases, func(release fs.DirEntry) bool {
		rest, found := strings.CutPrefix(release.Name(), numbers)

		return found && strings.TrimLeft(rest, "0123456789") == rest
	})
}

// unread tells whether dir lies on a file system that is not there to read: one that a scan would not enter, as an
// automount point, or one of fstab that is not mounted, whose empty directory tells nothing.
func (s *Scanner) unread(dir string) bool {
	if fsroot.WithinAny(dir, s.absent...) {
		return true
	}

	// The root is the system itself, on whatever file system, as the overlay of a container.
	for name := range fsroot.Up(dir) {
		if fsType, mounted := s.mounts[name]; mounted && name != "/" {
			return !localFS(fsType)
		}
	}

	return false
}

// bootable reports whether an image names release: "kernel-6.6.13-gentoo" and "vmlinuz-6.6.13-gentoo.old" do,
// "kernel-6.6.135-gentoo" does not.
func bootable(images []string, release string) bool {
	for _, image := range images {
		_, rest, found := strings.Cut(image, "-"+release)
		if found && (rest == "" || strings.HasPrefix(rest, ".")) {
			return true
		}
	}

	return false
}

// summarizeBuild counts the paths no package records inside a recorded kernel source tree.
func (s *Scanner) summarizeBuild(ctx context.Context, tree string) *DirSummary {
	summary := &DirSummary{Newest: time.Time{}, Bytes: 0, Entries: 0, Partial: false}
	pending := []string{tree}

	for len(pending) > 0 && ctx.Err() == nil {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		entries, err := s.cfg.Root.ReadDir(dir)
		if err != nil {
			summary.Partial = true

			continue
		}

		for _, entry := range entries {
			name := path.Join(dir, entry.Name())

			_, owned := s.index.Lookup(name)

			switch {
			case owned && entry.IsDir():
				pending = append(pending, name)
			case owned:
			default:
				s.addLost(ctx, summary, name, entry)
			}
		}
	}

	return summary
}

// addLost adds a path no package records, and what it holds, to summary.
func (s *Scanner) addLost(ctx context.Context, summary *DirSummary, name string, entry os.DirEntry) {
	info, err := entry.Info()
	if err != nil {
		summary.Partial = true

		return
	}

	summary.add(info)

	if info.IsDir() {
		inner := s.summarize(ctx, name)
		summary.Entries += inner.Entries
		summary.Bytes += inner.Bytes
		summary.Partial = summary.Partial || inner.Partial

		if inner.Newest.After(summary.Newest) {
			summary.Newest = inner.Newest
		}
	}
}
