# glus qcheck

`glus qcheck` checks that the files of the installed packages are as Portage
recorded them, as `qcheck` of portage-utils does. When it merges a package,
Portage records each path it installs in the package's `CONTENTS`, below
`/var/db/pkg`: its kind, and for a file its MD5 checksum and modification time,
for a link its target. `glus qcheck` compares each record with the system.

```sh
glus qcheck                          # every installed package
glus qcheck openssh sys-apps/portage # these packages alone
glus qcheck --no-checksum            # without reading the files, much faster
glus qcheck --protected              # also the configuration files
```

## What differs

Each path that differs is a line, with its package and what differs:

```text
sys-apps/foo-1.2: /usr/bin/foo: content changed
sys-apps/foo-1.2: /usr/share/foo/foo.conf.example: modification time changed
sys-apps/foo-1.2: /usr/lib64/libfoo.so: links to libfoo.so.2, not libfoo.so.1
sys-apps/foo-1.2: /usr/share/foo/data: a directory, not a file
sys-kernel/gentoo-sources-7.2.0: /usr/src/linux-7.2.0-gentoo: missing, with 101062 paths recorded below it
```

* `missing`: nothing is at the path. A missing directory stands for the paths
  recorded below it, which are missing with it.
* `content changed`: the checksum of the file differs. The modification time is
  not told then.
* `modification time changed`: the file holds what was installed, but was
  written again, as by a tool that regenerates it.
* `links to …, not …`: the link points elsewhere.
* `a directory, not a file` and the like: another kind of file is at the path.

A summary follows on standard error:

```text
glus qcheck: 98213 paths of 412 packages checked, 1 path of 1 package differs, 806 paths below CONFIG_PROTECT left out
```

Portage records no sizes, permissions or owners of the files, so none of them
is checked.

## Configuration files

The paths below `CONFIG_PROTECT` are left out, as they are there to be edited:
those Portage does not overwrite, but installs the new version next to, for
`glus etc-update`. The paths below `CONFIG_PROTECT_MASK` are checked, unless a
path of `CONFIG_PROTECT` covers them more closely, as Portage decides.
`--protected` checks them all. This matches `qcheck -P`.

When the profile lies on an entry of `/etc/fstab` with `noauto` that is not
mounted, such as a `/usr/portage` shared over NFS that `glus update` mounts only
while it runs, `glus qcheck` stops with status 2 and names the mount point:
without the profile, it cannot tell `CONFIG_PROTECT`. `--protected` does not
need it.

## Differences that are expected

Some packages install a file that a program writes again for the system after
the update, such as the module caches of GLib, GTK+ and gdk-pixbuf that their
`pkg_postinst` builds. The [rules of `glus lostfiles`](lostfiles.md#rules) list
those files, because they are expected where no package records them too, so a
file that an active rule covers is not reported when its content or its
modification time changed; one that is missing or of another kind still is.
The rules come from the same places as for `glus lostfiles`: those shipped with
glus and those of `/etc/portage/lostfiles.rules` (or `/etc/glus/lostfiles.rules`
on Debian and Ubuntu), with their conditions and
[version macros](lostfiles.md#format) evaluated for the system. `--no-rules`
reports those files too.

Kernel sources appear changed once patched, and missing once removed by hand.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Check the system mounted at `DIR` instead of `/`. |
| `--protected` | Also check the paths below `CONFIG_PROTECT`. |
| `--no-checksum` | Compare no checksums, which reads no files. |
| `--no-mtime` | Compare no modification times. |
| `--no-rules` | Also report the changed files that the rules of `glus lostfiles` expect. |

`PACKAGE` is an atom, such as `sys-apps/portage`, `portage` or
`>=sys-apps/portage-3.0`. A name without a category matches the packages of
that name in any category, also with a version, as `>=portage-3.0`.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Every path is as recorded. |
| 1 | Some paths differ. |
| 2 | Usage or configuration errors, a rule file that cannot be read, or an atom that matches no installed package. |
| 3 | Incomplete: a package or a file could not be read, or the check was interrupted; standard error tells which. |

## In the maintenance run

`glus update` and `glus maintain` run `glus qcheck` after `glus revdep`, or
`apt-get check` on Debian and Ubuntu, when
`--qcheck` or `qcheck: true` is set and `--check` is on, which is the default,
and not while pretending. `--no-check` or `check: false` leaves it out even
with `qcheck: true`. A difference fails the step, as `qcheck -B -P` did before.

## Debian and Ubuntu

On Debian and Ubuntu, as `/etc/os-release` tells, `glus qcheck` compares the
files with what dpkg recorded, as `dpkg --verify` does: the list of the paths
of each package and the MD5 checksums of its `md5sums` file, below
`/var/lib/dpkg/info`. dpkg records no modification times, sizes, owners or link
targets, so `glus qcheck` verifies that each path exists with its recorded kind
(for parent directories and checksummed files) and compares the MD5 checksum of
each file listed in `md5sums`.

```sh
glus qcheck                      # every installed package
glus qcheck openssh-server 'linux-image-*' libc6:i386
glus qcheck --protected bash     # also its configuration files
```

The configuration files of the packages, their `Conffiles`, are left out, as
`CONFIG_PROTECT` is on Gentoo; `--protected` checks them. The paths that the
`path-exclude` filters of `/etc/dpkg/dpkg.cfg.d` kept from being installed,
such as the manuals in Ubuntu's container images, are always left out: dpkg
never installed them. The files that a diversion moved are checked where they
went.

```text
glus qcheck: 41390 paths of 512 packages checked, 1206 paths of configuration files or filtered out by dpkg left out
```

Some packages have no `md5sums`, and their files are checked by their kind
alone; the summary then ends with how many, as in
`12 files of 2 packages without a recorded checksum`.

`PACKAGE` is a package name, which may hold the wildcards of the shell and end
in `:ARCH`, as `libc6:i386`, to choose the package of one architecture.
A difference reads as on Gentoo, with the package as apt names it, followed by
`=` and its version: `coreutils=9.7-3: /usr/bin/ls: content changed`.

## Differences from qcheck

`glus qcheck` also tells a link whose target changed and another kind of file
at a path, which `qcheck` takes as good, and a missing FIFO, which `qcheck` does
not check. It reads the packages in parallel, several times faster. It does not
update `CONTENTS` (`qcheck -u`), take prelinked files into account (`-p`), or
skip paths by a regular expression (`-s`).
