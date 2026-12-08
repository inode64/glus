# glus revdep

`glus revdep` finds the installed programs and libraries that need a library
the system no longer has, as `revdep-rebuild` of gentoolkit does, and builds
again the packages that installed them. An update that removes a library, or
changes its soname, leaves such files behind when Portage does not keep the old
library for them.

```sh
glus revdep                 # find them, and build their packages again
glus revdep -p              # what emerge would build again: emerge --pretend
glus revdep -l              # list them, and build nothing
glus revdep -- --jobs=2 -k  # emerge gets the options after --
```

`glus update` and `glus maintain` run it when `--check` is on, which is the
default, and not while pretending. The options after `--` include
`-v --fail-clean y` and those of the run.

## What it checks

It searches, and the directories below them, but not through a link to a
directory:

* `/bin`, `/usr/bin`, and the `PATH` and `ROOTPATH` of `/etc/profile.env`, for
  programs;
* the directories of `/etc/ld.so.conf` and of the files it includes, for
  programs and libraries;
* the `SEARCH_DIRS` of the files of `/etc/revdep-rebuild`, for both, which
  packages such as those of `/opt` install. A `-*` ends the list.

It leaves out the `SEARCH_DIRS_MASK` there and the kernel modules. Each ELF
program or library must find each library it needs (`NEEDED`) among the
libraries that it searched of its class, 32 or 64 bits, by their soname, but for
those of `LD_LIBRARY_MASK`; one that it needs by its path must exist. Each
libtool archive (`.la`) must find what its `dependency_libs` links to: a library
linked with `-l`, or a library or archive named by its path.

`SEARCH_DIRS`, `SEARCH_DIRS_MASK` and `LD_LIBRARY_MASK` in the environment add
to those of `/etc/revdep-rebuild`.

## What it builds

Each broken file is a line, with the packages that record it and what it needs:

```text
/usr/lib64/libfoo.so.3 (dev-libs/foo-3.1) needs libbar.so.1
/usr/local/bin/tool (no package) needs libbar.so.1
emerge --oneshot --complete-graph=y -- dev-libs/foo:0
```

It builds again each slot of those packages with `emerge --oneshot
--complete-graph=y`. A slot without a version that emerge can install, such as
that of a package that no repository has any more, is left out with a warning:
emerge would refuse it and build nothing. A file of no package is only
reported. Without broken files, it writes `Your system is consistent`.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | Show what emerge would build again, with `emerge --pretend`. |
| `-l`, `--list` | List the broken files and their packages, and build nothing. |
| `--root DIR` | Check the system mounted at `DIR` instead of `/`; implies `--list`. |

Exit status: 0 nothing is broken, or emerge built again what it can, which
`--pretend` only shows: a file of no package, or of no installable version, is
reported and left; 1 with `--list`, something is broken; 2 usage errors; 3
incomplete: the system could not be read; otherwise, the status of emerge.

## Differences from revdep-rebuild

* It keeps no cache between runs, as `revdep-rebuild -i` does not use one, and
  reads the ELF files itself instead of through `scanelf`: through their
  section headers, where `scanelf` reads the program headers. A program whose
  section headers were stripped, as `sstrip` does, is not checked.
* It builds the slot of each package, `category/name:slot`, without the
  subslot, and does not try another slot when that one has no version to
  install.
* `-L` (`--library`), which rebuilds the users of a library that is not broken,
  is not offered.
