# Selected packages: world

`glus world` checks `/var/lib/portage/world` and `world_sets` in Go, without
starting `emaint` or Python:

```sh
glus world                 # check, without writing
glus world --check --json  # findings and incomplete checks
glus world --fix           # repair invalid or uninstalled selections
glus world --redundant     # also tell the entries that other packages need
glus world --fix --redundant --keep '^app-admin/'
glus world --root /mnt/system
```

Entries can include versions, slots, subslots and repositories. Static package
sets and the built-in sets are recognized. An unknown set, including a dynamic
set that requires Python, makes the check incomplete and prevents repairs.

Unlike `emaint world --fix`, repair retains installed packages whose ebuilds
have disappeared or become masked. They remain selected for future updates and
depclean; the command reports them for review. Visibility uses the on-disk
configuration, with the same [limitations as glus emerge](emerge.md#what-it-does-not-do).
Invalid atoms and selections without an installed match can be removed.

An ebuild without a current cache entry leaves the visibility of its selection
unknown, and the command says so. That happens in a repository without
`metadata/md5-cache` until Portage needs the metadata of that ebuild and caches
it, which `glus update --system` may never do, as it updates `@system` and
`@security` only. It does not stop the repairs: the selection is installed, so
it is retained whatever its visibility, and whether an entry can be removed is
decided by `/var/db/pkg` alone.

Repair acquires the `world` and `world_sets` Portage locks before loading the
files. A busy lock, an unfinished merge or unreadable metadata prevents
changes. Replacements are atomic per file, preserve permissions and
ownership, and retain comments and the order of the remaining lines. Symbolic
links are read during a check but never replaced during repair. No repair is
made when the scan is cancelled.

## Redundant entries

An entry of `world` is redundant when its package, the highest installed
version that the entry matches (the one that `emerge --depclean` keeps), stays
needed without it: something that `@system`, `@profile`, the sets of
`world_sets` or the rest of `world` pulls in needs it at run time. Such an entry
holds back nothing today, but it keeps the package after the packages that
need it are gone, and its line of the report hides the reason it was added.
`glus world --redundant` tells them, with what needs each one:

```text
/var/lib/portage/world:19: sys-block/parted: redundant: needed by app-emulation/libvirt, sys-fs/udisks
/var/lib/portage/world:5: net-misc/chrony: redundant, kept: the service chronyd starts at boot; needed by virtual/base
```

The dependencies come from `/var/db/pkg`, reduced with the USE flags the
package was built with. As Portage's dynamic dependencies, those of the ebuild
of the same version in the repository the package came from replace them while
its metadata cache entry is current. Only the run-time dependencies count:
`RDEPEND`, `PDEPEND` and `IDEPEND`. `emerge --depclean` also keeps the build
dependencies, but `emerge -uD @world` does not update them, so a package that
only they need would age without its entry. An any-of group pulls in its
alternative only when one alone is installed: with several, the one that Portage
keeps depends on the order it walks its graph. Blockers keep nothing.

The entries are taken out one at a time, in the order of the file, each with
those before it already out, so that two entries whose packages only need each
other do not both go. An entry stays, and is told as kept, when its package
starts a service at boot (a link of `/etc/runlevels` or of the `.wants` and
`.requires` directories of `/etc/systemd/system` leads to one of its files), or
when a regular expression of `--keep`, which can be repeated, or of `world_keep`
in `glus.yml` matches it:

```yaml
world_keep:
  - ^app-admin/
  - ^sys-kernel/gentoo-kernel
```

`glus world --fix --redundant` removes them, as root and only on the running
system (`--root /`). Before it writes, it runs `emerge --pretend --depclean`
twice: with `world` as it is, and with `world` without the redundant entries,
bind-mounted over it in a mount namespace of its own, so that no other process
sees the change. When the second selects a package that the first does not,
the redundant entries stay, the command says why, and the other repairs go on.
A copy of `world` is kept first, as
`/var/lib/portage/world.before-redundant-YYYYMMDD-HHMMSS`.

## Use by other commands

`glus update` and `glus maintain` use `glus world --fix`; their pretend mode uses
`glus world --check`. Selections retained for review make them warn, and not
fail, as `emaint world` never failed them; an incomplete check or a failed
repair still fails them.

## Exit status

Exit statuses are **0** for a clean or fully repaired selection, **1** when
entries still need review, **2** for usage errors, and **3** for an incomplete
check or a failed repair. JSON findings distinguish `removable` from `removed`,
and mark the redundant entries with `redundant`, and those kept with `kept`; a
kept entry does not need review. The JSON report also holds the `warnings` of
dependencies that could not be read, and the `backup` copy of `world`.
