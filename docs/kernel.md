# glus kernel

`glus kernel` lists the kernels of the system, and removes those it no longer
needs: their files in `/boot`, their modules in `/lib/modules` and the source
trees of `/usr/src` they were built from. A kernel update leaves the old ones
behind, and `/boot` fills. On Debian and Ubuntu, it leaves the kernels of
packages to apt: see [Debian and Ubuntu](#debian-and-ubuntu).

```sh
glus kernel list          # the kernels, with their paths and what keeps them
glus kernel clean -p      # tell what clean would remove
glus kernel clean         # remove the kernels that nothing keeps
glus kernel clean -i      # choose them on a full-screen list
glus kernel clean -k 3    # keep the three newest
glus kernel modules       # the packages that build kernel modules, and for which kernels
```

## The kernels

A kernel is a release, as `uname -r` tells it, such as `6.12.58-gentoo`, and
the paths named after it:

* the files of `/boot` that `make install`, `installkernel`, `dracut`, `ugrd`
  and `genkernel` write: `vmlinuz-`, `kernel-`, `bzImage-`, `System.map-`,
  `config-`, `initramfs-` and `initrd-`, with the `.old` copies that
  `make install` keeps, and the unified kernel images that `installkernel`
  leaves there without an `EFI/Linux` directory, as
  `vmlinuz-6.12.58-gentoo.efi`, with their `-old.efi` copies. A file with one
  more suffix, such as the signature `vmlinuz-6.12.58-gentoo.sig` that GRUB
  checks, goes with its kernel, and so does one named after the version alone,
  such as a `kernel-6.12.58` copied by hand, when `6.12.58-gentoo` has no image
  of its own;
* its directory of `/lib/modules`; one that is not named after a release, such
  as `backup`, is not a kernel, and `clean` leaves it, as it does the rescue
  kernel that `dracut` keeps, `vmlinuz-0-rescue-…`;
* the source tree of `/usr/src` it was built from: the one that the `build`
  link of its modules leads to, or one whose build records its release in
  `include/config/kernel.release`.

```text
6.12.58-gentoo: kept: running, among the 2 newest, eselect kernel selects its sources
  /boot/System.map-6.12.58-gentoo (9.8M)
  /boot/config-6.12.58-gentoo (180.2K)
  /boot/vmlinuz-6.12.58-gentoo (12.1M)
  /lib/modules/6.12.58-gentoo (41.6M)
  /usr/src/linux-6.12.58-gentoo (2.5G), of sys-kernel/gentoo-sources-6.12.58
6.12.50-gentoo: kept: among the 2 newest, vmlinuz.old leads to it
  …
6.6.62-gentoo: clean removes it
  /boot/System.map-6.6.62-gentoo (8.9M)
  /boot/vmlinuz-6.6.62-gentoo (11.5M)
  /lib/modules/6.6.62-gentoo (38.0M)
  /usr/src/linux-6.6.62-gentoo (1.8G)
3 kernels; clean would remove 1 of them, 1.9G
```

A source tree that built several of the kernels removed counts once in the
total.

## What clean keeps

`clean` keeps a kernel:

* that runs;
* among the newest, two by default, or as many as `--keep` says: the one just
  installed and the one before, to go back to when it does not boot. One
  without its image in `/boot`, such as one built and not installed, or the
  initramfs that a removed one left, boots nothing: it does not count, but
  stays while it is newer than one of those. Without any image in `/boot`,
  every kernel counts;
* that a link of `/boot`, such as `vmlinuz` or `vmlinuz.old`, leads to; a link
  whose file is gone keeps none;
* built from the sources that `eselect kernel` selects, `/usr/src/linux`,
  which external modules build against.

It removes the paths of the others, but:

* a path that a package installed, as the sources of `gentoo-sources`, which
  `emerge --depclean` removes with the package;
* a path that a kernel it keeps uses as well, as a source tree that built two
  releases, or that holds the directory where one was built with `O=`, or that
  the `source` link of that directory leads to;
* a kernel whose modules hold the files of a package is left whole: those of
  `gentoo-kernel-bin` and the other distribution kernels, which their package
  removes, and those that an external module such as `nvidia-drivers` built
  for it, which `emerge @module-rebuild` builds for the selected kernel.

When it cannot remove a file of `/boot`, as when `/boot` is mounted read-only,
it leaves the rest of that kernel, which may still boot, and goes on with the
others. After it removes files of `/boot`, it tells to update the menu of GRUB,
when `/boot/grub/grub.cfg` exists: `grub-mkconfig -o /boot/grub/grub.cfg`.

`clean` refuses to run when `fstab` mounts `/boot` and it is not mounted, as
with `noauto`: the kernels of `/boot` would not count, and clean would remove
their modules. Mount `/boot` first. The same goes for an EFI partition, `/efi`,
`/boot/efi` or `/boot/EFI`, that `fstab` mounts and that is not mounted, when
clean would remove a kernel without an image in `/boot`: the partition may hold
it, as a unified kernel image. When it only holds GRUB, and `/boot` the images,
it may stay unmounted. The same goes for one of the directories below that cannot be
read. `clean` refuses as well when the boot loader has entries, in
`/boot/loader/entries`, `/efi/loader/entries`, `/boot/efi/loader/entries`, or
`EFI/Linux` under `/boot`, `/efi`, `/boot/efi` or `/boot/EFI`, and when one of
these holds kernels that the firmware boots without a boot loader, as
`EFI/Gentoo/kernel-6.12.58-gentoo.efi`: `kernel-install` installs those kernels
and removes them. `list` tells which directory and goes on. Nor does `clean` run
when `/proc/sys/kernel/osrelease` does not tell which kernel runs, as in a
chroot without `/proc`.

## Choosing on a full-screen list

With `-i` on a terminal, `clean` shows the kernels on a full-screen list,
newest first, rather than remove them at once, with what keeps each one or the
room that removing it frees:

```text
glus kernel clean  4 kernels  1 kernel to remove  running 7.3.8-gentoo  root /
kept    7.3.8-gentoo  running, among the 2 newest, eselect kernel selects its sources
kept    7.3.7-gentoo  among the 2 newest, eselect kernel selects its sources
kept    7.3.6-gentoo  eselect kernel selects its sources
remove  7.2.0-gentoo  72.4M
```

Enter tells the paths of a kernel, in red those that `clean` removes, with
their size and the package that installed them; a path that it leaves of a
kernel it removes says `left`. The kernels that `clean` keeps, and those it
leaves to a package, stay whatever the keys.

| Key | On the list | On the paths |
| --- | --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move | scroll |
| Enter, → | tell the paths | |
| n, p | | show the next or the previous kernel |
| Space, x | keep the kernel for this run, or take it back | the same |
| r | remove the kernels not kept, after a `y` | the same |
| q, Esc | quit, removing nothing | go back to the list |
| Ctrl-C | quit | quit |

`r` asks how many kernels it removes and how much room they free, and only `y`
removes them; a kernel kept on the list keeps as well the paths it shares, as
a source tree that built two releases, and `clean` tells it as `kept: chosen
on the list`. Then `clean` goes on as without `-i`, after it reads the system
again: it removes nothing that the list did not tell, as when a kernel was
installed meanwhile, or a link of `/boot` moved, and tells what stays for it as
`kept: changed since the list showed it`. With no kernel to remove, it shows no
list. Without a terminal, through a pipe or from cron, `-i` removes nothing and
tells what `clean` would remove, as `-p` does.

## External modules

`glus kernel modules` lists packages that inherit `linux-mod-r1` or `linux-mod`
and installed external modules. It shows the kernels for each package,
newest first. Check this list before rebooting into a new kernel.

Glus looks for regular files recorded in the package's `CONTENTS` under
`/lib/modules/RELEASE/` or `/usr/lib/modules/RELEASE/`. It recognizes `.ko`,
`.ko.gz`, `.ko.xz` and `.ko.zst`. It follows links to the recorded files.
Directories, dangling links and backup files such as `driver.ko.bak` do
not count. If all the recorded modules have disappeared, the package
appears with `no kernel`.

In this example, only the ZFS driver is available for the newest kernel.

```text
=sys-fs/zfs-kmod-2.3.4: 6.12.58-gentoo, 6.12.50-gentoo
=x11-drivers/nvidia-drivers-580.95.05: 6.12.50-gentoo; none for 6.12.58-gentoo, the newest kernel
2 packages build kernel modules; 1 without those of 6.12.58-gentoo: emerge @module-rebuild
```

A kernel is `refused` when it was built again after the modules, with options
that change its symbols: it does not load them, and the system boots without
the driver. `modules` compares the checksum that the modules record with that
of the kernel's own, which needs `CONFIG_MODVERSIONS` and modules that are not
compressed. Without them, it takes the modules as good.

The newest kernel is the newest with an image in `/boot`, the one that boots
next, or the newest of `/lib/modules` when `/boot` holds none. A package
without the modules of the running kernel, when a newer one is installed, is
told as well: the running kernel cannot load them, until the reboot. A package
built without modules, as `nvidia-drivers` with `USE=-modules`, does not count.
The exit status is 1 when a package has no modules for the newest kernel or
that kernel refuses them. A damaged `CONTENTS` record or a module path that
cannot be checked makes the scan incomplete (exit status 3).

On Gentoo, [`glus update --modules`](update.md#rebuilding-external-modules)
rebuilds the affected packages from source when `/usr/src/linux` selects the
sources of the newest kernel and the binary package policy permits a build.
On Debian and Ubuntu, DKMS handles external modules and this command is
unavailable.

## Debian and Ubuntu

On Debian and Ubuntu, the kernels of the `linux-image` packages, those of
Proxmox VE included, are left whole to their packages: their modules hold the
files of a package. `apt-get autoremove`, which `glus clean` runs, removes those
that apt no longer keeps, the running one and the newest two kept. `clean`
removes the kernels that no package installed, such as those built by hand, and
a kernel's `initrd.img` with them.

After it removes files of `/boot`, it tells to update the menu of the boot
loader: `proxmox-boot-tool refresh` when `/etc/kernel/proxmox-boot-uuids` lists
the boot partitions that Proxmox VE copies the kernels to, or else
`update-grub` when `/boot/grub/grub.cfg` exists.

```text
6.12.9-amd64: kept: running, among the 2 newest
6.12.8-amd64: kept: among the 2 newest
6.12.6-amd64: left to linux-image-6.12.6-amd64=6.12.6-1, whose files its modules hold
  /boot/System.map-6.12.6-amd64 (83), of linux-image-6.12.6-amd64=6.12.6-1
  /boot/config-6.12.6-amd64 (279.5K), of linux-image-6.12.6-amd64=6.12.6-1
  /boot/initrd.img-6.12.6-amd64 (71.2M)
  /boot/vmlinuz-6.12.6-amd64 (11.4M), of linux-image-6.12.6-amd64=6.12.6-1
  /lib/modules/6.12.6-amd64 (412M), of linux-image-6.12.6-amd64=6.12.6-1
```

## Options and exit status

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | tell what `clean` would remove, and remove nothing |
| `-i`, `--interactive` | choose on a [full-screen list](#choosing-on-a-full-screen-list) the kernels that `clean` removes |
| `-k N`, `--keep N` | keep the N newest kernels, 2 by default, besides the running one |

The exit status is 0 when done, 1 when something could not be removed, or
`modules` found a package without the modules of the newest kernel, 2 for usage
errors, and 3 when the system could not be read, or `clean` refused to
run or was stopped. Ctrl-C or a SIGTERM stops it at the next path: it tells what
it removed, and the kernel that it did not remove whole.

`glus doctor` tells when `/boot` is not mounted, or has no room for another
kernel, and points here; its `modules` check tells the packages without the
modules of the newest kernel.
