# glus binpkg-check

`glus binpkg-check` checks the binary packages of `PKGDIR` against their index,
`PKGDIR/Packages`, as `emaint binhost --check` does, and changes nothing. A
binary host serves that index to its clients: an entry whose package is gone
makes them fetch a file that is not there, and a package that the index does not
describe is never offered.

```sh
glus binpkg-check              # the index against the files
glus binpkg-check --checksums  # also the checksums of each package
glus binpkg-check --json       # as one JSON object
```

```text
/var/cache/binpkgs/Packagesyvir9m17: neither a binary package nor the index
/var/cache/binpkgs/acct-group/dhcp-0-r3.tbz2: the index names it, but there is no such file
/var/cache/binpkgs/sys-apps/vgabios-0.6c.tbz2.10577: neither a binary package nor the index
glus binpkg-check: 3 problems in /var/cache/binpkgs, of 370 binary packages and 581 entries of the index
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
* `index`: no index while there are binary packages, or a `Packages.gz` that was
  not written with `Packages`, as Portage writes both;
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

The kind is in the JSON answer; the text tells the reason alone.

`emaint binhost --fix` brings the index up to date for `missing`, `unindexed`,
`outdated` and `index`, and `glus eclean packages` runs it after it removes
packages; it compares the size and the time of each package alone. A package whose
checksum fails is to be built again, as with `emerge --buildpkg --oneshot`.
The stray files, the misplaced packages and the nested trees are to be moved
or removed by hand. `glus eclean packages` removes the invalid ones.

A package and its entry go together when the entry has the path of the package,
as `PATH`, or its version followed by `.tbz2` without it; the size and time are
compared as `emaint` compares them, to the second.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Check the system mounted at `DIR` instead of `/`. |
| `--checksums` | Also compute the checksums that the index records, reading every package. |
| `--json` | Write one JSON object. |

With `--json`, the object has the `pkgdir`, the `problems`, each with its
`path` below `PKGDIR`, `kind` and `reason`, the `packages` and `entries`
checked, and the packages that could not be read, `unread`.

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
| 3 | Incomplete: some packages could not be read, for their checksums or to tell whether they are missing. |
