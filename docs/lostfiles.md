# glus lostfiles

`glus lostfiles` lists the files of a Gentoo system that no installed package
records and no rule expects: leftovers of removed packages, files copied by
hand, configuration backups and other clutter. A scan only reads: besides the
package database and the configuration it needs, such as `/etc/passwd`,
Portage's `make.conf`, the `tmpfiles.d` files and the units of systemd, it never opens a regular file. Nothing
is deleted but from
the [interactive list](#interactive-list), one path at a time, after a
confirmation unless [`confirm_delete`](#settings-file) or `--confirm-delete=false`
turn it off.

```sh
glus lostfiles                     # one path per line
glus lostfiles --long --human      # with type, mode, size and date
glus lostfiles --json > scan.jsonl # for scripts
glus lostfiles -i                  # browse, delete and exclude
glus lostfiles --explain /usr/bin/foo
```

By default it scans `/bin /etc /lib /lib32 /lib64 /opt /sbin /usr /var`, and
the entries of `/` itself: a file left there, or a directory that nothing
expects, is reported as anywhere else. It does not enter the other directories
of `/`, such as `/boot`, `/home` or `/srv`, nor what is mounted there: name them
to scan them, or scan `/`. On a merged-usr system `/bin`, `/lib` and `/lib64`
are links into `/usr`, which is scanned once. `--explain` judges a path as such
a scan does, and says when it is outside the paths of the scan.

## What a scan reports

A scan walks the directories that packages record. For each entry:

1. A rule that covers it hides it and everything below it.
2. A state directory, keep directory, kernel tree or directory that a
   `tmpfiles.d` entry or a unit of systemd creates for a program's data hides
   what it holds (see [Policies](#policies)).
3. A path that a package records, as a file, a link, a link target or a
   directory above such a path, that a `tmpfiles.d` entry or a unit of systemd
   creates or, with `--accept-open`, that a service holds open, is not
   reported; such a directory is entered.
4. Anything else is lost:
   * `file`: a regular file;
   * `dir`: a directory, reported alone unless `--expand` is given;
   * `symlink`: a link to something that exists, or whose target cannot be told
     (see [Broken links](#broken-links)). A link to a recorded path is not
     reported unless `--strict` is given, since `eselect` and similar tools make
     such links;
   * `broken`: a link whose target does not exist;
   * `special`: a FIFO, socket or device node.

Paths are matched with every directory resolved within the scanned tree, so on
a merged-usr system `/bin/foo` is checked as `/usr/bin/foo`.

### Broken links

A link whose target does not exist is reported as `broken` even when a package
records it, a rule covers it or a policy expects it, with the hint `recorded`
or `expected`: the link that enables a service that is no longer installed, an
`/usr/src/linux` whose sources are gone, or a link that a package installs
broken. Below `/etc`, `/lib/modules` and `/usr/lib/modules` a scan also enters
the directories that rules and policies hide, and looks there for broken links
alone, such as those in `/etc/systemd/system/*.wants` or the `build` link of
the modules of a kernel whose sources were removed. Elsewhere it does not enter
them: such directories, as `/var/www` or a database, can hold far more than a
scan reads otherwise. Nor does it look for them in the initramfs overlay of
genkernel (see [Portage directories](#portage-directories)): its links point
into the initramfs, as `usr/bin/modprobe` to `kmod`, not into the system.

Nor is a link that a package records into a path that the filters of dpkg
leave out, `path-exclude` in `/etc/dpkg/dpkg.cfg.d`: the container images of
Ubuntu leave out the manuals and most of `/usr/share/doc`, so the link of one
manual to another leads nowhere by design.

On Ubuntu, neither is a link to a translation that the language packs ship, such
as those of `/usr/share/help/de` into `/usr/share/help-langpack`: Ubuntu takes
the translations out of its packages, which keep the links, so those of a
language without its pack lead nowhere. A link to a translation that a package
records is still reported.

`/dev`, `/proc`, `/run` and `/sys` hold what the running system creates, so in
a tree that is not the running system, scanned with `--root`, a link into them
that a package records or a rule or a policy expects, such as `/var/lock` to
`/run/lock`, is not reported.

Nor is a link into a file system that `/etc/fstab` of the tree mounts on
demand, with the option `noauto`, while it is not mounted: what it leads to
cannot be told, as for `/etc/portage/make.profile` into a `/usr/portage`
shared over NFS that [`glus update`](update.md) mounts while it runs. The
mount point of any entry of that `/etc/fstab`, an empty directory while it is
not mounted, is not reported either: removing it would make the next mount
fail.

### Mounts

The mount table is read before any entry is touched: opening an automount
point mounts it, and a dead network mount blocks. A scan never enters network,
automounted, FUSE, overlay or memory file systems, and enters mounts of local
disk file systems below the scanned paths only with `--cross-mounts`. Skipped
mounts are reported. A scanned path that is itself a local mount, such as a
separate `/var`, is scanned. Without a mount table, as in a chroot without
`/proc`, a directory on another device than its parent is skipped as a mount,
and a lost directory is removed only from the file system of its parent. While
there is a mount table that cannot be read, nothing is removed: only the table
tells the bind mounts.

### Damaged records

A line of a package's `CONTENTS` that cannot be read, as one that a crash or a
full disk cut, records a path that then reads as lost. So do all those of a
`CONTENTS` left empty, when `SIZE` tells that the package has files. The scan
names those packages and is incomplete, with exit status 3, and `--interactive`
deletes nothing but the directories of [interrupted merges](#merges-in-progress)
until the packages are merged again.

The same goes for the configuration that makes a scan expect paths, `/etc/fstab`,
the `tmpfiles.d` files and the service units of packages, when it is there and
cannot be read, as by a user: the scan names the files.

A category or a package of `/var/db/pkg` may be a link to a directory
elsewhere, which Portage follows too. While the link of a package leads nowhere,
the package counts as a [merge in progress](#merges-in-progress).

### Merges in progress

Files that a running `emerge` is merging are on disk but not yet recorded, so a
scan refuses to start while a merge is in progress (`--force` overrides it), and
reports an incomplete scan when the package database changes during the scan.

A merge that stopped, because `emerge` was killed or the system went down,
leaves its `-MERGING-` directory in `/var/db/pkg`, which Portage removes only
when it merges that version again. It is no merge in progress once no `emerge`
or `ebuild` process runs, as `/proc` of the tree shows, and the directory has
not changed for an hour: the files that the merge copied are lost. Where the
processes of root cannot be seen, as by a user while `/proc` has `hidepid`,
every `-MERGING-` directory counts as a merge in progress. A scan that reaches
`/var/db/pkg` reports the directory of such a merge with the hint
`interrupted_merge`, though the rules cover the database: Portage reads it for
nothing, and it can be removed like any lost path. `--explain` tells whether
the package is installed in another version; one that is not, as after an
install that did not end, may be wanted again, and merging that version
replaces the directory. [`glus doctor`](doctor.md) lists them.

### Init system

Rules with `init:` conditions and the state directories of systemd depend on
the init system that boots the scanned tree. `--init auto`, the default, takes
systemd when the tree has `/run/systemd/system`, which a system that systemd
booted has even when the kernel command line names it and `/sbin/init` is
another program, or when `/sbin/init` runs systemd; else OpenRC when it is
installed, else systemd when it is installed. A tree that is not running has
nothing in `/run`. `--init openrc` or `--init systemd` sets it when the
detection is wrong, and so does `init:` in the
[settings file](#settings-file). The files systemd and its
services write while they run, such as those in `/var/lib/systemd` and
`/var/log/journal`, are expected only under systemd: under OpenRC they are
reported, even with `sys-apps/systemd` installed.

### Settings file

`/etc/portage/lostfiles.yml` within the scanned tree, or
`/etc/glus/lostfiles.yml` on Debian and Ubuntu, holds the settings of that
system, so that its scans need no options. `make install` puts the
default one, [`conf/lostfiles.yml`](../conf/lostfiles.yml), in place; without the file
the defaults of the options apply.

```yaml
# The init system: auto (detected), openrc or systemd. --init overrides it.
init: openrc

# Take what services hold open as recorded, as --accept-open does.
accept_open: true

# Delete at once in --interactive, as --confirm-delete=false does.
confirm_delete: false

# Patterns of paths that are expected here, as -e takes them.
exclude:
  - /srv/backup/
  - /var/lib/myapp/**/*.tmp
  - '/srv/old #1/'  # quoted: " #" would start a comment
```

* `init` takes `auto`, `openrc` or `systemd`; `--init` overrides it.
* `accept_open` takes `true` or `false` (the default): `true` turns
  [`--accept-open`](#policies) on for the scans of the running system, those
  with `--root /`. The settings of a tree mounted elsewhere describe a system
  that is not running there, so they do not turn it on. `--accept-open=false`
  turns it off for one scan, and `--strict` too.
* `confirm_delete` takes `true` (the default) or `false`: `false` makes
  `d` in the [interactive list](#interactive-list) delete at once, without
  asking for a `y`. `--confirm-delete=false` does the same for one run, and
  `--confirm-delete` asks again. `c` in the list turns the question on or off
  until the list closes.
* `exclude` lists patterns with the syntax of [rules](#format); `-e` adds
  more. `--explain` and `--list-rules` name them as
  `/etc/portage/lostfiles.yml:LINE`, or `/etc/glus/lostfiles.yml:LINE`.
* The file is YAML. An error in it, an unknown or repeated key, or a value
  that its key does not take, such as a list under `init`, stops the command
  with exit status 2 and names the line.

## Policies

These hide paths that are expected but that no rule could describe in general.
`--strict` turns them all off.

* **State directories** (`--no-statedirs` turns them off): a directory below
  `/var/cache`, `/var/db`, `/var/dcc`, `/var/lib`, `/var/log` or `/var/spool`
  that exactly one package other than `sys-apps/baselayout` records holds that
  program's data, so its contents are not reported. Those of `sys-apps/systemd`
  count only when systemd is the init system (see [Init system](#init-system)).
* **Keep directories** (`--no-keepdirs`): the same for a directory below those
  prefixes where the package installed its own `.keep_<category>_<name>-<slot>`
  file.
* **Kernels** (`--no-kernels`): the modules in `/lib/modules/<release>` of the
  running kernel and of every kernel with an image in `/boot`, and the source
  trees they were built from, are not reported. When `/boot` cannot be read,
  as when it is in fstab and not mounted, or holds an image whose name tells no
  release, such as the `vmlinuz` of a `make install` without `installkernel`,
  or only the numbers of one, as a `kernel-6.6.13` that may boot
  `6.6.13-gentoo`, none of the kernels is reported. The entries of the boot loader and the unified kernel images, in
  `loader/entries` under `/boot`, `/efi` or `/boot/efi`, or in `EFI/Linux` under
  these or `/boot/EFI`, count as images when their names end with the release,
  as those of `kernel-install` do, and so do the kernels that the firmware boots
  without a boot loader, such as `EFI/Gentoo/kernel-6.12.58-gentoo.efi`. While
  one of them names no kernel with modules, or one of those directories cannot
  be read and the others hold entries or `/boot` holds no image, none of the
  kernels is reported. A kernel source tree that a package records but no
  installed kernel uses is reported as one `dir` line with the hint
  `kernel_build_outputs`, summarizing its build outputs instead of listing
  thousands of object files.
* **tmpfiles.d** (`--no-tmpfiles`): what the `tmpfiles.d` entries of installed
  packages create (types `d`, `D`, `v`, `q`, `Q`, `f`, `F`, `L`, `p`, `c`, `b`
  and `C`, with what the directory that a `C` copies holds), and the directories
  above it, count as recorded. The files read are
  those that `systemd-tmpfiles` reads for the names that packages record in
  `/usr/lib/tmpfiles.d`: a file of the same name in `/etc/tmpfiles.d` or
  `/usr/local/lib/tmpfiles.d` replaces the package's, and a link to `/dev/null`
  masks it. A file that no package records, such as a leftover of a removed
  one, is not read. A directory that the entries create below the state
  prefixes holds the program's data, so its contents are not reported either,
  unless entries of another package create it too or another package records
  it, as with `/var/lib/misc`. Only the specifiers of system directories
  (`%S`, `%C`, `%L`, `%t`, `%T`, `%V`, `%E`, `%%`) are expanded; entries with
  others, such as `%m`, or with quoted paths are skipped. The files of
  `sys-apps/systemd` count only when systemd is the init system.

  When systemd is the init system, the same goes for the directories that the
  service units of installed packages make it create when it starts them:
  `ConfigurationDirectory=` below `/etc`, `StateDirectory=` below `/var/lib`,
  `CacheDirectory=` below `/var/cache` and `LogsDirectory=` below `/var/log`,
  as `/etc/colord` and `/var/cache/colord` for `colord.service`. With
  `DynamicUser=` the last three go below `private/` of their directory, and
  their names are links to them; `dir:link` also expects the link, with or
  without flags after it, as in `dir:link:ro`. The units
  read are found as the `tmpfiles.d` files are, in `/etc/systemd/system`,
  `/usr/local/lib/systemd/system`, `/usr/lib/systemd/system` and
  `/lib/systemd/system`; drop-ins are not read, and words with specifiers,
  such as `%i` of a template, are skipped. What the administrator puts in a
  configuration directory is still reported.
* **Open files** (`--accept-open` or `accept_open: true` in the
  [settings file](#settings-file), off by default): the files that services
  of installed packages hold open, and the directories above them, count as
  recorded. Like `--in-use`, it reads `/proc` of the running system, so it
  goes with `--root /` and needs root to see every process. A service is a
  process in the mount namespace of the scan whose program exactly one
  package records, run without a controlling terminal: an editor or a `tail`
  started from a shell would otherwise vouch for the lost file it shows. An
  interpreter (a package of `app-shells`, `dev-java` or `dev-lang`, or
  `net-libs/nodejs`; on Debian and Ubuntu, a shell such as `bash`, `dash` or
  `busybox`, `perl`, `nodejs`, or a package whose name begins with that of
  its language, such as `python3.13-minimal`, `ruby3.3`, `php8.4-cli`,
  `lua5.4`, `tcl8.6` or `openjdk-21-jre-headless`) is the service of the
  package that records the script
  it runs, of none when an argument names a file that no package records, as
  a script copied by hand, and else of its own package; a relative argument
  names a file of the working directory of the process. What counts is what the
  service may write: the descriptors it opened for writing, the UNIX sockets it
  listens on and the files it maps shared and writable. What it only reads may
  be another program's, as the logs that a log shipper reads; neither its
  working directory nor the code it maps, such as a library or a plugin, counts
  either. `--explain` names the service, as in `held open by app-misc/foo-1
  (food, pid 812)`; a file that a package records keeps that reason, and the
  scan itself vouches for nothing. A scan
  sees only the files open at that moment: what a service opens now and then
  is still reported.

## Rules

Rules come from these places, in this order:

1. the rule files shipped with glus, in
   [`lostfiles/rules/defaults`](../lostfiles/rules/defaults);
2. the system's own rules in `/etc/portage/lostfiles.rules` within the scanned
   tree, or `/etc/glus/lostfiles.rules` on Debian and Ubuntu (`--config-dir`
   changes it): its `*.conf` files, in subdirectories too,
   in name order. They add to the shipped files, so the rules of a system for an
   application go in a file laid out like the shipped one, such as
   `/etc/portage/lostfiles.rules/net-dns/bind.conf` with a `[net-dns/bind]`
   header, and the shipped rules of `net-dns/bind` still apply.
   `--no-default-rules` leaves the shipped files out;
3. files given with `-E FILE` (or `--excludeconfig FILE`), in order;
4. single patterns given with `-e PATTERN`;
5. the [directories of Portage](#portage-directories) that the configuration of
   the scanned tree sets, on Gentoo, and those of the logs and the lock of
   `glus update`;
6. the `exclude` list of the [settings file](#settings-file).

`--list-rules` lists them all and tells which apply to the system;
`--check-rules` checks their syntax. [`glus qcheck`](qcheck.md) reads the rule
files of the first two places, so a recorded file that they cover may change
without being reported.

### Portage directories

The directories that variables of Portage name are expected only where the
configuration of the scanned tree puts them, so one that the system no longer
uses, such as an old `/var/cache/distfiles` after `DISTDIR` moved, is reported.
The rules come from the values that `make.globals` and `make.conf` give the
variables, as `emerge` reads them but without the environment of the scan
(profiles do not set them), and from the repositories of `repos.conf`. Where a
variable is empty, Portage's own default applies. The logs of
[`glus update`](update.md) and its lock come likewise from `glus.yml`, or
`glus.conf`, in `/etc/portage`, without the environment either, and the
initramfs overlay of genkernel from `/etc/genkernel.conf`, without running it.
The rules apply when `sys-apps/portage` is installed, that of `CCACHE_DIR` when
`dev-util/ccache` is and that of `INITRAMFS_OVERLAY` when
`sys-kernel/genkernel` is; those of glus always apply, as glus may be installed
without `emerge`:

| Source | Default | Expected |
| --- | --- | --- |
| each repository of `repos.conf`, `PORTDIR` and `PORTDIR_OVERLAY` | | its location |
| `DISTDIR`, `PKGDIR`, `RPMDIR`, `PORTAGE_DEPCACHEDIR` | | the directory |
| `PORTAGE_LOGDIR`, or `PORT_LOGDIR`, its older name | `/var/log/portage`, `elog/` alone | the directory |
| `EMERGE_LOG_DIR` | `/var/log` | `emerge.log`, `emerge-fetch.log` and their rotations, as `emerge*` |
| `PORTAGE_TMPDIR` | | its `portage` subdirectory, where Portage builds |
| `CCACHE_DIR` | `$PORTAGE_TMPDIR/ccache` | the directory |
| `glus webapps`, which records each package whose `emerge --config` it ran | | `/var/lib/glus` |
| `log_dir` of `glus.yml`, as `GLUS_LOG_DIR` | `/var/log/glus` | the directory |
| `lock_file` of `glus.yml`, as `GLUS_LOCK_FILE` | `/run/lock/glus.lock`, on a tmpfs | the file |
| `INITRAMFS_OVERLAY` of `/etc/genkernel.conf` | none | the directory |

`make.globals` sets `DISTDIR`, `PKGDIR`, `RPMDIR` and `PORTAGE_TMPDIR`, and
`PORTAGE_DEPCACHEDIR` defaults to `/var/cache/edb/dep`, which
`10-portage.conf` expects with the rest of `/var/cache/edb`. Without a log
directory Portage keeps no build log, and elog saves its messages in
`/var/log/portage/elog`. An overlay that genkernel gets with
`--initramfs-overlay` is not known: name it in `genkernel.conf`, or write a
rule for it.

The directories that lead to each expected path count as recorded, as `dir`
lines make them, since no package records one made for it: `/etc/genkernel`
for `/etc/genkernel/overlay` is not reported, but what else it holds is.

`--list-rules`, `--explain` and `--rules-test` name each rule after its
source, as `DISTDIR: /srv/distfiles/` or
`repository gentoo: /var/db/repos/gentoo/`. A variable that is not an absolute
path, and a repository whose location does not exist, give no rule. A
`make.conf` or `repos.conf` that cannot be read stops the command with exit
status 2, and so do a `glus.yml` that `glus update` refuses and a
`genkernel.conf` that glus cannot read without running it, such as one whose
`INITRAMFS_OVERLAY` runs a command.
`--no-default-rules` leaves these rules out with the shipped files, and so do
`--check-rules` and `--rules-test` with `--installed`, which check rules for
no tree.

### Format

```text
# A comment takes a whole line.
/etc/ld.so.cache                          applies on every system
[sys-process/cronie | sys-process/fcron]  applies when one of these packages is installed
/var/spool/cron/
[!sys-apps/systemd]                       applies when the package is not installed
[init:openrc]                             applies under this init system
[os:debian]                               applies on this distribution and those that derive from it
[openssh-server]                          applies when this package of dpkg is installed
[*]                                       applies on every system again
/var/log/messages*
/usr/lib*/python3.*/**/__pycache__/
dir /var/cache                            a directory expected like a recorded one
generated /usr/share/fonts/**/fonts.dir   made by a tool from the files around it
[dev-db/postgresql]
/etc/postgresql-${MAJOR}/pg_hba.conf      once for each installed version
```

* A header applies to the lines below it until the next header. It holds when
  any of its alternatives does: an installed package (`category/name`, or its
  name alone for a package of dpkg), a package that is not installed
  (`!category/name`), the init system (`init:openrc`, `init:systemd`, or
  `!init:…`) or the distribution (`os:gentoo`, `os:debian`, `os:ubuntu`, or
  `!os:…`). `os:` names an `ID` of `os-release`, and holds too on the
  distributions whose `ID_LIKE` names it, as `os:debian` on Ubuntu, and
  `os:debian` on those whose `ID_LIKE` names Ubuntu alone; a tree
  without `os-release` is taken for the distribution of its package database.
  `[*]` always holds.
* A pattern is an absolute path. Each component is matched with Go's
  [`path.Match`](https://pkg.go.dev/path#Match): `*`, `?`, `[…]` and `\` escapes
  within one name, where `*` also matches names that start with a dot. A `**`
  component matches any number of components, none included.
* A pattern that ends in `/` matches directories only.
* A pattern that matches a directory covers everything below it.
* A `dir` line matches directories only, and makes them count as recorded: the
  directory is not reported, and what it holds is still checked. It suits
  directories such as `/var/cache` that the system creates without recording
  them.
* A `generated` line covers what it matches as a plain line does, and says that
  a tool makes it from the files around it, as `mkfontdir` makes `fonts.dir`
  from the fonts of its directory: an index, a cache or compiled data, made
  again when those files change. Such a file serves nothing once the directory
  that holds it is lost, so it does not keep that directory from
  [deletion](#interactive-list). Configuration and state that a program or its
  administrator writes take a plain line, which does.
* Leading directories without wildcards are resolved within the scanned tree
  when the rules are compiled, so `/lib/modules` also works on a merged-usr
  system. Directories with wildcards are not: write `/usr/lib*/…` rather than
  `/lib*/…` for paths that live under `/usr` on a merged-usr system.
* Below a header with a package, a pattern may use the macros of its version:
  `${PV}`, the version without its revision, such as `3.14.10_p1`, and
  `${MAJOR}` and `${MINOR}`, its first two numbers, such as `3` and `14`. The
  pattern then stands for one pattern for each installed version of the
  packages of the header, so it covers what those versions write and not what a
  removed one left: `[dev-lang/python]` expects
  `/usr/**/__pycache__/*.cpython-${MAJOR}${MINOR}.*pyc`, the bytecode of the
  installed versions alone. A version without a value for a macro, such as `18`
  for `${MINOR}`, gives no pattern. `--list-rules` shows each pattern as the
  versions write it, and as written when no version applies.
* Rules only ever hide paths, so their order only changes which one an
  explanation names.
* No pattern hides a pending configuration update (`._cfg0000_name`): it is
  reported until `etc-update` or `dispatch-conf` merges it. A rule that covers
  its directory still does.
* No pattern hides a [broken link](#broken-links) that it names. A rule that
  covers its directory hides it only outside `/etc`, `/lib/modules` and
  `/usr/lib/modules`, or in the initramfs overlay of genkernel.

### Testing rules

`--rules-test FILE` tells which rule covers each path listed in FILE, one per
line, and exits with status 1 when one does (a directory is written with a
trailing `/`, and one that a `dir` line expects is listed as `expected`): give it the paths that must stay
visible, such as garbage found on other hosts, to check that a new rule hides
none of them. With `--installed LIST` (one `category/name` per line, or
`category/name-version` for the rules that use version macros, or the name of
a package of dpkg) and
`--init NAME`, conditions are evaluated for another system, without reading
this one's package database; there `--init auto` leaves the init system
unknown, so only `!init:…` conditions hold.

## Output

* Plain: one path per line, directories with a trailing `/`. A name with
  control characters or bytes that are not UTF-8 is written in bash's `$'…'`
  form. Notes about skipped mounts, unreadable paths and incomplete scans go to
  standard error.
* `-0`: each path, unquoted and without a trailing `/`, followed by a NUL byte.
* `-l`, `--long`, `--verbose`: type, mode, size, date, path, link target, the
  number of entries of a summarized directory and hints. `--human` prints sizes
  as `4.0K`, and `--age` prints ages such as `3d` instead of dates.
* `--json`: [JSON Lines](https://jsonlines.org/), described below.
* `-i`, `--interactive`: the [interactive list](#interactive-list).
  `--confirm-delete=false` deletes there without asking for a `y`, and
  `--confirm-delete` asks even when the [settings file](#settings-file) says
  not to.
* `--dir-sizes` summarizes what each lost directory holds.
* `--report-pruned` also reports what rules and policies hide.
* `--summary` prints counts and the duration on standard error.

### Interactive list

`-i`, `--interactive` scans, then lists the lost paths on the terminal, one per
line as `ls -l` shows them: permissions, owner and group (named by the scanned
tree's `/etc/passwd` and `/etc/group`), size (of everything a lost directory
holds), date of the last change, its age as `--age` prints it (`5m`, `3h`,
`12d`, `3mo`, `2y`) and path. A link is followed by its target, and a line
ends in notes after `#`: `broken` for a [broken link](#broken-links), then the
[hints](#json-lines). It draws on `/dev/tty`, so it needs a terminal, and
writes nothing to standard output.

Colours single out the paths to look at, and their notes say the same in
words: red for a broken link, and yellow for what deleting would not settle or
could harm, a pending configuration update (`config_protect_pending`, which
`etc-update` merges), a path that a process holds open (`in_use`) and one whose
owner the tree does not define (`unknown_owner`).

A line of column names heads the list, with an arrow on the column it is sorted
by: at first the path, in the order a walk of the tree gives (a directory's
entries before the names that extend its own). Paths that tie in another order
keep the order by path, and the cursor stays on its path when the order changes.

| Key | Action |
| --- | --- |
| `↑` `↓` `k` `j` | Move one line. |
| `PgUp` `PgDn` | Move one page. |
| `Home` `End` `g` `G` | Go to the first or the last path. |
| `n` | Sort by path; again, in reverse. |
| `s` | Sort by size, the largest first; again, the smallest first. |
| `t` | Sort by date, the newest first; again, the oldest first. |
| `o` | Sort by owner and group; again, in reverse. |
| `Enter` | Edit the file, when it is text: see [the editor](#editor). |
| `d`, `Delete` | Delete the path, a directory with everything below it, after a `y` unless the question is off. |
| `c` | Turn the question before a deletion on or off, until the list closes; the key line says which. |
| `Shift` and a move | Select the paths that the cursor passes, for `d` to delete them all; see below. |
| `x` | Exclude the path: add it to the `exclude` list of the [settings file](#settings-file); not a broken link or the directory of an interrupted merge, which a scan reports all the same. |
| `X` | Exclude the directory that holds the path, after a `y`; what a scan reports in it all the same stays. |
| `p` | List the packages that use the directory, or the directory that holds the path. |
| `?`, `h`, `F1` | List every key, those of the editor too; the same key, `q` or `Esc` go back. |
| `q`, `Esc`, `Ctrl-C` | Leave the list. |

`Shift` with `↑`, `↓`, `PgUp`, `PgDn`, `Home` or `End` selects the paths from
the one where the cursor was to the one it reaches, and the status line counts
them and their size. `d` then deletes them all, after one `y` unless the
question is off. A selected link goes before the selected path it points
to and the selected directories above that path, so a service link can be
removed before its script. Each path is checked again at deletion time. If a
link itself has already disappeared, its entry leaves the list without counting
as a deletion. A missing target alone leaves the link available for deletion. A
refused path stays on the list. The status line tells how many went, and a page
tells why each refused one did not. Any other key unselects them, as if `Shift`
were released. The Linux console sends no `Shift` with the arrows, and
some terminals keep `Shift` with `PgUp` and `PgDn` to scroll their own history.

An exclusion adds the path as a pattern that matches it alone, its wildcard
characters escaped and with a trailing `/` for a directory, and keeps the rest
of the settings file as it is. It adds to a list written one item per line
after a dash, and leaves a list written as `[…]` unchanged, with an error. A
name that YAML cannot hold, with bytes that are not UTF-8 or with control
characters, belongs in a [rule file](#rules) instead.

`p` lists the installed packages that use a directory, the selected one or the
one that holds the selected file or link: those that record it, a link to it or
a path below it, as `--explain` names them. The packages whose files keep a lost
file company tell where it may come from; no package uses a lost directory, and
the status line says so. It reads the `CONTENTS` of every package, so it takes a moment. The keys
that move through the lost paths scroll the packages, and `p`, `q` or `Esc` go
back to the lost paths.

A deletion deletes nothing unless all of these hold when the `y` comes, or the
`d` when the list does not ask ([`confirm_delete`](#settings-file)):

* no package merge is in progress, and the package database is the one the
  scan read;
* the path is the file the scan saw, not another one put in its place nor,
  for a regular file, one written since;
* the path is still lost, as `--explain` tells, and no package records it: a
  broken link that a package records is the package's to fix, and reinstalling
  it puts the link back;
* the records of every package, and the configuration that makes a scan expect
  paths, could be read ([damaged ones](#damaged-records) may hold the path);
* nothing uses the path, nor a path below a directory, as the system is when
  the deletion comes, with or without `--in-use`: it is not a mount point and
  holds none, nor is it what a bind mount shows at another path too, and what
  uses it through another mount of its file system counts; it is not
  an active swap file, the file behind a loop device nor a directory that the
  NFS server exports, as `/proc/fs/nfs/exports` and `/var/lib/nfs/etab` list them;
  `/etc/fstab` does not name it, as a swap file that is off, the image of a mount
  with `noauto` or the credentials of a share; no
  running process holds it open, as a descriptor, a working directory, a mapped
  file or the UNIX socket that it listens on (only root sees the processes of
  every user); and no file of OpenRC or systemd names it or links to it,
  whichever of them boots the system, unless its service neither runs nor starts
  ([below](#services-that-do-not-run)):
  the init scripts, their settings and the local scripts of `/etc/init.d`,
  `/etc/conf.d`, `/etc/default` (that of Debian) and `/etc/local.d`, the
  runlevels of `/etc/runlevels`, and the units, their drop-ins and the links that
  start them below `/etc/systemd`, `/run/systemd` and `/usr/lib/systemd`, with
  the files elsewhere that a link there leads to, as those of `systemctl link`.
  While one of these files is there and cannot be read, nothing is deleted, since
  it may name the path;
* below a directory, nothing is recorded, expected by a rule, a state directory
  or a `tmpfiles.d` entry, nor on another file system: a scan
  reports a lost directory without looking inside, so a rule that expects a file
  in it keeps the whole directory. A `dir` line does not: the directories it
  matches count as recorded only where the scan reaches them, so the
  `__pycache__` that `[dev-lang/python]` expects does not keep the
  `/usr/lib/python3.13` that a removed Python left. Nor does a `generated`
  line: the `fonts.dir` and `encodings.dir` of `[x11-apps/mkfontscale]` do not
  keep a font directory that no package records any more.

A file of OpenRC or systemd names a path when a line of it that is not a comment
(`#`, or `;` in a unit) holds the path or one below it, as written or through
the links of its directories: `/sbin/foo` names `/usr/bin/foo` on a merged-usr
system. A name with a space or another character that ends a path there is
found as well, as it is or escaped, as `\x20` in a unit. A path after a
variable, as in `${dir}/foo`, names nothing, and neither does one that a
variable or a wildcard cuts: `/opt/foo-${VERSION}/bin/foo` and
`/opt/foo-*/bin/foo` do not keep `/opt/foo-1.2`, so look at the services of such
a path before you delete it. A message that names a path counts as well. A file
that is lost itself counts too: an init script left by hand keeps what it runs
until it goes first, and the runlevel that starts it keeps the script.

The deletion never follows a symbolic link and stays within the directory that
holds the path. When it is refused, a page tells why: a line for each use, as
`/etc/init.d/foo:12 names /opt/foo/bin/foo` or `held open by foo (pid 1234)`,
with the file and the line that name the path. For a descriptor whose flags
can be read, it shows the path held open and its access mode. A log reader
or a directory watcher can keep a directory in use even when nothing writes
there. `q` or `Esc` go back to the list,
whose status line keeps the reason. Leaving the list
prints what was deleted and excluded on standard error; the exit status counts
the lost paths still listed.

#### Services that do not run

What a file names keeps the path only while its service may run: the service
of a script of `/etc/init.d`, of its settings in `/etc/conf.d` and of its link
in a runlevel; `local` for `/etc/local.d`; and for systemd the unit, the
unit of a drop-in directory such as `foo.service.d`, or the unit that a link of
`foo.target.wants` starts. A generated file counts for its unit:
`nfs-server-generator` writes
`/run/systemd/generator/nfs-server.service.d/order-with-mounts.conf` from
`/etc/exports` whether the server runs or not, and it keeps the exported
directories only while `nfs-server.service` may run.

* A service of OpenRC does not run when neither it nor a link to its script,
  as `net.eth0` to `net.lo`, is started, starting, stopping, inactive, failed,
  scheduled to start after another or in a runlevel. That is known while
  OpenRC runs the tree, from `/run/openrc`, or while systemd does, which starts
  no service of OpenRC. Its settings keep what they name while another service
  that may run reads them: a script that names the file, as that of `rpc.gssd`
  names `/etc/conf.d/nfs`, a unit of systemd, as with `EnvironmentFile`, or a
  service named after it and a suffix, as `openvpn.work` after `openvpn`.
* A unit of systemd does not run, as `systemctl show` tells on the running
  system, when it is inactive and its unit file is gone or masked; or when it
  is disabled or static and the units that start it (`WantedBy`, `RequiredBy`,
  `BoundBy`, `UpheldBy`, `TriggeredBy`, `OnFailureOf`, `OnSuccessOf`) do not
  run either, as `nfs-server.service` and `nfs-mountd.service`, which start
  each other. A static unit that no other one starts may start on demand, and
  keeps what it names, as does a failed one and a unit with a name on D-Bus
  (`BusName`), which D-Bus starts even when it is disabled.

What glus cannot tell keeps the path: a template of systemd such as
`getty@.service`, whose instances run apart, the user units, the settings of
`/etc/default`, which programs that are no service read too, a file of
`/etc/init.d` that `openrc-run` does not run such as `functions.sh`, settings
without a script, the units of a tree other than the running system, and the
services of a tree where neither OpenRC nor systemd runs. A service that is
started by hand or by a script is not seen: the deletion still waits for its
`y`, and the page after it names the service.

A deletion that only such services name goes ahead, and then a page lists what
they name, with the file and the line: starting them again needs the path back,
or their files changed, as `/etc/exports` for the NFS server.

#### Editor

`Enter` opens the selected file in a small editor, when it is text: valid UTF-8
without NUL bytes, of at most 1 MiB. The other paths, and the files that are not
text, stay in the list, and the status line says why. A tab reaches the next
column multiple of 8, and a control character shows as `^X`. The editor follows
no link put in place of the file, and opens nothing but the file the scan saw.

| Key | Action |
| --- | --- |
| `↑` `↓` `←` `→` | Move one line or character. |
| `PgUp` `PgDn` | Move one page. |
| `Home` `End` | Go to the start or the end of the line. |
| `Ctrl-S` | Save. |
| `Esc`, `Ctrl-C` | Leave the editor, after a question when changes are not saved. |

To the question before leaving, `y` saves the changes first, `n` drops them,
and another key goes back to the text. A save replaces the file whole, with its
mode, owner and group, and only when it is still the file the scan saw or the
last save wrote. The list then takes the
saved file for the one the scan saw, so that deleting it afterwards is not
refused as a change.

### JSON Lines

Every line is an object with a `type`:

* `header`: `version`, `root`, `hostname` (scans of `/` only), `init`,
  `rules_digest`, `packages`, `merged_usr`, `installed` (the `category/name`
  of every installed package), `time`;
* `lost`: `kind` (`file`, `dir`, `symlink`, `broken`, `special`), `path`,
  `mode`, `mtime`, `uid`, `gid`, `size` (files), `target` (links), `hints`,
  with `--dir-sizes`, `dir`: `entries`, `bytes`, `newest`, `partial`, and with
  `--in-use`, `open_by`: `pid`, `comm`, `exe`, `script`, `packages`;
* `pruned`: `path`, `reason` (with `--report-pruned`);
* `skipped_mount`: `path`, `fstype`;
* `error`: `path`, `error`;
* `heartbeat`: `time` (with `--heartbeat DURATION`);
* `summary`: `lost` (count per kind), `bytes`, `visited`, `pruned`, `skipped`,
  `errors`, `incomplete` (reasons), `duration_ms`.

JSON strings hold UTF-8 only: a `path` or `target` that is not valid UTF-8 is
written with replacement characters and comes with `path_base64` or
`target_base64`, the base64 of its exact bytes.

Hints:

* `config_protect_pending`: a `._cfg0000_` update that `etc-update` or
  `dispatch-conf` has not merged yet, or on Debian and Ubuntu, a `.dpkg-dist`,
  `.dpkg-new`, `.ucf-dist` or `.ucf-new` update that dpkg or ucf set aside;
  no rule hides one;
* `config_backup`: a `.dpkg-old`, `.dpkg-bak` or `.ucf-old` copy of the
  configuration that an update replaced, which nothing reads;
* `orphan_keepfile`: a `.keep_` file that no installed package records;
* `recorded`: a [broken link](#broken-links) that an installed package records;
* `expected`: a [broken link](#broken-links) that a rule or a policy expects;
* `unknown_owner`: a user or group that `/etc/passwd` or `/etc/group` of the
  tree does not define;
* `kernel_build_outputs`: see [Policies](#policies);
* `interrupted_merge`: the directory of a merge that stopped, see
  [Merges in progress](#merges-in-progress);
* `in_use` (with `--in-use`): a running process holds the path, or something
  below the directory, open.

`--in-use` reads `/proc` of the running system, so it goes with `--root /` and
needs root to see every process. For each lost path it names up to five
programs that hold it open: as a descriptor, a working directory, a mapped file
or the UNIX socket that they listen on, in the mount namespace of the scan
(containers see other files under the same paths). A program is its executable,
and the script it runs when an argument names a file that a package records,
with the packages that record them. No other argument is reported, since it
might hold a password. A lost path in use is rarely garbage: it tells which
program a rule belongs to.

`--heartbeat` writes a heartbeat line at the given interval. When the line
cannot be written, as when the SSH connection that reads the output is gone,
the scan stops.

## Debian and Ubuntu

On Debian and Ubuntu, `glus lostfiles` reads the database of dpkg,
`/var/lib/dpkg`, with its diversions: a path that a package installs is
recorded where `dpkg-divert` moved it. Its settings and its own rules live in
`/etc/glus`, beside `glus.yml`, and the rules of the
[Portage directories](#portage-directories) do not apply.

The shipped rules of `10-dpkg.conf`, under `[os:debian]`, expect the
configuration of apt and dpkg, the database of dpkg, the lists and archives of
apt, the state of debconf and ucf, and what dpkg, apt and the installer log.
Those of `debian/` expect what the scripts of packages make without recording
it, as `/etc/pam.d/common-*`, which `pam-auth-update` writes, the
`sshd_config` that ucf copies, the configuration, spool and logs of exim4, or
the `/initrd.img` links of a kernel; the rules of software that Gentoo has too,
such as systemd, udev, openssh or Python, name the package of dpkg beside the
ebuild.

systemd links `/etc/vconsole.conf` to `/etc/default/keyboard`, which
`keyboard-configuration` writes: on a system without that package the link is a
[broken link](#broken-links), and is reported as one.

What a container image adds to the distribution, as the `docker-*` files of
`/etc/apt/apt.conf.d` or `/usr/sbin/policy-rc.d`, is reported: no package
records it, and the image is what made it.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Nothing lost. With `--explain`, the path is not reported. |
| 1 | Lost paths found. With `--explain`, the path would be reported. With `--rules-test`, a rule hides a path. |
| 2 | Usage or rule errors. |
| 3 | Incomplete scan: unreadable paths or records, a merge, a changed database, an interruption or a failed write. |
