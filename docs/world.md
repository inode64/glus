# Selected packages: world

`glus world` checks `/var/lib/portage/world` and `world_sets` in Go, without
starting `emaint` or Python:

```sh
glus world                 # check, without writing
glus world --check --json  # findings and incomplete checks
glus world --fix           # repair invalid or uninstalled selections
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

Repair acquires the `world` and `world_sets` Portage locks before loading the
files. A busy lock, an unfinished merge, unreadable metadata or a stale cache
prevents changes. Replacements are atomic per file, preserve permissions and
ownership, and retain comments and the order of the remaining lines. Symbolic
links are read during a check but never replaced during repair. No repair is
made when the scan is cancelled.

`glus update` and `glus maintain` use `glus world --fix`; their pretend mode uses
`glus world --check`.

Exit statuses are **0** for a clean or fully repaired selection, **1** when
entries still need review, **2** for usage errors, and **3** for an incomplete
check or a failed repair. JSON findings distinguish `removable` from `removed`.
