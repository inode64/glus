// Package kernelcmd implements "glus kernel".
package kernelcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/bootfiles"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/internal/installed"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/pkgdb"
)

const command = "glus kernel"

const usage = `usage: glus kernel [options] list|clean|modules

Lists the kernels of the system, or removes those it no longer needs: their files in /boot, as make install,
installkernel and the initramfs generators name them, their modules in /lib/modules, and the source trees of
/usr/src they were built from. A kernel is kept when it runs, is among the newest, has a file that a link of /boot
leads to, as vmlinuz and vmlinuz.old do, or was built from the sources that eselect kernel selects. One without its
image in /boot does not count among the newest, but stays when it is newer than one of them.

A path that a package installed, as the sources of gentoo-sources, the modules of gentoo-kernel-bin or those that
an external module such as nvidia-drivers put there, is left to its package: emerge --depclean removes it. A kernel
whose modules hold the files of a package is left whole.

modules tells the packages that build kernel modules out of the kernel's tree, as nvidia-drivers or DAHDI, with
the kernels they built them for, and those without them for the newest kernel, which boots next: emerge
@module-rebuild builds them. It is only for Gentoo.

On Debian and Ubuntu, the kernels of the linux-image packages, those of Proxmox VE included, are left to their
packages: apt-get autoremove, which glus clean runs, removes those that apt no longer keeps. clean removes the
kernels that no package installed, such as those built by hand. After it removes files of /boot, it tells how to
update the menu of the boot loader: update-grub, or proxmox-boot-tool refresh where Proxmox VE copies the kernels
to the boot partitions.

With -i, clean shows the kernels on a full-screen list: Enter tells their paths, Space keeps one that clean would
remove, and r removes the others after a y. The kernels that clean keeps stay whatever the keys. Without a
terminal, -i removes nothing and tells what clean would remove, as -p does.

Options:
  -p, --pretend      tell what clean would remove, and remove nothing
  -i, --interactive  choose on a full-screen list the kernels that clean removes
  -k, --keep N       keep the N newest kernels, 2 by default, besides the running one

Exit status: 0 done; 1 something could not be removed, or modules found a package without the modules of the
newest kernel; 2 usage errors; 3 incomplete: the system could not be read, fstab mounts /boot and it is not mounted,
or the EFI partition, which may hold the image of a kernel that /boot lacks, the kernels are entries of the boot
loader or EFI stubs, which clean leaves alone, or clean was stopped, which leaves the others.
`

const (
	listAction    = "list"
	cleanAction   = "clean"
	modulesAction = "modules"
	// defaultKeep is how many of the newest kernels are kept: the one just installed and the one before, to go
	// back to when it does not boot.
	defaultKeep = 2
	// exitFailed tells that something could not be removed.
	exitFailed = 1
	grubConfig = "/boot/grub/grub.cfg"
	// proxmoxBootUUIDs lists the boot partitions that proxmox-boot-tool copies the kernels to, when it does.
	proxmoxBootUUIDs = "/etc/kernel/proxmox-boot-uuids"
)

var (
	errArguments = errors.New("list or clean the kernels, or tell their modules")
	errKeep      = errors.New("--keep takes a number of kernels, 1 or more")
	// errInteractive refuses -i but with clean, and with -p: the list removes nothing until r.
	errInteractive = errors.New("-i goes with clean, without -p")
	// errNotMounted refuses to clean while /boot is not mounted: its kernels would not count, and their modules
	// would go.
	errNotMounted = errors.New("fstab mounts /boot, which is not mounted: mount /boot, so that its kernels count")
	errUnknown    = errors.New("fstab mounts /boot, and the mount table could not tell whether it is mounted")
	// errRunning refuses to clean without knowing which kernel runs: it could be one of those to remove.
	errRunning = errors.New(kernels.RunningFile + " does not tell the running kernel, which clean keeps")
	// errEntries refuses to clean the kernels that kernel-install installs as entries of the boot loader or as EFI
	// stubs.
	errEntries = errors.New("kernels boot from there, which clean does not tell: kernel-install removes them")
	// errPartition refuses to clean while a kernel to remove may have its image on an EFI partition not mounted.
	errPartition = errors.New("mount it, so that the kernels that boot from it count")
)

