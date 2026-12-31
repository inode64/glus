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
glus revdep -i              # choose on a full-screen list what is built again
glus revdep -l -t           # list them, and tell how long building their packages takes
glus revdep -- --jobs=2 -k  # emerge gets the options after --
```

`glus update` and `glus maintain` run it when `--check` is on, which is the
default; a run that pretends runs it with `-p`. The options after `--` include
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
emerge --ask=n --keep-going --oneshot --complete-graph=y -- dev-libs/foo:0
```

If a package records the same file under two paths, for example after `/bin`
became a link to `/usr/bin`, glus lists the package once for that file. If
several packages own the file, glus lists them all.

When looking up owners, glus needs a complete `CONTENTS` file for each
installed package. A malformed or truncated record could hide an owner. In
that case even `--list` stops with status 3 before printing the list or
running emerge. The message names the package whose records need checking.

```text
glus revdep: find the owners of the broken files: dev-libs/foo-3.1: malformed CONTENTS line
```

It builds again each slot of those packages with `emerge --oneshot
--complete-graph=y --keep-going`: when one fails, emerge goes on with the
others. The options after `--` follow `--keep-going`, so `--keep-going=n` there
turns it off. A slot without a version that emerge can install, such as
that of a package that no repository has any more, is left out with a warning:
emerge would refuse it and build nothing. A file of no package is only
reported. Without broken files, it writes `Your system is consistent`.

emerge gets no terminal to ask on, where it refuses `--ask`: the `--ask=n` turns
off the one that `EMERGE_DEFAULT_OPTS` may have.

## The full-screen list

With `-i`, the list shows how many broken files each slot owns before emerge
runs. Slots with no installable version and files without an owner are
marked `left`. For example, if a third broken file belongs to a package
that has disappeared from the repositories, the list looks like this.

```text
glus revdep  3 broken files  1 package to rebuild  root /
rebuild   dev-libs/foo:0  1 broken file
left      app-misc/bar:0  1 broken file
left      /usr/local/bin/tool  needs libbar.so.1
```

| Key | On the list | On the broken files |
| --- | --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move | scroll |
| Enter, → | show the broken files of the slot, and what they need | |
| n, p | | show the next or the previous slot |
| Space, x | leave the slot out of the rebuild, or take it back | the same |
| t | show or hide [how long each slot takes to build](ebuild-diff.md#build-times) | |
| e | build the slots not left out again, at once | the same |
| q, Esc | quit, and build nothing | go back to the list |
| Ctrl-C | quit, and build nothing | quit |

`e` closes the list and runs emerge at once, as `glus revdep` does without
`-i`, with the options after `--` and `-p`; the broken files are written first.
It builds the running system alone: with another `--root`, the list says so.
On quitting without `e`, glus writes the broken files and builds nothing.
Without a terminal, `-i` builds nothing and lists them, as `--list` does; `-i`
and `--list` do not go together.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | Show what emerge would build again, with `emerge --pretend`. |
| `-l`, `--list` | List the broken files and their packages, and build nothing. |
| `-i`, `--interactive` | Choose on a full-screen list what is built again. |
| `-t`, `--time` | Tell, after the broken files, [how long each of their packages takes to build](ebuild-diff.md#build-times). |
| `--root DIR` | Check the system mounted at `DIR`. This implies `--list` unless you pass `-i`. |

## Exit status

* **0** means the system is consistent or the rebuild or preview succeeded.
  A rebuild that skips every file because none has an installable owner also
  returns 0. Use `--list` to check for broken files regardless of ownership.
* **1** means glus found broken files in list mode or you left `-i` without
  starting a rebuild.
* **2** indicates a usage error.
* **3** means glus could not complete the check.

If emerge runs, glus returns its exit status.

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
