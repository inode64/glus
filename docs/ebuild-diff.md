# glus ebuild-diff

`glus ebuild-diff` tells how the ebuilds of the installed packages changed in
their repositories since Portage merged them, without a new revision. A
maintainer may fix an ebuild in place: a patch added, a configure option
changed, an eclass replaced. `emerge --update` does not see it, since the
version is the same, and the package stays built as before. Portage keeps the
ebuild it merged in `/var/db/pkg`, and glus compares it with the ebuild of the
same version in the repository that the package came from:

```sh
glus ebuild-diff                    # on a terminal, the packages that changed on a full-screen list
glus ebuild-diff --no-interactive   # the packages that changed, with their changes, written
glus ebuild-diff --list             # only the packages
glus ebuild-diff --list -t          # and how long building each one takes
glus ebuild-diff gcc nodejs         # only those packages
glus ebuild-diff --json             # as one JSON object
```

```text
$ glus ebuild-diff --no-interactive gcc
sys-devel/gcc-16.2.1_p20260926::gentoo: 3 lines removed, 4 added
--- /var/db/pkg/sys-devel/gcc-16.2.1_p20260926/gcc-16.2.1_p20260926.ebuild
+++ /var/db/repos/gentoo/sys-devel/gcc/gcc-16.2.1_p20260926.ebuild
@@ -34 +34 @@
 fi
 if [[ ${CATEGORY} != cross-* ]] ; then
 fi
+PATCHES=(
+    "${FILESDIR}"/${PN}-13-fix-cross-fixincludes.patch
+)
 src_prepare() {
+    [[ ${CHOST} == m68k-* ]] && PATCHES+=( "${FILESDIR}"/${PN}-15-m68k-workaround.patch )
     local p upstreamed_patches=(
     )
     for p in "${upstreamed_patches[@]}"; do
         rm -v "${WORKDIR}/patch/${p}" || die
     done
     toolchain_src_prepare
-    eapply "${FILESDIR}"/${PN}-13-fix-cross-fixincludes.patch
-    [[ ${CHOST} == m68k-* ]] && eapply "${FILESDIR}"/${PN}-15-m68k-workaround.patch
-    eapply_user
 }
glus ebuild-diff: 1 of 1 ebuild changed in the repositories since the merge
glus ebuild-diff: to rebuild them: emerge --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going =sys-devel/gcc-16.2.1_p20260926::gentoo
```

A change told is worth a look, not always a rebuild: here the patches moved
from `eapply` to `PATCHES`, which builds the same.

## The full-screen list

When standard output is a terminal, glus shows the packages that changed on a
full-screen list rather than writing them, each with whether it goes into the
rebuild:

```text
glus ebuild-diff  3 of 120 ebuilds changed  1 to rebuild  root /
rebuild   dev-libs/glib-2.88.4-r1::gentoo  1 line added
excluded  media-video/pipewire-1.6.12::gentoo  keyword ~amd64 -> amd64
excluded  sys-devel/gcc-16.2.1_p20260926::gentoo  3 lines removed, 4 added
```

Enter shows the changes of a package in the colours of `diff --color`: the
keyword in yellow, the names of the two ebuilds in bold, the head of each hunk
in cyan, the lines removed in red and those added in green. Space or `x` leaves
the package out of the rebuild, or takes it back, for this run alone: glus keeps
nothing. `e` rebuilds the others at once, below. On quitting, the summary gives
the command that rebuilds them:

```text
glus ebuild-diff: 3 of 120 ebuilds changed in the repositories since the merge; 2 left out of the rebuild
glus ebuild-diff: to rebuild the others: emerge --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going =dev-libs/glib-2.88.4-r1::gentoo
```

