# glus emerge

`glus emerge` tells which packages `emerge --update` would install, as
`emerge --pretend --update` lists them, without running `emerge`, Python or
any ebuild. It reads the installed-package database, the repositories and
their metadata caches, and the configuration under `/etc/portage`, and applies
Portage's rules to choose a version for each slot. Nothing is installed or
changed.

```sh
glus emerge                         # every installed package, every slot
glus emerge @world                  # the packages of @world
glus emerge -D @world               # and the installed packages they depend on
glus emerge -D --with-bdeps=y @world # including build tools and their sub-slot rebuilds (the default)
glus emerge -v go                   # Go and applications needing a rebuild against its sub-slot
glus emerge dev-lang/python         # every installed slot, and a newer one
glus emerge -v dev-lang/python:3.13 # with the masked newer versions and why
glus emerge -t @world               # with how long building each one takes
glus emerge --json > updates.jsonl  # for scripts
glus emerge --check @world && emerge --ask --update --deep @world
```

```text
[U ] dev-lang/php:8.4 8.4.28 -> 8.4.29::gentoo @world
[NS] sys-kernel/gentoo-sources:7.3.7 7.3.7::gentoo @world
Total: 2 packages (1 upgrade, 1 in new slot)
```

## Targets

Without arguments every installed package is checked. Otherwise each argument
is:

* an atom, such as `dev-lang/python`, `dev-lang/python:3.13`,
  `>=dev-lang/php-8.4` or `dev-lang/php::gentoo`;
* a package name without its category, such as `python`, when exactly one
  installed package has that name;
