# glus kernel

`glus kernel` lists the kernels of the system, and removes those it no longer
needs: their files in `/boot`, their modules in `/lib/modules` and the source
trees of `/usr/src` they were built from. A kernel update leaves the old ones
behind, and `/boot` fills.

```sh
glus kernel list          # the kernels, with their paths and what keeps them
glus kernel clean -p      # tell what clean would remove
glus kernel clean         # remove the kernels that nothing keeps
glus kernel clean -k 3    # keep the three newest
```

## The kernels

A kernel is a release, as `uname -r` tells it, such as `6.12.58-gentoo`, and
the paths named after it:

* the files of `/boot` that `make install`, `installkernel`, `dracut`, `ugrd`
  and `genkernel` write: `vmlinuz-`, `kernel-`, `bzImage-`, `System.map-`,
  `config-`, `initramfs-` and `initrd-`, with the `.old` copies that
  `make install` keeps;
* its directory of `/lib/modules`;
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

## What clean keeps

`clean` keeps a kernel:

* that runs;
* among the newest, two by default, or as many as `--keep` says: the one just
  installed and the one before, to go back to when it does not boot;
* that a link of `/boot`, such as `vmlinuz` or `vmlinuz.old`, leads to;
* built from the sources that `eselect kernel` selects, `/usr/src/linux`,
  which external modules build against.

It removes the paths of the others, but:

* a path that a package installed, as the sources of `gentoo-sources`, which
  `emerge --depclean` removes with the package;
* a path that a kernel it keeps uses as well, as a source tree that built two
  releases;
* a kernel whose modules hold the files of a package is left whole: those of
  `gentoo-kernel-bin` and the other distribution kernels, which their package
  removes, and those that an external module such as `nvidia-drivers` built
  for it, which `emerge @module-rebuild` builds for the selected kernel.

After it removes files of `/boot`, it tells to update the menu of GRUB, when
`/boot/grub/grub.cfg` exists: `grub-mkconfig -o /boot/grub/grub.cfg`.

`clean` refuses to run when `fstab` mounts `/boot` and it is not mounted, as
with `noauto`: the kernels of `/boot` would not count, and clean would remove
their modules. Mount `/boot` first. It refuses as well when the boot loader has
entries, in `/boot/loader/entries`, `/efi/loader/entries`,
`/boot/efi/loader/entries`, or `EFI/Linux` under `/boot`, `/efi` or
`/boot/efi`: `kernel-install` installs those kernels and removes them. `list`
tells which directory and goes on.

## Options and exit status

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | tell what `clean` would remove, and remove nothing |
| `-k N`, `--keep N` | keep the N newest kernels, 2 by default, besides the running one |

The exit status is 0 when done, 1 when something could not be removed, 2 for
usage errors, and 3 when the system could not be read, or `clean` refused to
run.

`glus doctor` tells when `/boot` is not mounted, or has no room for another
kernel, and points here.
