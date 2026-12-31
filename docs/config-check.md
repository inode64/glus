# glus config-check

`glus config-check` reviews the package files of `/etc/portage`, as
`eix-test-obsolete` does. Lines accumulate there for years: keywords for
versions that went stable long ago, unmasks of versions that are gone, lines
copied twice. It tells each line worth a review, with its file and line number,
and changes nothing but what its [full-screen list](#the-full-screen-list) is
told to delete or edit, or what [`--fix`](#fixing-the-files) rewrites:

```sh
glus config-check                   # on a terminal, the lines to review on a full-screen list
glus config-check --no-interactive  # the lines to review, written
glus config-check --uninstalled     # also those of packages that are not installed
glus config-check --json            # as one JSON object
glus config-check --diff            # what --fix would change, as diff -u
glus config-check --fix             # sort the files and take away what changes nothing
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

## The full-screen list

When standard output is a terminal, glus shows the lines to review on a
full-screen list rather than writing them, one finding to a row. Enter opens
the file of the finding in an editor, at its line; `d` deletes the line from its
file, at once. After each change glus reviews the files again, so the list never
names a line that has moved; with thousands of packages installed and long
lists of USE flags in `make.conf`, that takes some seconds:

| Key | On the list |
| --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move |
| Enter, → | edit the file at the line of the finding |
| d, Delete | delete the line |
| q, Esc, Ctrl-C | quit |

The editor saves with Ctrl-S and goes back to the list with Esc, which asks
before it drops changes that are not saved. `d` deletes the line only when the
file still holds the entry there, comments aside: when another hand changed the
file since the review, glus reviews it again and deletes nothing. A file is
written in place of the old one, with its mode, owner and group; a file that is
a link is not changed, as writing in its place would cut the link: the list
says so, and its target is to be edited by hand. On quitting, the summary names
each line deleted and each file saved:

```text
glus config-check: deleted /etc/portage/package.unmask:2: dev-lang/php:7.4
glus config-check: saved /etc/portage/package.use/local
glus config-check: 3 lines to review, of 526 lines
```

The files that a configuration manager writes, and that a change by hand would
set apart from it, can be shown and not changed: `config_readonly` in
`glus.yml` lists them as shell patterns, the list refuses Enter and `d` on them
with a note, and `--fix` leaves them. When `glus.yml` cannot be read, glus
changes no file:

```yaml
config_readonly:
  - /etc/portage/package.use/global
  - /etc/portage/package.accept_keywords/[0-8]*
```

Through a pipe, from cron or from a script, and with `--no-interactive` or
`--json`, glus writes the findings, as above. When there is nothing to review
it shows no list either, only the summary.

`d` does not delete the line of a `format` finding, which stands for the whole
file: `--fix` rewrites it. Nor does it delete a line that holds more than the
flag of its finding, as one of `make.conf`: `--fix` takes the flag away.

## Fixing the files

`glus config-check --fix` rewrites the package files, `/etc/portage/profile/package.provided`
and the lists of USE flags of `make.conf` in one format, and takes away what changes nothing. Each file
stays where it is: no rule moves to another file. `--diff` shows the change
first, as `diff -u` does, each file followed by why each value goes, and
writes nothing:

```text
--- /etc/portage/package.use/local
+++ /etc/portage/package.use/local
@@ -1,6 +1,5 @@
 # Local flags.

+dev-lang/php fpm gd
+media-video/ffmpeg x264
 net-misc/curl http2
-media-video/ffmpeg x264
-dev-lang/php gd fpm
-media-video/ffmpeg opus x264
/etc/portage/package.use/local:4: media-video/ffmpeg x264: repeated on line 6
/etc/portage/package.use/local:6: media-video/ffmpeg opus: the rest of the configuration already gives the
USE of media-video/ffmpeg-8.0::gentoo
glus config-check: 1 file to fix
```

The last finding is one line, wrapped here; `opus` is on by default in the
ebuild.

The format is that of the tools that write these files from a configuration
shared by several systems, so that a file that both write stays alike:

* The lines of an atom join in one rule, as Portage joins them, and the rules
  are ordered by atom, the operators at its start, such as `>=` and `~`, aside.
  Of two atoms as specific, Portage takes the first written: where the order by
  atom would swap two with wildcards that a package may match, or two of a
  package such as `:2` and `:1` or `<3` and `>=2`, the rules with wildcards come
  first and those of each package together, all in the order written.
* The values of `package.use`, `package.accept_keywords` and `package.license`
  are ordered by name, the sign aside, and what comes before the last `-*` goes;
  a rule of `package.license` that takes away a license beside `*` or a group
  keeps its order. In `package.use` the flags of each `NAME:` come after the
  others, as a flag after `NAME:` would be one of its values. `CPU_FLAGS_X86`,
  `QEMU_SOFTMMU_TARGETS` and `RUBY_TARGETS` keep their order. The values of
  `package.env`, `package.mask` and `package.unmask` keep their order too: the
  files of `package.env` apply in order.
* A line is 130 columns at most: a longer rule goes on in another line with its
  atom, and its `NAME:`.
* A comment goes with the rule after it, a block of comments at the top of the
  file parted from the rest by a blank line stays at the top, and those after
  the last rule stay after it. Those of a rule that goes stay too, with the rule
  after it. Other blank lines go.
* A line that Portage skips stays as it is, and is still told as `invalid`.
* In `make.conf`, the assignments of `USE` and of the variables of `USE_EXPAND`
  whose value is a list of words, in double quotes or not: `${USE}` first, then
  the values in order, in double quotes, and a longer list goes on in lines that
  end with a blank and `\` and start with four blanks. Other variables, the
  order of the assignments and the comments stay as they are; an assignment that
  holds more than words, such as `$USE`, shares its line with another or is
  expanded by another assignment is left, with a note, and so are those of a
  file that Portage reads twice, as another file of `make.conf` sources it.

What goes:

* a value that a later one of its rule repeats or undoes, as `ssl -ssl`: the
  last one is what Portage applies;
* a line that repeats another of its file word for word, but in `package.env`,
  where each file sees the variables of those before it;
* a flag of `package.use` that no version it matches declares, among those of
  the repositories and those installed;
* a flag of `package.use` whose USE the rest of the configuration already gives
  to each version it matches: the profile, `make.conf`, `package.env`, the
  default of the ebuild, `use.force` and `use.mask`, or another file of
  `package.use`. Of two files that set a flag alike, the later loses it, as a
  local file that repeats a shared one. Flags are taken away one at a time, each
  judged without those taken before, so two flags that each make the other
  needless do not both go. A rule with wildcards is not judged, nor the flag
  `test`, which `FEATURES` and the `RESTRICT` of an ebuild set too.
  `--keep-redundant` keeps these flags, for a configuration shared by several
  systems that holds them on purpose;
* a flag of `make.conf` that no ebuild of the repositories declares, nor any
  installed version, or without which every version that declares it keeps its
  USE, as the profile, `package.use` or a later assignment already give it;
  `--keep-redundant` keeps the latter. A list that is left empty stays, as
  `VIDEO_CARDS=""`: it still takes away the values of the profile. A flag named
  with a wildcard, `test`, a flag that the profile lets every ebuild use, such
  as `elibc_glibc`, and the values of `CPU_FLAGS_X86`, `QEMU_SOFTMMU_TARGETS`
  and `RUBY_TARGETS` are not judged. Where the metadata of an ebuild of the
  repositories cannot be read, as in an overlay without its cache or with one
  older than the ebuild (`egencache` or `emerge --regen` makes it), that ebuild
  may declare any flag that its code names: glus reads the ebuild and the
  eclasses it inherits, comments left out, and leaves the flags of `make.conf`
  that it finds there as words of their own, and every value of a `USE_EXPAND`
  variable that it finds named. It judges the others, and a note tells which it
  left. When it cannot tell that code, as with an eclass that is missing or
  named with an expansion, it takes no flag of `make.conf` away.

In `package.use`, the flags of a package with an ebuild whose metadata cannot be
read are left, and the summary names that ebuild, as it does for any package
that the files name.

A repository that `repos.conf` names and that is not there, or whose directory is
empty, as after a sync that failed, may hold other versions of any package: the
summary names it, and no line is judged by the versions that it matches, nor any
flag of `make.conf`.

A file or directory of `/etc/portage` that is there and cannot be read, as a link
to a shared file on a file system that is not mounted, may undo what the others
set: the summary names it, and the flags that seem to change nothing are kept,
as with `--keep-redundant`.

Once a flag goes, another that was there to undo it may change nothing: a
local `ssl` that undid a shared `-ssl`, or a flag of `package.use` that undid
one of `make.conf`. glus judges the files again as long as a flag goes, so that
a second `--fix` finds nothing to change.

Before it writes a file, glus computes again, as Portage would, what the file
decides for each version that it names, of the repositories and installed,
with the file as it is and as it would be: the USE, the keywords that it
accepts, the masks, the licenses and the files of `package.env`, and for
`make.conf` the USE of each version that declares a flag of its lists. A file
that would change any of them is left as it is, and the summary says why. A
file that is a link is not changed, nor one that `config_readonly` of
`glus.yml` matches, such as those that a configuration manager writes, nor one
that is not UTF-8 text or that `--fix` cannot write: the summary says so too,
and the other files are judged with these as they are. A file that Portage
reads by two paths, as below a `package.accept_keywords` that is a link to
`package.keywords`, is told and rewritten once; `config_readonly` leaves it when
it matches either path.

`--fix` copies each file that it changes into
`/etc/portage.before-config-fix-DATE`, below the path it has in
`/etc/portage`, out of the directories that Portage reads. It writes a file in
place of the old one, with its mode, owner and group. As each file was judged
with the others as the fix leaves them, it writes all of them or none: when
another hand changed one since the review, or one cannot be written, the others
stay or go back as they were, and the summary says why. A second `--fix` finds
nothing to change:

```text
glus config-check: fixed 1 of 1 file to fix; the files before the fix are in
/etc/portage.before-config-fix-20261212-103015
```

The plain review tells the same: each flag that `--fix` would take away as
`redundant`, or as `unused` for `make.conf`, and each file that `--fix` would
rewrite as `format`, at its first line that changes.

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
* `redundant`: a flag of `package.use` or `make.conf` whose USE the rest of the
  configuration already gives, which [`--fix`](#fixing-the-files) takes away;
  `unused` tells, for `make.conf`, a flag that no ebuild declares.
* `format`: the file is not as `--fix` writes it; `--diff` shows how.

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
  dropped it: the plain review judges it against the versions of the
  repositories, whereas `--fix` and `--diff` keep a flag declared by an
  installed version too.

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
| `--no-interactive` | Write the findings, as without a terminal, rather than show them on the full-screen list. |
| `--diff` | Write what `--fix` would change, as `diff -u`, with why each value goes; change nothing. |
| `--fix` | Rewrite the files as `--diff` shows, after a copy of them. |
| `--keep-redundant` | Keep the USE flags whose USE the rest of the configuration already gives. |

`--uninstalled` does not go with `--diff` or `--fix`.

With `--json`, each finding has its `file`, `line`, `entry`, `kind` and
`reason`; `lines` counts the lines reviewed, and `problems` tells the packages
whose ebuilds could not be read:

```json
{"findings": [{
  "file": "/etc/portage/package.unmask", "kind": "not-needed", "entry": "dev-lang/php:7.4",
  "reason": "not needed: no version it matches is masked: 7.4.33_p20261124-r1", "line": 2
}], "problems": [], "lines": 527}
```

With `--diff` or `--fix`, it has instead each of the files, also those that a
fix does not change, with its `diff` when it changes, the `findings` of what
goes, its `notes`, why it is `kept` as it is and whether it was `written`, the
`backup` of the files before the fix, and the `problems` as above. Of one file:

```json
{"backup": "/etc/portage.before-config-fix-20261212-103015", "files": [{
  "file": "/etc/portage/package.use/local", "diff": "--- /etc/portage/package.use/local\n...",
  "findings": [{
    "file": "/etc/portage/package.use/local", "kind": "duplicate", "entry": "media-video/ffmpeg x264",
    "reason": "repeated on line 6", "line": 4
  }, {
    "file": "/etc/portage/package.use/local", "kind": "redundant", "entry": "media-video/ffmpeg opus",
    "reason": "the rest of the configuration already gives the USE of media-video/ffmpeg-8.0::gentoo", "line": 6
  }], "written": true
}], "problems": []}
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
| 0 | Nothing to review: after the full-screen list, nothing left; with `--diff` or `--fix`, nothing left to change. |
| 1 | Some lines to review: after the full-screen list, some left; with `--diff` or `--fix`, changes not written. |
| 2 | Usage or configuration errors: unreadable profile, unreadable `glus.yml` (`--diff`/`--fix`), or unmounted tree. |
| 3 | Incomplete: an ebuild, repository, `/etc/portage` file or `glus.yml` was unreadable, or list re-review failed. |

A file that `--diff` or `--fix` leaves as it is, as one of `config_readonly` or in a
directory that cannot be written, does not count: the summary names it.
