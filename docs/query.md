# glus query

`glus query` tells what the database of installed packages, `/var/db/pkg`,
records, as `equery` and the applets of portage-utils do, without running
Portage: which package records a path, which paths a package recorded, and
which USE flags it was built with.

```sh
glus query belongs /usr/bin/emerge /bin/sh # the packages that record each path
glus query files zlib                      # the paths that zlib recorded
glus query files --type obj,sym openssh    # its files and links, without directories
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
records is told on standard error. The database is read once for every path.

## files

`glus query files PACKAGE...` writes the paths that each package recorded,
sorted, with the target of a symbolic link after ` -> `, as `equery files` and
`qlist` do. `--type` lists only some kinds of path, separated by commas: `dir`
for directories, `obj` for files, `sym` for symbolic links, `dev` for devices
and `fif` for FIFOs.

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
`>=sys-apps/portage-3.0` or `dev-lang/python:3.14`. A name without a category
matches the packages of that name in any category, as `portage` matches
`sys-apps/portage` and `acct-user/portage`. When several packages match, each
line of `files` and `uses` starts with the package:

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
| 0 | Every path is recorded by a package, or every atom matches an installed package. |
| 1 | Some path is recorded by no package, or some atom matches no installed package. |
| 2 | Usage or configuration errors, such as a relative path or a malformed atom. |
| 3 | Incomplete: the database could not be read whole, or the query was interrupted; standard error tells which. |
