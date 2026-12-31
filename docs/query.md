# glus query

The [MCP query tool](mcp.md#query) exposes the same questions and validates
their arguments with the CLI parser. Use `target` for one package or path,
`packages` for several package filters, and `type` for `files --type`.

`glus query` tells what the database of installed packages, `/var/db/pkg`,
records, as `equery` and the applets of portage-utils do, without running
Portage: installed versions, slots and repositories, which package records a
path, which packages depend on a package, which paths a package recorded, how
much the packages take, and which USE flags a package was built with. On
Debian and Ubuntu, it reads [the database of dpkg](#debian-and-ubuntu).

```sh
glus query belongs /usr/bin/emerge /bin/sh # the packages that record each path
glus query depends dev-libs/openssl        # the packages that depend on it
glus query files zlib                      # the paths that zlib recorded
glus query files --type obj,sym openssh    # its files and links, without directories
glus query list                           # all installed versions, slots and repositories
glus query list 'dev-python/*'             # installed packages in a category
glus query list 'dev-lang/python:3.14'     # one slot
glus query list '*/*::gentoo' --json       # packages from one repository
glus query size | head                     # the largest packages
glus query size gcc llvm-core/llvm         # how much these take
glus query uses sys-apps/portage           # the USE flags it was built with
glus query uses --json portage             # the same, as JSON
```

## belongs

`glus query belongs PATH...` writes a line for each package that records a
path, as `equery belongs` and `qfile` do:

```text
sys-apps/portage-3.0.83-r1: /usr/bin/emerge
sys-libs/glibc-2.43-r4: /usr/lib64/libc.so.6 (obj /lib64/libc.so.6)
dev-libs/foo-1: /usr/lib64/libbar.so.1 (target of sym /usr/lib64/libfoo.so -> libbar.so.1)
dev-lang/foo-1: /usr/libexec/foo (directory above obj /usr/libexec/foo/helper)
```

`PATH` is absolute. The links in the directories it goes through are followed,
as Portage followed them when it merged the package: on a merged-usr system,
`/usr/lib64/libc.so.6` finds the package that recorded `/lib64/libc.so.6`, and
`/bin/sh` the one that recorded `/usr/bin/sh`. Between parentheses, the entry
of `CONTENTS` that records the path, when it is not the path itself:

* an entry for the path under another name, through a link in its directories;
* a symbolic link whose target is the path: `target of sym …`;
* an entry below the path, of a package that records no entry for the
  directory itself: `directory above …`.

For each package the strongest claim is told: the entry for the path, then the
target of a link, then a directory above an entry. A path that no package
records is told on standard error, and so is a package whose `CONTENTS` holds
lines that cannot be read, which may record it: the answer is incomplete then.
The database is read once for every path.

## depends

`glus query depends PACKAGE...` writes the installed packages that depend on
each package, as `equery depends` does: a line for each atom of their
dependencies that names one of the packages, with the variables that hold it:

```text
app-admin/sudo-1.9.17_p2-r1: dev-libs/openssl:0/3= (DEPEND, RDEPEND)
app-arch/libarchive-3.8.11: dev-libs/openssl:0/3=[abi_x86_64(-)] (DEPEND, RDEPEND)
x11-drivers/nvidia-drivers-595.112.07-r2: dev-libs/openssl:0/3 (RDEPEND in || ( ))
```

The dependencies are those that each package recorded when it was built, in
`DEPEND`, `RDEPEND`, `PDEPEND`, `BDEPEND` and `IDEPEND`, with the conditions on
its USE flags resolved. `in || ( )` marks an atom of a group that another of its
members can satisfy: that package does not need this one if it has another.
Blockers do not count, and neither does a sub-slot: the one before `=` is the
sub-slot that the package was built against, and a package built against an
older one still depends on the package, until it is rebuilt against the new
one.

Unlike `equery depends`, a dependency under a USE flag that the package was
built without does not count: built without `tls-compression`, `openssl` does
not depend on `zlib`. The dependencies of a virtual package are its own:
`depends sys-libs/zlib` tells `virtual/zlib`, not the packages that depend on
`virtual/zlib`.

A package that no installed package depends on is told on standard error, and
the exit status is 1, so a script can tell whether something needs it.

## files

`glus query files PACKAGE...` writes the paths that each package recorded,
sorted, with the target of a symbolic link after ` -> `, as `equery files` and
`qlist` do. `--type` lists only some kinds of path, separated by commas: `dir`
for directories, `obj` for files, `sym` for symbolic links, `dev` for devices
and `fif` for FIFOs.

## list

`glus query list [PACKAGE...]` lists installed packages, one line per version,
in category and package order. With no filter it lists them all; otherwise it
accepts names, full atoms and quoted wildcards, including version, slot and
repository restrictions. Overlapping filters do not duplicate packages.

```text
app-shells/bash-5.3:0::gentoo
dev-lang/python-3.14.2:3.14::gentoo
dev-libs/openssl-3.5.9:0/3::gentoo
```

Each line contains `category/package-version:slot::repository`, with a sub-slot
when recorded. Unknown slots or repositories are omitted. Only the installed
package database is needed; repository trees and ebuild metadata are not read.
An empty database gives an empty list and status 0. An explicit filter that
matches nothing gives status 1 and a message on standard error, while other
matches are still shown.

With `--json`, `packages` contains the same `package`, `slot` and `repository`
fields used by the other queries; unknown metadata is an empty string:

```json
{"packages": [{"package": "dev-libs/openssl-3.5.9", "slot": "0/3", "repository": "gentoo"}]}
```

## size

`glus query size [PACKAGE...]` writes how much each package, or every
installed package without one, takes, the largest first, as `qsize` does: the
size of the files it installed, the package and how many files those are, then
the count and the size of them all:

```text
  15.9G  media-video/davinci-resolve-studio-21.2.1 (4884 files)
   2.0G  sys-kernel/linux-firmware-20261124 (4835 files)
   1.5G  sys-kernel/gentoo-sources-7.3.6 (96002 files)
…
1716 packages, 46.0G
```

The size is the one that Portage records in `SIZE` when it merges a package,
of the files it installed then; a package without it, merged by an old
Portage, is measured on the disk, by its files that are there now (an
unreadable file reports a problem and exits 3). Neither
counts what the package's programs wrote since, such as the build outputs
of a kernel source tree, which `glus lostfiles` finds. The files are those of
`CONTENTS`, without directories and links. `--json` gives each package with
its `size` in bytes and its `files`, and the `size` of them all.

## uses

`glus query uses PACKAGE...` writes the USE flags that the ebuild of each
package declares in `IUSE`, sorted, after `+` when the package was built with
the flag and after `-` when not:

```text
+ipc
+native-extensions
-python_targets_python3_13
+python_targets_python3_14
-selinux
```

The flags come from the database: as the package was built, not as the
configuration would build it now. The flags that the profile gives every
package, such as the architecture, are not in `IUSE` and are not told. Unlike
`equery uses`, the flags that the profile masks or forces are told too, and
without their descriptions, which `glus query` does not read from the
repositories.

## Packages

`PACKAGE` is an atom, such as `sys-apps/portage`, `portage`,
`>=sys-apps/portage-3.0`, `dev-lang/python:3.14` or a quoted wildcard with
optional `::repository` restriction (such as `'dev-python/*::gentoo'`). A name
without a category matches the packages of that name in any category, as
`portage` matches `sys-apps/portage` and `acct-user/portage`, and so it does
with a version, as `>=portage-3.0`. When several packages match, each line of
`files` and `uses` starts with the package:

```text
dev-lang/foo-1: /usr/bin/foo-1
dev-lang/foo-2: /usr/bin/foo-2
```

An atom that matches no installed package is told on standard error.

## JSON

`--json` writes one JSON object. For `belongs`, a list of the paths, each with
the packages that record it, how and through which entry:

```json
{"paths": [{"path": "/bin/sh", "owners": [{
  "package": "app-alternatives/sh-0", "slot": "0", "repository": "gentoo",
  "claim": "entry",
  "entry": {"type": "sym", "path": "/bin/sh", "target": "bash", "mtime": 1700000000}
}]}]}
```

`claim` is `entry` for the entry for the path, `target` for the target of a
link and `parent` for a directory above an entry. A path that no package
records has an empty list of owners.

For `depends`, a list of the packages that depend on those asked about, each
with the atoms of its dependencies that name them, one for each variable that
holds it, and the packages asked about that each atom names:

```json
{"dependents": [{
  "package": "app-admin/sudo-1.9.17_p2-r1", "slot": "0", "repository": "gentoo",
  "dependencies": [
    {"atom": "dev-libs/openssl:0/3=", "variable": "DEPEND",
     "matches": ["dev-libs/openssl-3.5.9"], "any_of": false},
    {"atom": "dev-libs/openssl:0/3=", "variable": "RDEPEND",
     "matches": ["dev-libs/openssl-3.5.9"], "any_of": false}
  ]
}]}
```

For `files` and `uses`, a list of the packages, each with its entries of
`CONTENTS` or its flags:

```json
{"packages": [{
  "package": "sys-libs/zlib-1.4", "slot": "0/1", "repository": "gentoo",
  "files": [
    {"type": "dir", "path": "/usr/include"},
    {"type": "obj", "path": "/usr/include/zlib.h", "md5": "…", "mtime": 1700000000},
    {"type": "sym", "path": "/usr/lib64/libz.so", "target": "libz.so.1.4", "mtime": 1700000000}
  ]
}]}
```

```json
{"packages": [{
  "package": "sys-apps/portage-3.0.83-r1", "slot": "0", "repository": "gentoo",
  "flags": [{"name": "ipc", "enabled": true}, {"name": "selinux", "enabled": false}]
}]}
```

JSON holds text alone: a byte of a path that is not UTF-8 becomes U+FFFD.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Query the system mounted at `DIR` instead of `/`. |
| `--json` | Write one JSON object instead of lines. |
| `--type LIST` | For `files`, list only these kinds of path: `dir`, `obj`, `sym`, `dev` and `fif`. |

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Every path is recorded and every atom matches an installed package, which, for `depends`, another needs. |
| 1 | Some path is recorded by no package, some atom matches nothing installed, or for `depends`, nothing needs it. |
| 2 | Usage or configuration errors, such as a relative path or a malformed atom. |
| 3 | Incomplete: the database could not be read whole, or the query was interrupted; standard error tells which. |

## Debian and Ubuntu

On Debian and Ubuntu, `glus query` reads the database of dpkg,
`/var/lib/dpkg`, as `dpkg-query` and `dpkg -S` do, and answers the same
questions but `uses`: dpkg records no USE flags.

```sh
glus query belongs /bin/sh             # the package that ships it, after dpkg-divert
glus query files --type obj openssh-server
glus query list 'linux-image-*'        # the kernels, with their versions
glus query list libc6:i386             # a package of another architecture
glus query depends libssl3t64          # the packages that depend on it
glus query size | head                 # the largest packages
```

`PACKAGE` is the name of a package, with the wildcards of the shell, and
`:ARCH` after it to choose an architecture. A package is written as apt names
it, `name=version`, with its architecture after the name when it can be
installed for several, as `libc6:amd64=2.41-12`.

* `belongs` follows the diversions of `dpkg-divert`: the path that a diversion
  moves a file to belongs to the package that ships the file, and the path
  itself to the package that diverts it, when that package ships it.
* `list` writes one line per package, adding between parentheses the state of a
  package that dpkg left unfinished or removed but for its configuration files,
  such as `(config-files)` (`list --json` omits that state).
* `size` tells the `Installed-Size` that each package records, and for a
  removed package, the size of the configuration files that it left.
* `depends` reads the names in `Depends` and `Pre-Depends`, whatever their
  version or architecture, and marks `among alternatives` a dependency that
  another package can take the place of, as `a | b`. It does not follow the
  virtual packages: a package that depends on `mail-transport-agent` is not
  told as depending on the package that provides it.