type options struct {
	// remove removes a path of the host, a file or a tree: tests make it fail.
	remove func(string) error
	// console opens the terminal of the full-screen list of -i; without it, -i tells what clean would remove.
	console func() (tui.Console, error)
	root    string
	// mountInfo is the mount table of the running system.
	mountInfo   string
	action      string
	keep        int
	pretend     bool
	interactive bool
}

// Run runs "glus kernel" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	if opts.interactive && tui.IsTerminal(stdout) {
		opts.console = tui.Opener()
	}

	return run(ctx, opts, stdout, stderr)
}

func parse(args []string) (*options, error) {
	opts := &options{
		remove: os.RemoveAll, console: nil, root: "/", mountInfo: fstab.MountInfo, action: "", keep: defaultKeep,
		pretend: false, interactive: false,
	}
	flags := cli.Flags(command)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.interactive, "i", false, "")
	flags.BoolVar(&opts.interactive, "interactive", false, "")
	flags.IntVar(&opts.keep, "k", defaultKeep, "")
	flags.IntVar(&opts.keep, "keep", defaultKeep, "")

	words, err := cli.ParseWords(flags, args)
	if err != nil {
		return nil, err
	}

	if len(words) != 1 || !slices.Contains([]string{listAction, cleanAction, modulesAction}, words[0]) {
		return nil, errArguments
	}

	if opts.keep < 1 {
		return nil, errKeep
	}

	opts.action = words[0]
	if opts.interactive && (opts.action != cleanAction || opts.pretend) {
		return nil, errInteractive
	}

	return opts, nil
}

// system is what glus kernel knows of the kernels of the system.
type system struct {
	root *fsroot.Root
	// index tells the package of a path, once own read it.
	index  *pkgdb.Index
	remove func(string) error
	// running is the release of the running kernel, or empty.
	running string
	// entries is a directory that holds entries of the boot loader or kernels that the firmware boots, or empty.
	entries string
	// partition is the mount point of an EFI partition that fstab mounts on demand and is not mounted, or empty.
	partition string
	// unread is what kept it from reading a directory that may hold what boots kernels, or nil.
	unread   error
	kernels  []kernels.Kernel
	database installed.Database
	mount    kernels.Mount
	// debian tells that the system is a Debian or an Ubuntu, whose apt removes the kernels of its packages.
	debian bool
}

func run(ctx context.Context, opts *options, stdout, stderr io.Writer) int {
	root, err := fsroot.New(opts.root)
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	sys, err := open(root, opts)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if opts.action == modulesAction {
		if sys.debian {
			return fail(stderr, errModulesDebian, cli.ExitUsage)
		}

		return sys.modules(ctx, sys.database.Portage, stdout, stderr)
	}

	err = sys.own(ctx)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if opts.action == listAction {
		return sys.list(stdout, opts.keep)
	}

	plans, err := sys.cleanable(opts.keep)
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	if opts.interactive {
		return sys.browse(ctx, opts, plans, stdout, stderr)
	}

	return sys.clean(ctx, opts, plans, stdout, stderr)
}

// open reads the kernels of the system at root, and opens the database of its packages.
func open(root *fsroot.Root, opts *options) (*system, error) {
	found, err := kernels.Find(root)
	if err != nil {
		return nil, err
	}

	database, err := installed.Open(root)
	if err != nil {
		return nil, err
	}

	// A directory that cannot be read counts as one of a partition that is not mounted.
	entries := ""
	boots, unread := bootfiles.Entries(root, bootfiles.EntryDirs()...)
	stubs, stubsErr := bootfiles.Stubs(root)

	boots = append(boots, stubs...)
	if len(boots) > 0 {
		entries = path.Dir(boots[0])
	}

	if unread == nil {
		unread = stubsErr
	}

	return &system{
		root: root, database: database, index: nil, kernels: found, running: kernels.Running(root),
		entries: entries, mount: kernels.BootMount(root, opts.mountInfo),
		remove: opts.remove, partition: unmountedPartition(root, opts.mountInfo), unread: unread,
		debian: database.Release.Family == distro.Debian,
	}, nil
}

// unmountedPartition is the mount point of an EFI partition that fstab mounts on demand and is not mounted, or empty.
func unmountedPartition(root *fsroot.Root, mountInfo string) string {
	for _, point := range []string{"/efi", "/boot/efi", "/boot/EFI"} {
		if errors.Is(fstab.Check(root, mountInfo, point), fstab.ErrNotMounted) {
			return point
		}
	}

	return ""
}

