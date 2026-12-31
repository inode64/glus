# glus binpkg-check

`glus binpkg-check` checks the binary packages of `PKGDIR` against their index,
`PKGDIR/Packages`, as `emaint binhost --check` does, and changes nothing. A
binary host serves that index to its clients: an entry whose package is gone
makes them fetch a file that is not there, and a package that the index does not
describe is never offered.

```sh
glus binpkg-check              # the index against the files
glus binpkg-check --checksums  # also verify recorded checksums when size and time match
glus binpkg-check --json       # as one JSON object
```

For example, one of two indexed packages is missing and two temporary files
remain. The command exits with 1. The first three lines go to standard output
and the last two to standard error.

```text
/var/cache/binpkgs/Packagesyvir9m17: neither a binary package nor the index
/var/cache/binpkgs/acct-group/dhcp-0-r3.tbz2: the index names it, but there is no such file
/var/cache/binpkgs/sys-apps/vgabios-0.6c.tbz2.10577: neither a binary package nor the index
glus binpkg-check: 3 problems in /var/cache/binpkgs, of 1 binary package and 2 entries of the index
glus binpkg-check: emaint binhost --fix brings the index up to date
```

## What it tells

* `missing`: an entry of the index whose binary package is gone, as when
  someone removed the file by hand;
* `unindexed`: a binary package that the index does not describe;
* `invalid`: a binary package that the index does not describe and that is not
  whole, as one that a full disk cut: Portage does not index it. One of the
  gpkg format is told as `unindexed`, as glus does not read it;
* `outdated`: a binary package that the index describes with another size or
  time: the file changed after Portage wrote the index;
* `checksum`, with `--checksums`: a binary package whose MD5, SHA1, SHA256 or
  SHA512 is not the one that its entry records;
* `index`: `Packages` is missing while binary packages or `Packages.gz` exist,
  or the modification times of the two indexes differ when compared to the
  second;
* `stray`: a file that is neither a binary package nor the index, as the
  temporary copy of an index that was not written whole, a download that did
  not end, or a package that failed its checksum when it was fetched;
* `misplaced`: a binary package that the index does not describe, where Portage
  does not look for it: outside the directory of its category, or under another
  name than its version. Without an entry of the index, Portage takes
  `cat/pkg-1.tbz2`, or `All/pkg-1.tbz2` of old, and `cat/pkg/pkg-1-2.xpak` with
  a build id, and leaves the others out;
* `nested`: a directory at the top of `PKGDIR` with an index of its own, as the
  tree of another binary host copied there. It is told once, with the number
  of binary packages it holds, and what it holds is not checked: Portage looks
  for a binary package in the directory of its category, and indexes none of
  them.

The JSON answer includes the kind and reason. Text output gives the reason
and escapes control characters in both the path and the reason.

`emaint binhost --fix` brings the index up to date for `missing`, `unindexed`,
`outdated` and `index`, and `glus eclean packages` runs it after it removes
packages; it compares the size and the time of each package alone. A package whose
checksum fails is to be built again, as with `emerge --buildpkg --oneshot`.
The stray files, the misplaced packages and the nested trees are to be moved
or removed by hand. `glus eclean packages` removes the invalid ones.

A package and its entry go together when the entry has the path of the package,
as `PATH`, or its version followed by `.tbz2` without it; the size and time are
compared as `emaint` compares them, to the second. Glus follows symbolic links
to `Packages` and `Packages.gz` within the selected root. The package scan
counts regular files and skips symbolic links below `PKGDIR`.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Check the system mounted at `DIR` instead of `/`. |
| `--checksums` | Verify recorded checksums for packages whose size and modification time match the index. |
| `--json` | Write one JSON object. |

With `--json`, each item in `problems` has a `path` relative to `pkgdir`, a
`kind` and a `reason`. The `packages` count excludes packages in nested trees.
The `entries` count includes all records read from the main index, including
those under a nested tree. Those records do not produce extra `missing` reports.

## When the check is incomplete

Check the exit status even when `problems` is empty. Suppose the index on a
mounted system lists one package and glus cannot list its category directory.

```sh
glus binpkg-check --root /mnt/gentoo --json
```

The command exits with 3. Here is the result formatted for readability.

```json
{
  "pkgdir": "/var/cache/binpkgs",
  "problems": [],
  "unread": ["app-misc/foo-1.tbz2: readdir /var/cache/binpkgs/app-misc: permission denied"],
  "packages": 0,
  "entries": 1
}
```

`unread` names the affected entries or the directory itself if the index
lists no packages under it. It also reports errors reading package metadata
or checksums. Confirmed problems elsewhere still appear in `problems`.
Restore access and repeat the check before deciding whether to repair the index.

## Against emaint

On a system whose index named 211 packages that were gone, `glus binpkg-check`
and `emaint binhost --check` told the same 211. Besides, `glus binpkg-check`
tells the stray files, which `emaint` does not look at, and with `--checksums`
the packages that changed since they were indexed. `emaint` also tells a
`Packages.gz` that `FEATURES` does not ask for, with `compress-index`;
`glus binpkg-check` does not read `FEATURES` for that.

When `PKGDIR` lies on an entry of `/etc/fstab` with `noauto` that is not
mounted, such as a `/usr/portage` shared over NFS that `glus update` mounts
only while it runs, `glus binpkg-check` stops with status 2 and names the mount
point: below it lies an empty directory or an old copy, not the tree. Entries
without `noauto` are mounted when the system boots, and are not checked.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Nothing to fix. |
| 1 | Some problems. |
| 2 | Usage or configuration errors, such as a `PKGDIR` or an index that cannot be read, or a `PKGDIR` not mounted. |
| 3 | Some packages or directories could not be checked. This takes precedence over status 1. |
