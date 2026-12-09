# glus ebuild-diff

`glus ebuild-diff` tells how the ebuilds of the installed packages changed in
their repositories since Portage merged them, without a new revision. A
maintainer may fix an ebuild in place: a patch added, a configure option
changed, an eclass replaced. `emerge --update` does not see it, since the
version is the same, and the package stays built as before. Portage keeps the
ebuild it merged in `/var/db/pkg`, and glus compares it with the ebuild of the
same version in the repository that the package came from:

```sh
glus ebuild-diff                 # the packages that changed, with their changes
glus ebuild-diff --list          # only the packages
glus ebuild-diff gcc nodejs      # only those packages
glus ebuild-diff --json          # as one JSON object
```

```text
$ glus ebuild-diff gcc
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
glus ebuild-diff: to rebuild them: emerge --oneshot --nodeps =sys-devel/gcc-16.2.1_p20260926::gentoo
```

A change told is worth a look, not always a rebuild: here the patches moved
from `eapply` to `PATCHES`, which builds the same.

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
that closes its quote, so a dependency dropped from a list does not count. What
is left is compared line by line, as `diff -u` does. The ebuild may keep a
block around an assignment left out, such as an `if` around `SRC_URI`: the
`if`, `else` and `fi` lines show then without the lines between them.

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

glus changes nothing. The summary gives the command that rebuilds the packages
that changed, each from its repository and without their dependencies:

```sh
emerge --oneshot --nodeps =sys-devel/gcc-16.2.1_p20260926::gentoo
```

`--oneshot` leaves the world file as it was.

## Options

* `--root DIR`: compare the system mounted at `DIR` instead of `/`.
* `--list`: write only the packages that changed, without their changes.
* `--json`: write one JSON object, below.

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
* 1: some changed.
* 2: usage or configuration errors.
* 3: incomplete: an ebuild could not be read.

## Debian and Ubuntu

`glus ebuild-diff` serves Portage alone: it answers `only for Gentoo`.
