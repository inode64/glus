# glus config-check

`glus config-check` reviews the package files of `/etc/portage`, as
`eix-test-obsolete` does, without changing anything. Lines accumulate there for
years: keywords for versions that went stable long ago, unmasks of versions
that are gone, lines copied twice. It tells each line worth a review, with its
file and line number:

```sh
glus config-check                # the lines to review
glus config-check --uninstalled  # also those of packages that are not installed
glus config-check --json         # as one JSON object
```

```text
/etc/portage/package.accept_keywords/global:8: sys-process/btop: not needed: each version it matches is
accepted without it: 1.4.6, 1.4.7
/etc/portage/package.accept_keywords/local:23: dev-ml/alcotest-lwt **: nothing matches it, neither an
ebuild of the repositories nor an installed package
/etc/portage/package.unmask:2: dev-lang/php:7.4: not needed: no version it matches is masked: 7.4.33_p20261124-r1
/etc/portage/package.mask/php:1: >=dev-lang/php-8.5.0: repeats /etc/portage/package.mask/global:1
/etc/portage/package.use/local:15: sys-apps/fwupd flashrom gnutls protobuf: no version it matches has the
USE flags flashrom, protobuf: 2.1.7, 2.1.8, 2.1.9, 2.1.10
glus config-check: 5 lines to review, of 527 lines
```

Each finding is one line; the first two and the last are wrapped here.

## What it tells

It reads `package.accept_keywords` and the older `package.keywords`,
`package.mask`, `package.unmask`, `package.license`, `package.use` and
`package.env`, files or directories, in the order Portage reads them:

* `invalid`: Portage skips it with a warning: its atom does not parse, a line of
  `package.mask` or `package.unmask` holds more than one atom, or an atom of
  `package.use` or `package.accept_keywords` holds USE dependencies. `glus
  emerge` skips it too.
* `no-ebuild`: its atom matches no ebuild of the repositories. The installed
  versions that it matches, if any, are named: keywords and unmasks do nothing
  for them.
* `not-needed`: a line of `package.accept_keywords` whose versions the
  configuration accepts without any such line, as the global `ACCEPT_KEYWORDS`
  and the profile already do; a line of `package.unmask` whose versions
  nothing masks; or a line of `package.license` whose versions have no license
  that `ACCEPT_LICENSE` does not accept, whatever their USE flags.
* `unused`: a line of `package.use` with USE flags that no version it matches
  declares, as after a package dropped one, or a line of `package.license` with
  licenses that no version it matches has. Portage takes such a flag or license
  and does nothing with it.
* `duplicate`: it repeats an earlier line word for word, in the same file or in
  one that Portage joins with it, as `package.keywords` and
  `package.accept_keywords`, and no line of its atom between them may undo it:
  one that takes values away, such as `-gd`, `-atom` of `package.mask`, or any
  line of `package.env`, whose files apply in order.
* `missing-file`: a line of `package.env` names a file that `/etc/portage/env`
  does not hold.
* `uninstalled`: with `--uninstalled`, its atom matches ebuilds but no installed
  package.

The kind is in the JSON answer; the text tells the reason alone.

A line whose atom has wildcards, such as `dev-python/*`, is only checked for
repeats: the ebuilds it matches are not listed. A line of `package.mask` or
`package.unmask` that starts with `-` takes back a line of the profile, and is
not judged. A line of `package.accept_keywords` that takes a keyword away, such
as `-~amd64`, changes what the others accept: neither it nor the other lines
that match its versions are told as not needed.
An atom whose version ends in the build of a binary package, such as
`=cat/pkg-1.0-3`, takes that binary package alone with `=`, which no ebuild is,
and is not judged; another operator leaves the build aside. `package.license`
takes no build: such a line is `invalid`.

The keywords and the masks are those of `glus emerge`, which follows Portage's
rules: the profile stack, the masks of the repositories, and the order and
specificity of the lines.

## Before removing a line

A line told is worth a look, not a deletion:

* A line that is not needed today may be there for a version to come, as a
  keyword for the next testing version of a package that the user follows.
* A line for a package that is not installed may belong to a configuration
  shared by several systems, which is why `--uninstalled` is needed to tell it.
  Masks are never told for that: a mask keeps out a package that is not
  installed.
* Lines of `package.use` with the same atom add their flags together: only a
  line repeated word for word is told.
* A flag of `package.use` that no version declares may be meant for a version
  to come, or for one that the user keeps installed after the repositories
  dropped it: the versions it is judged against are those of the repositories.

A flag of `package.use` counts as declared when the `IUSE` of a version it
matches has it, eclasses included, or when the profile lets every ebuild use
it, as `IUSE_IMPLICIT` and the values of `USE_EXPAND_IMPLICIT`, such as the
architecture, `elibc_glibc` and `kernel_linux`. As in Portage, `NAME:` names the
`USE_EXPAND` variable of the flags that follow it on the line, so that
`PYTHON_TARGETS: python3_13` is the flag `python_targets_python3_13`; that of a
variable without prefix too: `ARCH: amd64` is `arch_amd64`, not `amd64`. A line of
`package.license` that takes licenses away, such as `-GPL-2`, changes what the
others accept: neither it nor the other lines that match its versions are told
as not needed.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Review the system mounted at `DIR` instead of `/`. |
| `--json` | Write one JSON object: the findings, the lines reviewed and the problems. |
| `--uninstalled` | Also tell the entries that match no installed package, but masks. |

With `--json`, each finding has its `file`, `line`, `entry`, `kind` and
`reason`; `lines` counts the lines reviewed, and `problems` tells the packages
whose ebuilds could not be read:

```json
{"findings": [{
  "file": "/etc/portage/package.unmask", "kind": "not-needed", "entry": "dev-lang/php:7.4",
  "reason": "not needed: no version it matches is masked: 7.4.33_p20261124-r1", "line": 2
}], "problems": [], "lines": 527}
```

When a repository or the profile lies on an entry of `/etc/fstab` with `noauto`
that is not mounted, such as a `/usr/portage` shared over NFS that
`glus update` mounts only while it runs, `glus config-check` stops with status
2 and names the mount point: below it lies an empty directory or an old copy,
not the tree. Entries without `noauto` are mounted when the system boots, and
are not checked.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Nothing to review. |
| 1 | Some lines to review. |
| 2 | Usage or configuration errors, such as a profile that cannot be read or a tree that is not mounted. |
| 3 | Incomplete: the metadata of an ebuild could not be read, and the entries of its package were not judged. |