* a set: `@world` (`@profile`, `@selected` and `@system`), `@selected` (the
  world file and `world_sets`), `@selected-packages`, `@selected-sets`,
  `@system` (the profile's `packages` entries marked `*`), `@profile`, or a set
  of `/etc/portage/sets`.

`-D`, `--deep` also checks the installed packages that the targets depend on,
recursively, as `emerge --deep --with-bdeps=y` does. The dependencies are those
that the ebuild of each package names today (`DEPEND`, `RDEPEND`, `PDEPEND`,
`BDEPEND`, `IDEPEND`), evaluated with the USE flags that the package was built
with, and the sub-slots that it was built against. Those recorded when it was
installed count when that ebuild is gone. Of a `|| ( )` group, the first member
that installed packages satisfy is followed, or without one the installed
packages that every member asks for. Of the installed packages that an atom
matches, only the version that emerge chooses is followed, as below, as emerge
satisfies a dependency with one package: another slot kept installed, such as an
older compiler, is not reached through it. A
version that a target names by its slot or version, such as `dev-lang/lua:5.5`
in `@world`, satisfies the dependencies that it matches until a newer one is
visible, even when its ebuild is gone. A dependency built against a sub-slot
that an update left behind, such as `dev-libs/icu:0/77=` with icu now in
`0/78`, is followed in its slot, as emerge rebuilds the package against the
version that it chooses there. A dependency that no installed package satisfies,
such as one removed by hand, or that the ebuild names since the installation, is
listed when emerge would install it, unless the package that needs it is
updated; that of a `|| ( )` group is not.

`--with-bdeps=n` leaves out `DEPEND` and `BDEPEND` when following installed
dependencies and checking rebuilds. The default is `y`; both `--with-bdeps=y`
and `--with-bdeps y` are accepted.

`--dynamic-deps=n` follows, with `-D`, the dependencies that each package
recorded when it was installed, whatever its ebuild names today, as `emerge`
does with the option of that name. Without the option, that of
`EMERGE_DEFAULT_OPTS` in `make.conf` counts, as for `emerge`; it is the only
option that is read there.

`--root DIR` checks the system mounted at `DIR` instead of `/`.

### Rebuilds after a compiler or library update

An installed package can be current and still need recompiling. For example,
Go applications record a binding such as `dev-lang/go:0/1.26.1=`. When the
check selects Go with sub-slot `1.26.2`, those applications are listed as `R`,
with the dependency that caused the rebuild. The same applies to libraries
using `:=`, and to a binding left behind by an earlier update.

The provider must either already be installed with the new sub-slot or be
selected by this check. Use `-D` to include dependency updates when checking
a particular application or set. Selecting a compiler or library also checks
its installed direct consumers, even without `-D`: `glus emerge -v go` lists
applications still built against an older Go sub-slot, even when Go itself
is already current. Consumers already rebuilt are omitted unless explicitly
selected; a consumer with a newer version is listed as an upgrade with its
rebuild reason. Unrelated upgrades and broken bindings are left out.
To install those rebuilds, include the consumers in the update, for example
with `glus update --go`; updating the compiler alone can leave them behind.

Without targets every installed package is checked, including its rebuild
bindings. The current ebuild must still have
an active `:=` dependency on that provider. A satisfied alternative in a
`|| ( )` group does not request a rebuild, nor does a plain version change
that keeps the sub-slot unchanged.

`--ignore-built-slot-operator-deps=y` disables this detection, as the
[emerge option](https://dev.gentoo.org/~zmedico/portage/doc/man/emerge.1.html)
does. Its default is `n`. These options affect the read-only check;
`glus update` continues to delegate installation and dependency resolution
to emerge.

## How a version is chosen

An atom given as an argument matches every installed slot, as the atoms of
emerge's command line do. An atom of a set, such as `@world` or `@system`,
stands for one package, as emerge satisfies it: the new slot that it would
install, or else the highest installed version; another slot kept installed,
such as an older compiler, is left alone. Once a visible ebuild matches the
atom, an installed version that is masked, or whose own ebuild is gone or
masked, is left out of that choice too, as emerge would replace it: with the
newest slot masked, the atom takes the slot below. Each slot is checked on its
own:

1. The ebuilds of the package in every repository are read from the metadata
   cache: the repository's `metadata/md5-cache`, or Portage's own cache in
   `/var/cache/edb/dep` (`PORTAGE_DEPCACHEDIR`), when the entry's `_md5_`
   matches the ebuild.
2. An ebuild is visible when none of these masks it, as in Portage:
   * `package.mask`: the `profiles/package.mask` of its repository and of the
     repository's masters, the profile's, and `/etc/portage/package.mask`,
     unless `package.unmask` cancels it;
   * keywords: `ACCEPT_KEYWORDS` of `make.globals`, the profile and
     `make.conf`, with the profile's and `/etc/portage`'s
     `package.accept_keywords`; `**`, `*` and `~*` work as in Portage;
   * licenses: `ACCEPT_LICENSE` with license groups and `package.license`;
   * an EAPI that Portage does not support.
3. The best visible version of the slot is the highest; between equal
   versions, the repository with the highest priority wins.

The result of each slot is one of:

| Status | Meaning |
| --- | --- |
| `U` | A newer version of the slot is visible. |
| `R` | The current version needs rebuilding against a changed dependency sub-slot. |
| `UD` | The installed version is masked, or its ebuild is gone or masked, and an older one is visible. |
| `NS` | A slot newer than every installed one is visible; an atom without a slot installs it. |
| `N` | A target that is not installed in any version. |
| `=` | Current: the installed version is the best (listed with `-v`). |
| `!` | No visible version: a masked installed version without replacement, or a target without one. |

A target that no installed version matches, such as `=dev-lang/php-8.3.1`, gets
the letter that `emerge` shows for it: `U` or `UD` when it replaces an installed
version of its slot with a newer or an older one, `R` when it is the same version
from another repository, `NS` when only other slots of the package are installed,
and `N` when no version is.

`@world` and `@system` after a line tell which of those sets hold the package.
Installed packages are judged as Portage judges them: their keywords do not
mask them, but `package.mask`, licenses and an unsupported EAPI do. One whose own
ebuild is gone, or is masked by its keywords, stays until another version is
visible, which then replaces it even when it is older.

A package that a `package.provided` of the profile lists, such as that of
`/etc/portage/profile`, is installed by hand: as emerge, `glus emerge` leaves out
an argument or an entry of a set that one of its versions satisfies, with a
warning, and does not follow such a dependency.

### What it does not do

`glus emerge` chooses versions, not a full dependency graph:

* it does not resolve the dependencies of the new versions, so it neither lists
  the new packages they would pull in nor detects blockers, slot conflicts or
  dependencies that forbid an update (`emerge` would skip that update);
* with `-D`, it still lists the update of a package that only the replaced
  version of another one needs;
* two atoms of a set on the same slot are checked apart and can give two lines,
  where `emerge` takes the version that satisfies both;
* an installed package with a dependency that nothing can satisfy is shown as
  current, and `emerge` may replace it with another version;
* of a `|| ( )` group, `emerge` may prefer a member that it installs anyway, or
  one whose ebuild is visible, to the first one installed;
* rebuilds are checked using recorded USE flags, including direct consumers
  of the selected providers; cascading changes from newly added consumer
  upgrades, USE changes, new main slots and `--rebuild-if-*` modes are not resolved;
* the USE flags of an ebuild that is not installed are unknown: a license that
  depends on a USE flag counts as not required;
* binary packages (`--usepkg`, `PKGDIR`) are not considered;
* `ACCEPT_KEYWORDS`, `ACCEPT_LICENSE` and `EMERGE_DEFAULT_OPTS` of the
  environment are ignored, and so are the `package.keywords` files of profiles;
* the cache entries of eclasses are not checked: an entry whose `_md5_` matches
  the ebuild is trusted.

## Output

* Plain: one line per slot to install, then a `Total:` line as `emerge`
  prints it. Lines below a result tell why the installed version is masked,
  and, for `!` and with `-v`, which newer versions are masked and why.
  Warnings, such as invalid lines of `/etc/portage` that Portage would also
  skip, and problems go to standard error.
* `-v`, `--verbose`: also the current slots, and the masked newer versions of
  each slot.
* `-t`, `--time`: how long building each package takes, after its status, and
  all of them, one after another, below the `Total:` line. The times are the
  medians of the emerge log that
  [glus ebuild-diff](ebuild-diff.md#build-times) tells:

  ```text
  [U ]   12m30s  dev-lang/php:8.4 8.4.28 -> 8.4.29::gentoo @world
  [NS] 1h10m20s  sys-kernel/gentoo-kernel:7.3.7 7.3.7::gentoo @world
  Total: 2 packages (1 upgrade, 1 in new slot)
  Build time: about 1h22m50s
  ```

  With `--rebuild-compiler`, it tells them of the packages selected. It goes with
  neither `--json` nor `--check`.
* `--json`: [JSON Lines](https://jsonlines.org/), described below. It goes with
  neither `-v` nor `-t`.
* `--check`: nothing; the exit status is the answer, success when there is
  something to install, so that `if` and `&&` read it (see
  [Exit status](#exit-status)). It goes with none of `--json`, `-v` or `-t`.
  Only the warnings and problems that may make the answer wrong go to standard
  error: not the missing `@world` labels.

### JSON Lines

Every line is an object with a `type`:

* `header`: `version`, `root`, `arch`, `profile` (the profile directories, from
  the most general), `accept_keywords`;
* `package`: `status` (`U`, `R`, `UD`, `NS`, `N`, `current`, `unavailable`),
  `package`, `slot`, `installed` and `installed_repo`, `best` and `best_repo`,
  `sets` (`world`, `system`), `installed_masks`, `masked` (newer masked
  versions: `version`, `repo`, `masks`), `deep` (reached only through
  dependencies), `no_ebuild` (no repository has an ebuild of the slot),
  `rebuild_reasons` (recorded bindings and their replacement providers);
* `summary`: `summary` (`updates`, `rebuilds`, `downgrades`, `new_slots`, `new`, `current`,
  `unavailable`), `problems`, `warnings`.

Every checked slot has a `package` line, current ones too. Empty optional
fields (such as `problems`, `warnings` or `masked`) are omitted.

When a repository or the profile lies on an entry of `/etc/fstab` with `noauto`
that is not mounted, such as a `/usr/portage` shared over NFS that
`glus update` mounts only while it runs, `glus emerge` stops with status 2 and
names the mount point: below it lies an empty directory or an old copy, not the
tree. Entries without `noauto` are mounted when the system boots, and are not
checked.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Nothing to install. |
| 1 | Updates, rebuilds, downgrades, new slots or new packages found. |
| 2 | Usage or configuration errors: an unknown target or set, an unreadable profile, a tree not mounted. |
| 3 | Incomplete check: ebuilds without current metadata, a broken dependency, an interruption. |

With `--check`, 0 and 1 swap places, so that success means there is
something to install: 0 updates, rebuilds, downgrades, new slots or new packages found,
1 nothing to install; 2 and 3 are as above. Any status but 0 is false for the
shell, an error included.

An ebuild without a current metadata cache entry is reported on standard
error; `egencache` or `emerge --regen` writes the entries. A broken dependency
is a dependency string of an installed package that cannot be parsed.

The world file is readable by root only on most systems. Run as another user,
`glus emerge` warns that the `@world` labels are missing, and `@world` and
`@selected` as targets fail.

## Inventory by compiler

```sh
glus emerge --rebuild-compiler gcc,clang
glus emerge --rebuild-compiler clang app-arch/zstd
glus emerge --rebuild-compiler llvm,go,rust
glus emerge --rebuild-compiler gcc -D @world
glus emerge --rebuild-compiler gcc,clang --include-unknown -X "dev-lang/rust-bin sys-kernel/*"
glus emerge --rebuild-compiler gcc,clang --include-unknown --json > compilers.json
```

`--exclude` (`-X`) takes a whitespace-separated list of installed package atoms,
including names, slots, versions, repositories and quoted wildcards, and of sets,
such as `@world` or one of `/etc/portage/sets`. It removes
matches **before reading their files or checking their ebuilds**, so an excluded
package cannot block the compiler inventory. It is available with
`--rebuild-compiler`; ordinary update checks do not accept it. An empty list
excludes nothing. Repeating the option replaces the previous list, as in
`glus update`.

Without atoms or sets every installed package is inspected. With them, only the
installed packages that they match: a set such as `@world` does not include the
dependencies of its packages. `--deep` (`-D`) adds the installed packages that
those dependencies reach, without the ones that only build with
`--with-bdeps n`. `--with-bdeps n` requires `-D`, and `--dynamic-deps` and
`--ignore-built-slot-operator-deps=y` are rejected in this mode because it
always follows the recorded dependencies of the installed versions, whatever
`EMERGE_DEFAULT_OPTS` says. A package that nothing in `@world` needs is only
inspected without atoms.

This explicit mode inventories installed packages, including libraries and
native extensions, and selects **exact installed versions, slots and original
repositories** for rebuilding. It does not update the compiler or run emerge.
`gcc` and `clang`, which includes Flang, select what they compiled; `llvm`, `go`
and `rust` [what uses them](#users-of-llvm-go-and-rust). Rust and Go remain
separate families, even when their tools use LLVM or link GCC startup objects.

A package of **only Go or only Rust is never selected for `gcc` or `clang`**, not
even with `--include-unknown`: another GCC or Clang gives the same programs, though
nearly all their ebuilds save a `CC`. It is one of Go when each of its native files has
the build information of Go, with cgo or without. It is one of Rust when its
ebuild builds with the `cargo` eclass and with no build system of C or C++, such
as Meson, CMake or Autotools, and each of its native files names the sources of
Rust's core library, as the messages of its panics do. When the ebuild declares all
of its files prebuilt, as that of Go does, its eclasses decide alone. A package with
anything else, such as Kitty, with Go and C, or Git, with Rust within its C
programs, or with a static library, is selected as the others are.

The evidence comes from saved `CC`, `CXX`, `FC` and `F77` assignments (parsed
without executing shell code), ELF DWARF producers and Go build-info sections. In a
package with other native files, Go builds using cgo remain indeterminate when
their C compiler is not recorded.
Saved assignments describe build configuration, not proof that every object
used it. ELF `.comment` strings are displayed as hints only: linked startup
objects can contribute GCC strings to an application built with another
compiler. Dependencies on GCC, LLVM or libstdc++ do not establish provenance.

Portage strips the files that it installs, so most packages keep no trace of
their compiler, and most ebuilds save no `CC`. A package with native files, no
other evidence and a saved environment that sets none of those variables counts as
**built with the default compiler**, the `${CHOST}-gcc` that `toolchain-funcs` and
`configure` take: a `CC` of `make.conf`, of the profile or of the ebuild would be in
that environment. The inventory tells such evidence as the default, and still marks it
as incomplete, because an ebuild may choose another compiler inside one of its
phases. A package whose files name Clang and not GCC in `.comment` is not counted
so. That, a `CC` that does not tell its family, such as `cc` or `hipcc`, and a
`-bin` recipe leave the package indeterminate. So does a package whose files hold
nothing compiled, such as one of documents or fonts, whatever `CC` was set.

The ebuilds of the LLVM runtimes, such as OpenMP and compiler-rt, choose Clang in a
local `CC` or `CXX` of a phase, which the environment keeps only in the text of its
functions. A package with such a line that also needed Clang to build, by its
recorded `BDEPEND`, is **one of Clang**. LLVM, Clang and LLD themselves are of the
compiler that built them, GCC by default: use `--exclude` to leave them alone.

Missing evidence is explicit. `--include-unknown` adds indeterminate packages,
including archives and potentially scripts/data packages. It is intentionally
conservative. Stripping, compressed or embedded payloads, external debug files,
large DWARF sections (over 16 MiB) and build systems overriding compiler settings
limit historical attribution. Files outside Portage's CONTENTS are not covered.
A package can have both compiler evidence and an indeterminate component.
A recorded file that is gone, such as those of the removed sources of a kernel
or a deleted example of a configuration, gives no evidence either: the inventory
tells how many are missing from the package, marks its evidence as incomplete and
continues. The files of a filesystem that is not mounted count as missing too.

The files that an ebuild declares prebuilt in `QA_PREBUILT` are counted but not
inspected: their compiler was that of the vendor, and a rebuild only installs
them again. A package that has nothing else is indeterminate.

### Users of LLVM, Go and Rust

`llvm`, `go` and `rust` select by the dependencies that Portage recorded when it
built each package, whatever its other languages are, and the inventory tells
them as `uses=rust`:

| Name | Selected packages |
| --- | --- |
| `go` | Those with `dev-lang/go` in `BDEPEND` or `DEPEND`, such as Podman or Kitty |
| `rust` | Those with Rust in `BDEPEND` or `DEPEND`, such as Ripgrep, Git or Firefox |
| `llvm` | Those built against LLVM, which have it in `DEPEND`, such as Mesa |

`llvm` and `clang` differ as `USE=llvm` and `USE=clang` do in most ebuilds. `llvm`
is for what uses LLVM as a library, such as Mesa or PostgreSQL with `USE=llvm`;
`clang` is for what Clang compiled, such as Firefox with `USE=clang`, which has
LLVM only in `BDEPEND`. A package can be of both. A package that has only Clang in
`DEPEND` may link its library, as KDevelop does, or just be compiled by it: it is
selected for `llvm` when the libraries that Portage recorded for its files tell so. A
dependency that another package can meet, such as `|| ( sys-devel/gcc
llvm-core/clang )`, tells nothing. The packages of a toolchain, such as Clang and
its runtimes for `llvm`, are not among its own users.

A program of Go or Rust that its ebuild installs already built, without that
dependency, is told as of that compiler but not selected: a rebuild would install
the same program. As these dependencies are known, `--include-unknown`, which is
about the compiler of C, requires `gcc` or `clang`.

### Results of the inventory

Every inspected package is shown, with `[R]` for a selected rebuild and `[!]`
for a blocked selection. Missing or masked installed versions, stale metadata
and recognized `-bin` recipes block execution; the name check cannot recognize
every recipe that installs prebuilt software. No replacement source package or
newer version is chosen automatically. Files that exist but cannot be read, and
unreadable metadata, make the inventory incomplete. Metadata checks are limited to the selected
installed versions and their original repositories; missing cache entries for
unrelated versions or repositories do not block these rebuilds.

In this mode `--json` produces **one JSON document**, with `packages`, `problems`
and `warnings`, rather than the update mode's JSON Lines. Exit codes retain
their meaning: 0 no selection, 1 rebuilds selected, 2 invalid arguments, 3
incomplete or blocked; `--check` reverses 0 and 1 and prints no inventory.
Use [glus update](update.md#rebuild-by-compiler) to ask Portage to resolve or
execute the selection. This inventory does not solve the full dependency graph.