| Key | On the list | On the changes |
| --- | --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move | scroll |
| Enter, → | show the changes of the package | |
| n, p | | show the next or the previous package |
| Space, x | leave the package out of the rebuild, or take it back | the same |
| t | show or hide [how long each package takes to build](#build-times) | |
| e | rebuild the packages not left out, at once | the same |
| q, Esc | quit | go back to the list |
| Ctrl-C | quit | quit |

Through a pipe, from cron or from a script, and with `--no-interactive`,
`--list` or `--json`, glus writes the changes, as above. When no ebuild changed
it shows no list either, only the summary.

### Build times

`t` shows a column with how long building each package takes, and on the header
how long those in the rebuild take one after another, which follows what is left
out; `t` again hides it. It also works on the lists of `glus revdep -i` and
`glus security`:

```text
glus ebuild-diff  3 of 120 ebuilds changed  2 to rebuild, about 1h42m30s  root /
rebuild       2m30s  dev-libs/glib-2.88.4-r1::gentoo  1 line added
excluded  binary 8s  media-video/pipewire-1.6.12::gentoo  keyword ~amd64 -> amd64
rebuild     1h40m0s  sys-devel/gcc-16.2.1_p20260926::gentoo  3 lines removed, 4 added
```

The time is the median of the last three builds of the package that the
`emerge.log` of the system keeps, of the same version when there are some, or
else of older ones, as [`glus history --predict`](history.md) goes by. A package
that this system never built tells how long merging its binary package took, after
`binary`, and one that never merged is `unknown`: the header then says `at least`.
Several builds at once, as with `emerge --jobs`, take less in all. Only root and
the group `portage` read `emerge.log`; for the others, the status line says that
it could not be read.

`-t` (`--time`) tells the same without the list, through a pipe, from cron or from
a script: the column before each package, and how long all of them take after the
summary. On a terminal, the list opens with the column shown.

```text
$ glus ebuild-diff --no-interactive --list -t
    2m30s  dev-libs/glib-2.88.4-r1::gentoo: 1 line added
binary 8s  media-video/pipewire-1.6.12::gentoo: keyword ~amd64 -> amd64
  1h40m0s  sys-devel/gcc-16.2.1_p20260926::gentoo: 3 lines removed, 4 added
glus ebuild-diff: 3 of 120 ebuilds changed in the repositories since the merge
glus ebuild-diff: to rebuild them: emerge --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going ...
glus ebuild-diff: build time: about 1h42m38s
```

`glus emerge`, `glus revdep` and `glus security` take `-t` too. When `emerge.log`
cannot be read, the packages come without the column, and the total tells why; the
exit status is the same. `-t` does not go with `--json`.

## What it leaves out

A change matters when building the package again would give something else.
glus leaves out the lines whose changes do not:

* blank lines and comments, such as the year of the copyright;
* the messages of `elog`, `einfo` and `ewarn`;
* the assignments of the dependencies and of the metadata, which Portage reads
  from its cache and applies without a rebuild: `DEPEND`, `RDEPEND`,
  `BDEPEND`, `PDEPEND`, `IDEPEND` and any other `*DEPEND`, `KEYWORDS`,
  `DESCRIPTION`, `HOMEPAGE`, `LICENSE`, `IUSE`, `REQUIRED_USE`, `RESTRICT`,
  `PROPERTIES`, `SRC_URI` and `ruby_add_*depend`;
* the implementations that the ebuild supports, `*_COMPAT` such as
  `PYTHON_COMPAT`, `*_REQ_USE` and `USE_RUBY`. They are USE flags of the
  metadata: when the implementations built change, so do the USE flags, which
  `emerge --changed-use` rebuilds.

An assignment whose value goes on over several lines is left out up to the line
that closes its quote or array, so a dependency or `*_COMPAT` element dropped
from a list does not count. One
after a condition on its line, as `[[ ${PV} != 9999 ]] && KEYWORDS="~amd64"`, is
left out with it. What is left is compared line by line, as `diff -u` does. The
ebuild may keep a block around an assignment left out, such as an `if` around
`SRC_URI`: the `if`, `else` and `fi` lines show then without the lines between
them.

Each hunk begins with the line of each ebuild where it begins, `@@ -34 +34 @@`,
without the number of lines: those left out would make it wrong.

## The keyword

glus also tells when the keyword of the profile's `ARCH` changed, as when a
version went stable without a new revision:

```text
app-misc/foo-1::gentoo: keyword ~amd64 -> amd64
```

The package needs no rebuild for that, but its binary package does: Portage
checks the keywords that a binary package recorded when it was built, and a host
that accepts only stable versions refuses one built while the version was still
`~amd64`.

## Packages left out

A package is not compared, and the summary counts it apart, when its
repository no longer has the ebuild of its version, or when the repository it
came from is not configured: `glus doctor` tells the installed packages without
an ebuild. A repository that is not mounted would leave every package without
its ebuild: as `glus emerge` does, glus refuses to run while a repository that
`/etc/fstab` mounts on demand is not mounted.

## Rebuilding

glus changes nothing on its own. The summary gives the command that rebuilds
the packages that changed, each from its repository and without their
dependencies, but for those left out on the full-screen list:

```sh
emerge --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going =sys-devel/gcc-16.2.1_p20260926::gentoo
```

`--oneshot` leaves the world file as it was, and `--keep-going` goes on with
the other packages when one fails to build. `--usepkg=n` and `--getbinpkg=n` build
them from source even when `EMERGE_DEFAULT_OPTS` prefers binary packages: the one
of the same version may come from the ebuild before the change.

On the full-screen list, `e` runs that command itself, at once, as the list
already shows what it builds: the list gives the terminal back, the summary
tells what changed, and emerge builds the packages not left out, with its
output on the terminal:

```text
glus ebuild-diff: 3 of 120 ebuilds changed in the repositories since the merge; 2 left out of the rebuild
emerge --ask=n --oneshot --nodeps --usepkg=n --getbinpkg=n --keep-going -- =dev-libs/glib-2.88.4-r1::gentoo
```

glus runs `emerge` as the `PATH` finds it, as `glus revdep` does: `glus emerge`
tells the updates alone, and shows these versions as current. emerge builds for
the running system alone, so with `--root` of another one `e` refuses, and the
summary still gives the command.

## Options

* `--root DIR`: compare the system mounted at `DIR` instead of `/`.
* `--list`: write only the packages that changed, without their changes.
* `--json`: write one JSON object, below.
* `--no-interactive`: write the packages that changed with their changes, as
  without a terminal, rather than show them on the full-screen list.
* `-t`, `--time`: tell [how long each package takes to build](#build-times).

`PACKAGE`, such as `sys-devel/gcc` or `gcc`, limits the comparison to the
installed packages that it matches; one that matches none is an error.

## JSON

```json
{
  "changes": [
    {
      "package": "sys-devel/gcc-16.2.1_p20260926",
      "repository": "gentoo",
      "installed": "/var/db/pkg/sys-devel/gcc-16.2.1_p20260926/gcc-16.2.1_p20260926.ebuild",
      "ebuild": "/var/db/repos/gentoo/sys-devel/gcc/gcc-16.2.1_p20260926.ebuild",
      "installed_keyword": "amd64",
      "keyword": "amd64",
      "diff": ["@@ -34 +34 @@", " fi", "+PATCHES=(", "..."],
      "removed": 3,
      "added": 4
    }
  ],
  "problems": [],
  "compared": 1,
  "without_ebuild": 0
}
```

`diff` holds the lines of the changes as the text shows them after the file
names. `problems` holds the ebuilds that could not be read.

## Exit status

* 0: no ebuild changed.
* 1: some changed, even when the full-screen list left them all out of the
  rebuild.
* 2: usage or configuration errors.
* 3: incomplete: an ebuild could not be read.

After `e`, the status of emerge, or 3 when emerge built the packages but an
ebuild could not be read.

## Debian and Ubuntu

`glus ebuild-diff` serves Portage alone: it answers `only for Gentoo`.