// own reads which paths the packages of the system installed.
func (s *system) own(ctx context.Context) error {
	var err error

	s.index, err = pkgdb.BuildIndex(ctx, s.database.Source, pkgdb.IndexOptions{StatePrefixes: nil})

	return err
}

// refuse tells why clean cannot tell the kernels that the system boots.
func (s *system) refuse() error {
	switch {
	case s.mount.Listed && !s.mount.Known:
		return errUnknown
	case s.mount.Listed && !s.mount.Mounted:
		return errNotMounted
	case s.entries != "":
		return fmt.Errorf("%s: %w", s.entries, errEntries)
	case s.running == "":
		return errRunning
	default:
		return nil
	}
}

// cleanable is what clean does with each kernel, or why it cannot tell the kernels that the system boots.
func (s *system) cleanable(keep int) ([]kernelPlan, error) {
	err := s.refuse()
	if err != nil {
		return nil, err
	}

	plans := s.plan(keep)
	release := s.unseen(plans)

	switch {
	case release == "":
		return plans, nil
	case s.partition != "":
		return nil, fmt.Errorf("%s has no image in %s, and %s, which fstab mounts, is not mounted: %w", release,
			bootfiles.Dir, s.partition, errPartition)
	default:
		return nil, s.elsewhere(release)
	}
}

// elsewhere tells that the kernel release may boot from a directory that could not be read.
func (s *system) elsewhere(release string) error {
	return fmt.Errorf("%s, without an image in %s, may boot from elsewhere: %w", release, bootfiles.Dir, s.unread)
}

// unseen is a kernel that clean would remove while its image may lie on the EFI partition that is not mounted, as
// that of a unified kernel, or in a directory that could not be read, or empty. GRUB alone uses them when /boot has the
// images.
func (s *system) unseen(plans []kernelPlan) string {
	if s.partition == "" && s.unread == nil {
		return ""
	}

	for _, plan := range plans {
		if plan.removes() && !slices.ContainsFunc(plan.paths, kernelPath.image) {
			return plan.release
		}
	}

	return ""
}

// countNewest counts the kernels, the newest first, that clean keeps for being new: keep of them, and on to the last of
// the keep newest with an image in /boot, which are there to go back to. Those without one in between may wait to be
// installed.
func (s *system) countNewest(keep int) int {
	count, images := keep, 0

	for position := range s.kernels {
		if images < keep && s.kernels[position].HasImage() {
			images++
			count = max(count, position+1)
		}
	}

	return count
}

// newReason is why clean keeps for being new the kernel at position, one of the first newest of the list, or empty.
func (s *system) newReason(position, newest, keep int) string {
	if position >= newest {
		return ""
	}

	if last := newest - 1; last < len(s.kernels) && s.kernels[last].HasImage() && !s.kernels[position].HasImage() {
		return "without its image in " + kernels.BootDir + ", but newer than " + s.kernels[last].Release
	}

	return "among the " + strconv.Itoa(keep) + " newest"
}

// reasons are why the kernel is kept, or none; newReason is that of being new, or empty.
func (s *system) reasons(item kernels.Kernel, newReason string) []string {
	var reasons []string

	if item.Release == s.running {
		reasons = append(reasons, "running")
	}

	if newReason != "" {
		reasons = append(reasons, newReason)
	}

	for _, link := range item.Links {
		reasons = append(reasons, path.Base(link)+" leads to it")
	}

	if item.Selected {
		reasons = append(reasons, "eselect kernel selects its sources")
	}

	return reasons
}

// owner is the package that installed the path, or several packages, or empty when none did.
func (s *system) owner(name string) string {
	owner, found := s.index.Lookup(name)

	switch {
	case !found:
		return ""
	case owner.Package == pkgdb.SeveralPackages:
		return "several packages"
	default:
		return s.index.Packages()[owner.Package].String()
	}
}

// paths are the paths of the kernel: its files of /boot, its modules and its sources.
func paths(item kernels.Kernel) []string {
	list := append([]string(nil), item.Boot...)

	for _, name := range []string{item.Modules, item.Sources} {
		if name != "" {
			list = append(list, name)
		}
	}

	return list
}

func fail(stderr io.Writer, err error, status int) int {
	return cli.Fail(stderr, command, err, status)
}

// removePath removes the path, a file or a tree, from the system.
func (s *system) removePath(name string) error {
	err := s.remove(s.root.Host(name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the kernel: %w", err)
	}

	return nil
}
