# Selected packages: world

`glus world` checks `/var/lib/portage/world` and `world_sets` in Go, without
starting `emaint` or Python:

```sh
glus world                 # check, without writing
glus world --check --json  # findings and incomplete checks
glus world --fix           # repair invalid or uninstalled selections
glus world --redundant     # review redundant entries on a full-screen list in a terminal
glus world --fix --redundant --keep '^app-admin/'
glus world --root /mnt/system
```

Entries can include versions, slots, subslots and repositories. Static package
sets and the built-in sets are recognized. An unknown set, including a dynamic
set that requires Python, makes the check incomplete and prevents repairs.
As for Portage, the first word of a line is the entry, `world` holds packages and
`world_sets` holds sets: a set in `world`, or a package in `world_sets`, is told
as not selected, and retained.

By itself, `glus world --fix` retains installed packages whose ebuilds have
disappeared or become masked. They remain selected for future updates and
depclean. The command reports them for review. Visibility uses the on-disk
configuration, with the same [limitations as glus emerge](emerge.md#what-it-does-not-do).
Invalid atoms and selections without an installed match can be removed.

An ebuild without a current cache entry leaves the visibility of its selection
unknown, and the command says so. That happens in a repository without
`metadata/md5-cache` until Portage needs the metadata of that ebuild and caches
it, which `glus update --system` may never do, as it updates `@system` and
`@security` only. A missing cache entry does not prevent repairs. The ordinary
check uses `/var/db/pkg` to decide whether the package is installed. With
`--redundant`, glus also checks whether other entries keep the package
installed, even when its ebuild is missing or masked.

Repair acquires the `world` and `world_sets` Portage locks before loading the
files. A busy lock, an unfinished merge or unreadable metadata prevents
changes. Replacements are atomic per file, preserve permissions and
ownership, and retain comments and the order of the remaining lines. Symbolic
links are read during a check but never replaced during repair. No repair is
made when the scan is cancelled.

## Redundant entries

An entry of `world` is redundant when its package, the installed version that
`emerge --depclean` keeps for the entry, stays needed without it: something that
`@system`, `@profile`, the sets of `world_sets` or the rest of `world` pulls in
needs it at run time. That version is the highest that the entry matches, but
for one that is masked or whose ebuild is gone while another one stays. Such an
entry holds back nothing today, but it keeps the package after the packages that
need it are gone, and its line of the report hides the reason it was added.
To see which packages need each entry on a mounted system, run this check.
It prints the findings without opening the full-screen list or changing files.

```sh
glus world --redundant --no-interactive --root /mnt/system
```

In this example, two packages need `parted`. The selection of `chrony` stays
because it provides an enabled service.

```text
/var/lib/portage/world:19: sys-block/parted: redundant: needed by app-emulation/libvirt, sys-fs/udisks
/var/lib/portage/world:5: net-misc/chrony: redundant, kept: the service chronyd starts at boot; needed by virtual/base
```

The dependencies come from `/var/db/pkg`, reduced with the USE flags the package
was built with. As Portage's dynamic dependencies, those of the ebuild of the
same version in the repository the package came from replace them while its
metadata cache entry is current, but for the slots that the package was built
against, as `dev-db/postgresql:16/16=`. Of several versions that the atoms of a
package match, those that satisfy them all are enough. Only the run-time
dependencies count: `RDEPEND`, `PDEPEND` and `IDEPEND`. `emerge --depclean` also
keeps the build dependencies, but `emerge -uD @world` does not update them, so a
package that only they need would age without its entry. An any-of group pulls
in its alternative only when one alone is installed: with several, the one that
Portage keeps depends on the order it walks its graph. Blockers keep nothing.

The entries are taken out one at a time, in the order of the file, each with
those before it already out, so that two entries whose packages only need each
other do not both go. Glus marks a redundant entry as `kept` if a boot link
points to one of its files. It checks OpenRC runlevels under `/etc/runlevels`
and systemd directories ending in `.wants`, `.requires` or `.upholds` under
`/etc/systemd/system`.

To keep additional entries, pass `--keep REGEX` once per expression or set
`world_keep` in `glus.yml`. A match with any expression keeps the entry.

```yaml
world_keep:
  - ^app-admin/
  - ^sys-kernel/gentoo-kernel
```

If glus cannot read the boot links or determine whether a candidate owns an
enabled service, the check stops with status 3. For example, a truncated
`CONTENTS` file can hide the record for the service script.

```text
glus world: check boot services: net-misc/chrony-1: malformed CONTENTS line
```

With `--json`, look for the reason in `problems`. In this case even `--fix`
leaves both selection files untouched. Check the named package's records or
the reported path and repeat the check before trying a repair.

`glus world --fix --redundant` removes eligible entries as root and only on
the running system (`--root /`). Before it writes, it runs `emerge --pretend --depclean`
twice: with `world` as it is, and with `world` without the redundant entries,
bind-mounted over it in a mount namespace of its own, so that no other process
sees the change. When the second selects a package that the first does not,
the redundant entries stay, the command says why, and the other repairs go on.
A copy of `world` is kept first, as
`/var/lib/portage/world.before-redundant-YYYYMMDD-HHMMSS`.

## The full-screen list

Without `--fix`, when standard output is a terminal, `glus world --redundant`
shows the findings on a full-screen list rather than writing them, each with
whether `r` removes it:

```text
glus world  3 entries to review  2 to remove  root /
remove  app-misc/uninstalled  not installed
remove  dev-libs/lib  redundant: needed by app-misc/top
kept    net-misc/chrony  redundant, kept: the service chronyd starts at boot; needed by virtual/base
```

Enter tells where the entry is and who needs its package, one to a line; `n`
and `p` go to the next and previous entry. Space or `x` keeps an entry, or takes
it back into the removal, for this run alone: to keep it for good, use `--keep`
or `world_keep`. The entries that the options or a service keep, and those
retained for review, stay whatever the keys; when the line of one is redundant
as well, it has a row of its own for that, and `r` removes the line unless that
row is kept.

`r` closes the list and removes the others at once, as `--fix --redundant`
does: the review runs again, `emerge --pretend --depclean` checks `world`
without the redundant entries before any goes, a copy of `world` is kept when
one goes, and an entry that the list did not show is never removed. It removes entries of the
running system alone: with another `--root`, the list says so and removes
nothing.

| Key | On the list | On the details |
| --- | --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move | scroll |
| Enter, → | tell who needs the entry | |
| n, p | | show the next or the previous entry |
| Space, x | keep the entry, or take it back into the removal | the same |
| r | remove the entries not kept, at once | the same |
| q, Esc | quit | go back to the list |
| Ctrl-C | quit | quit |

Through a pipe, from cron or from a script, and with `--no-interactive` or
`--json`, glus writes the findings. When there is nothing to tell it shows no
list either. On quitting without `r`, it tells how many entries are left to
review.

## Use by other commands

`glus update` and `glus maintain` use `glus world --fix`; their pretend mode uses
`glus world --check`. Selections retained for review make them warn, and not
fail, as `emaint world` never failed them; an incomplete check or a failed
repair still fails them.

## Exit status

Exit statuses are **0** for a clean or fully repaired selection, **1** when
entries still need review, **2** for usage errors and **3** for an incomplete
check or a failed repair. Leaving a removable entry in place for one run
still calls for review. A service or a keep rule marks a redundant finding
as `kept`, which by itself does not cause status 1.

JSON findings distinguish `removable` from `removed` and flag redundant
entries with `redundant`. The report also includes `problems` for incomplete
checks or failed repairs, `warnings` for unreadable dependencies and the
`backup` path of the copy of `world`.
