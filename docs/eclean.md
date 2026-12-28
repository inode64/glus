# glus eclean

`glus eclean` removes the source archives and the binary packages that the
installed packages no longer need, as `eclean --deep` of gentoolkit does.

```sh
glus eclean distfiles          # remove the distfiles that nothing fetches
glus eclean -p packages        # list the binary packages it would remove
glus eclean -i distfiles       # choose on a full-screen list what goes
glus eclean -e keep packages   # read the exclusions from ./keep instead
```

`glus update --clean` and `glus clean` run it: with `distfiles`, and with
`packages` when the host uses binary packages or has clients (see
[clients.md](clients.md#removing-unused-packages)).

## What it removes

With `distfiles`, the files of `DISTDIR` that no installed version fetches.
The `SRC_URI` of each installed version is that of its ebuild in the
repository of highest priority that has it, with every USE conditional, else
that of the environment that Portage saved when it installed it. When a
repository keeps no metadata of that ebuild, or those of another content of
it, the distfiles that the environment names stay too. It also removes the
checkouts of `DISTDIR/git3-src` that no installed live package names in its
`EVCS_STORE_DIRS`, wherever `DISTDIR` was when it was installed. Links and
directories other than those checkouts stay.

With `packages`, the binary packages of `PKGDIR`, `.tbz2`, `.xpak` and
`.gpkg.tar`, that are not the build of an installed version: those of a
version that is not installed, and those of an installed version that were not
built at the same time, `BUILD_TIME`, as the installed one; all those of an
installed version without that time stay. The debug tarball of each one, in
`/usr/lib/debug/.tarball`, goes with it, and so does a package that is not
valid, without the metadata of one. A package that cannot be read, as for an
error of the disk, stays with a warning. A directory that the removal leaves
empty goes too. `emaint binhost --fix` then brings the index,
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
files of the packages that they name, one a line. A comment is a line of its
own:

```text
# this package
app-misc/foo
# a category; dev-util/* too
dev-util
# a package of a kept category that goes all the same
!dev-util/spare
# a distfile
gtk+-2.24.tar.xz
# the distfiles whose names start with this
^firmware-
```

A category without a dash in its name needs the `/*`, as `local/*`, except
`virtual`. A line that names no category or package keeps the distfile of that
name, and is also a regular expression that keeps those whose names it matches
from their start. The distfiles of every version of a kept package in the
repositories stay, and so do those whose names look like those of a kept
package, as `eclean` keeps them. `-e FILE` reads FILE instead of the file of
the system.

## The full-screen list

With `-i`, what would be removed shows on a full-screen list, the largest
first, each file with its size and whether `r` removes it:

```text
glus eclean distfiles  233 files, 17.6G  231 to remove, 16.4G  sorted by size  root /
remove       1.1G  PhpStorm-2026.3.0.1.tar.gz
keep       105.1M  llvm-project-21.1.8.src.tar.xz
excluded    99.5M  node-v24.12.0.tar.xz
```

| Key | On the list |
| --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move |
| Space, x | keep the file for this run, or take it back into the removal |
| a | keep it for good: add a line to the exclusion file |
| s | sort by size or by name |
| r | remove the files not kept, after a `y` |
| q, Esc, Ctrl-C | quit, and remove nothing |

`a` adds a line to the exclusion file, or to that of `-e` when it is given,
and creates `/etc/eclean` when it lacks it: for a distfile, its name as a
regular expression, such as `PhpStorm-2026\.3\.0\.1\.tar\.gz$`, which keeps it
alone; for a binary package or its debug tarball, its package, such as
`app-misc/foo`, which keeps the others of the package too. The checkouts of
`git3-src`, the files that are not valid binary packages, and a distfile whose
name starts with `#`, as a comment does, have no such line. On quitting, glus
tells each line it added.

`r` asks before it removes: the files go, each told with its size as without
`-i`, and `emaint binhost --fix` follows for binary packages. It reads the
system again first, and leaves a file that something needs by then, as the
package of a version installed while the list showed, told as `left: changed
since the list showed it`. Without a terminal, `-i` removes nothing and lists
what would go, as `-p` does; `-i` and `-p` do not go together.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | List what would be removed, and remove nothing. |
| `-i`, `--interactive` | Choose on a full-screen list what is removed. |
| `-e`, `--exclude-file FILE` | Read the exclusions from `FILE` instead, and add those of `-i` to it. |

Each file removed is a line with its size, and a last line tells how many and
how much they freed. Exit status: 0 done; 1 something could not be removed, or
`emaint` failed; 2 usage errors; 3 incomplete: the system could not be read, or
the run was stopped. Ctrl-C or a SIGTERM leaves the files that it did not reach;
what it removed is told, and goes out of the index of `PKGDIR` all the same.

When `DISTDIR`, `PKGDIR` or, for the distfiles, a repository lies on an entry
of `/etc/fstab` with `noauto` that is not mounted, such as a `/usr/portage`
shared over NFS that `glus update` mounts only while it runs, `glus eclean`
stops with status 3, names the mount point and removes nothing: below it lies
an empty directory or an old copy, not the tree.

## Differences from eclean

* It always cleans as `eclean --deep` does; the options that `eclean` adds to
  that mode, such as `--time-limit` and `--fetch-restricted`, are not offered.
* A binary package of the gpkg format that the index does not describe is kept
  with a warning: its metadata is compressed, with zstd by default, which glus
  does not read. `emaint binhost --fix` adds it to the index.
* It cleans `PKGDIR` alone, and not the local caches that `binrepos.conf` may
  set for binary repositories.
* When it cannot read what an installed package fetched, as with a damaged
  `environment.bz2`, it names the package and removes no distfile, as any may
  be of that package. `eclean` goes on without it.
* The regular expressions of the exclusion file are those of Go. It has no
  `(?!…)`, `(?<=…)` or `\1`: a line with one of them for the distfiles is an
  error, and nothing is removed.
* A category that the repositories do not list is not an error. `virtual`, and
  one of an overlay without a dash in its name, written as `local/*`, keep
  their packages, where `eclean` only reads a regular expression.
* It reads the `SRC_URI` that bash 5.3 saves as `$'\n\thttps://…'` in the
  environment of an installed version, as when the ebuild spreads it over
  lines. `eclean` does not, and removes the distfiles of that version once no
  repository has its ebuild.
* It keeps the checkouts of every installed live package, also of one that has
  other `PROPERTIES` too, or when `DISTDIR` is a link, which `eclean` misses.
