# glus eclean

`glus eclean` removes the source archives and the binary packages that the
installed packages no longer need, as `eclean --deep` of gentoolkit does.

```sh
glus eclean distfiles          # remove the distfiles that nothing fetches
glus eclean -p packages        # list the binary packages it would remove
glus eclean -e keep packages   # read the exclusions from ./keep instead
```

`glus update --clean` and `glus clean` run it: with `distfiles`, and with
`packages` when the host uses binary packages or has clients (see
[clients.md](clients.md#removing-unused-packages)).

## What it removes

With `distfiles`, the files of `DISTDIR` that no installed version fetches.
The `SRC_URI` of each installed version is that of its ebuild in the
repository of highest priority that has it, with every USE conditional, else
that of the environment that Portage saved when it installed it. It also
removes the checkouts of `DISTDIR/git3-src` that no installed live package
keeps in its `EVCS_STORE_DIRS`. Links and directories other than those
checkouts stay.

With `packages`, the binary packages of `PKGDIR`, `.tbz2`, `.xpak` and
`.gpkg.tar`, that are not the build of an installed version: those of a
version that is not installed, and those of an installed version that were not
built at the same time, `BUILD_TIME`, as the installed one. The debug tarball
of each one, in `/usr/lib/debug/.tarball`, goes with it, and so does a package
that is not valid, whose metadata cannot be read. A directory that the
removal leaves empty goes too. `emaint binhost --fix` then brings the index,
`PKGDIR/Packages`, up to date.

It reads what each binary package is from the entry of the index for it, when
that entry was written for a file of its size and time, as Portage trusts it;
else from the metadata of the file.

A directory at the top of `PKGDIR` with an index of its own, as the tree of
another binary host copied there, is kept whole, with a warning: Portage
indexes none of its packages, which lie outside the directories of their
categories, and `eclean` does not see them either. So is a binary package
that the index does not describe, where Portage does not look for it: outside
the directory of its category, or under another name than its version.

## The exclusion file

`/etc/eclean/distfiles.exclude` and `/etc/eclean/packages.exclude` keep the
files of the packages that they name, one a line:

```text
# a comment
app-misc/foo        # this package
dev-util            # a category; dev-util/* too
!dev-util/spare     # a package of a kept category that goes all the same
^firmware-          # a distfile whose name starts with this
```

A line that names no category or package is a regular expression that keeps
the distfiles whose names it matches from their start. The distfiles of every
version of a kept package in the repositories stay, and so do those whose
names look like those of a kept package, as `eclean` keeps them. `-e FILE`
reads FILE instead of the file of the system.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | List what would be removed, and remove nothing. |
| `-e`, `--exclude-file FILE` | Read the exclusions from `FILE` instead. |

Each file removed is a line with its size, and a last line tells how many and
how much they freed. Exit status: 0 done; 1 something could not be removed, or
`emaint` failed; 2 usage errors; 3 incomplete: the system could not be read.

## Differences from eclean

* It always cleans as `eclean --deep` does; the options that `eclean` adds to
  that mode, such as `--time-limit` and `--fetch-restricted`, are not offered.
* A binary package of the gpkg format that the index does not describe is kept
  with a warning: its metadata is compressed, with zstd by default, which glus
  does not read. `emaint binhost --fix` adds it to the index.
* It cleans `PKGDIR` alone, and not the local caches that `binrepos.conf` may
  set for binary repositories.
* A category that the repositories do not list is not an error.
* It keeps the checkouts of every installed live package, also of one that has
  other `PROPERTIES` too, which `eclean` misses.
