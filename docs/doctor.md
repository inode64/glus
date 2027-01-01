# glus doctor

`glus doctor` tells what a Gentoo system needs, without changing anything: the
things that an unattended host lets pile up, each on a line, with what to do
about it. Debian and Ubuntu have [checks of their own](#debian-and-ubuntu).

```sh
glus doctor                    # a line for each check
glus doctor --json             # one JSON object, for monitoring
glus doctor --log-dir /srv/log # the runs of glus update kept elsewhere
```

```text
GLUS doctor on host: 6 checks need attention
  ok         profile: default/linux/amd64/23.0
  ok         tree: gentoo synced 2026-12-05 09:31, 4 hours ago
  attention  update: the last one, started 2026-12-04 03:10:00 CET, ended failed (exit 1); glus logs update
  attention  hooks: glus update rejects 1 hook; glus update --plan
               before_compile
  attention  news: 2 unread; eselect news read
  ok         etc-update: no configuration updates pending
  ok         preserved-libs: none
  ok         merges: none interrupted
  ok         ebuild-permissions: portage can read 33900 ebuilds
  ok         no-ebuild: every installed package has its ebuild
  ok         masked: no installed package is masked by a package.mask
  ok         eapi: no package with an EAPI that gentoo bans; 106 with a deprecated EAPI (7)
  attention  old-slots: 1 older slot that nothing needs; emerge --depclean removes them
               sys-devel/gcc:14 (14.3.1_p20251017): nothing installed needs it
               llvm-core/llvm:22 (22.1.8): needed by dev-lang/rust-1.91.0 and media-libs/mesa-25.3.1
  skipped    binpkgs: no binary packages made or used: no buildpkg in FEATURES, no clients, and binary is false
  attention  restart: 1 service runs replaced files; restart them
               sshd (bash, sshd-session)
  ok         static-libc: no program holds a glibc older than 2.42-r5
  attention  built-with: 1 package needs a rebuild; emerge --oneshot --usepkg=n --getbinpkg=n them again
               =net-dns/bind-9.20.30: openssl 3.5.10, and 3.5.9 now, which is older
  skipped    postgresql: no server has its socket in /run/postgresql
  ok         kernel: 6.12.58-gentoo runs, the newest installed
  ok         modules: 1 package builds kernel modules for 6.12.58-gentoo
  ok         boot: 412.0M free, and a kernel takes 107.9M
  ok         free-space: /var/tmp/portage (PORTAGE_TMPDIR): 18.4 GiB, /var/cache/distfiles (DISTDIR): 71.1 GiB
```

Run it as root: a user reads neither the processes of the others nor some
directories of `/etc`, and the checks that need them say so.

When querying Portage, `doctor` uses the settings from `glus.yml`, including
its `environment` section, as `glus update` does. It uses the legacy
`glus.conf` fallback under the same conditions; see
[configuration](update.md#glusconf). Slack webhook and Healthchecks ping URLs
are kept out of those subprocess environments.

The `doctor` tool is also enabled by default in [glus mcp](mcp.md). Through MCP,
its output is filtered and bounded, and privileged checks run through the
restricted helper while the MCP server remains unprivileged.

## Checks

| Check | Needs attention when |
| --- | --- |
| `profile` | the profile, or one that it inherits from another repository, is deprecated; the hint names the new one |
| `tree` | the main repository was synced more than 7 days ago, as its `metadata/timestamp.chk` says |
| `update` | the last `glus update` did not succeed, or the last update that did started more than 7 days ago |
| `hooks` | an update hook has invalid syntax or its local program is missing or not executable |
| `news` | Gentoo news wait to be read |
| `etc-update` | Portage set aside updates of configuration files |
| `preserved-libs` | Portage keeps libraries for the programs that still link them |
| `merges` | a merge stopped and left its directory in `/var/db/pkg`, as [glus lostfiles](lostfiles.md#merges-in-progress) tells |
| `ebuild-permissions` | the build user cannot read an ebuild or traverse a directory on its path |
| `no-ebuild` | installed packages have no ebuild in any repository: nothing updates them |
| `masked` | a `package.mask` masks installed packages, as a repository does before it removes them |
| `eapi` | installed packages were built with an EAPI that the main repository bans in its `metadata/layout.conf` |
| `old-slots` | an older slot of gcc, Python or LLVM that nothing needs, or `gcc-config` selects an older gcc |
| `binpkgs` | installed packages have no binary package in `PKGDIR`, where the host makes them or installs them |
| `restart` | services or processes run programs or libraries that were replaced |
| `static-libc` | a package built here has programs that hold a glibc older than the installed one |
| `built-with` | a shared library is older than at build time, or the change makes NTP or Nokogiri warn |
| `postgresql` | another version of glibc or ICU sorted the text of a PostgreSQL database |
| `kernel` | a newer kernel is installed, or the modules of the running one are gone |
| `modules` | a package that builds kernel modules, as `nvidia-drivers`, has none that the newest kernel loads |
| `boot` | fstab mounts `/boot` at boot and it is not mounted, or it lacks the room of another kernel |
| `free-space` | a filesystem of the builds has less free space than `min_free_gb` |

`update` leaves out the runs that do not bring the whole system up to date:
those with `--pretend`, `--fetch`, `--packages-only`, `--rebuild` or
`--rebuild-compiler`. On Gentoo, it counts an `emerge --update` of world or of
the system that ended well after the last `glus update`, as `emerge.log` tells
it: some systems are updated by hand, or by [the host that builds their
packages](clients.md). An `emerge` that ran while another one was open does not
count, as the log does not tell which of them ended well. If the summary of
the latest relevant run cannot be read, `update` is `unknown`. Check the
file named in the diagnostic and use [glus logs](update.md#reading-the-logs)
to inspect the steps that are still readable.

`hooks` checks the next update independently of the result of the last one.
It uses the same command syntax and search path as `glus update --plan`.
It never runs a hook and only checks syntax for commands that run on clients.
The report names the settings and omits the command arguments. Run
`glus update --plan` for the diagnostic. With no hooks configured, the check
is `skipped`.

A check is `skipped` when it does not apply: `update` without runs of
`glus update` in the log directory nor updates in `emerge.log`, `tree` without `metadata/timestamp.chk`,
`eapi` when the main repository bans and deprecates no EAPI, `static-libc`
without glibc, `postgresql` without a server or with one older than PostgreSQL 15, `boot` without
`/boot`, `binpkgs` on a system that neither makes binary packages, without `buildpkg` or
`buildsyspkg` in `FEATURES` and without `clients` in `glus.yml`, nor installs
them, with `binary: false`, or with `binary: auto` or `autoonly` and no
`Packages` index in `PKGDIR`, and
`free-space` with `min_free_gb: 0`. It is `unknown` when it could not be done,
such as without a profile.

`merges` checks `/var/db/pkg/CATEGORY/-MERGING-PACKAGE-VERSION` even when
the repository is unmounted. It reports an interruption once the directory
has been unchanged for at least an hour and no `emerge` or `ebuild` process
is running. It also lists the versions still installed.

`ebuild-permissions` checks the main tree and each configured overlay, including
versions that have never been installed. It uses the file modes and the local
account and groups of the build user (`portage` by default, configurable with
`PORTAGE_USERNAME` and `PORTAGE_GRPNAME`). Both `0644` and `0664` allow reading
an ebuild. A more restrictive mode can work too, depending on the owner and
group. Each finding gives the path and mode. Without `userpriv` in `FEATURES`,
root builds and the check is `skipped`. It does not evaluate ACLs or run
ebuilds. It skips unmounted repositories and reports an incomplete scan if it
cannot inspect a path.

`eapi` counts the packages of an EAPI that `layout.conf` deprecates, which the
tree still uses, without asking for attention: building them again changes
nothing until their ebuilds move on. A package of a banned EAPI keeps it until
it is built again; `emerge --oneshot` of its version, or its update, gives it the
EAPI of the ebuild of today.

`old-slots` lists every older slot of `sys-devel/gcc`, `dev-lang/python`,
`llvm-core/llvm` and `sys-devel/llvm` with what keeps it: the world file, or
the installed packages whose recorded dependencies only it satisfies among the
installed slots, those of other categories first. An atom within `|| ( )` does
not count, nor one that a newer slot satisfies as well. A slot that nothing
keeps asks for attention, and so does a `gcc-config` that selects an older
installed gcc than the newest; the items still list the slots that are kept.
`emerge --depclean` removes a slot that nothing keeps.

`static-libc` looks for programs that link glibc statically, as `tini` does: an
update of glibc reaches the other programs with its library, but these keep the
old code, with its defects, until they are built again. It takes the glibc of
each package from the `RDEPEND` that Portage recorded, where it adds the one that
it built with, or from the dates of both when there is none. A binary package
brings the glibc of the host that built it, so build the package again from
source, on that host if there is one. Programs that the ebuild takes prebuilt
(`QA_PREBUILT`) do not count: only their vendor can link them again.

`built-with` looks for the version of OpenSSL, libxml2, libxslt, SQLite and
ImageMagick that some programs keep from the headers they were built with. An
update of the library within the same soname does not build them again, and they
tell it in their own ways:

- `nokogiri` warns of a change in libxml2 or libxslt. For `ntpd`, the check
  looks for a change in the major or minor release of OpenSSL.
- ProFTPD and Apache warn when the library is older than the one of the build.
- `named` writes both versions in its log at each start, and `nginx -V`,
  `exim -bV` and `haproxy -vv` print them.
- PHP, Python's cryptography, Ruby or Erlang only give it to who asks.

A newer shared library normally needs no rebuild. The check counts these packages
without asking for attention. It lists only the packages that use an older library
than at build time or that warn about the change (NTP with another OpenSSL major
or minor release, Nokogiri with another libxml2 or libxslt). An older library can
break a program after a downgrade or when a binary package came from a system
with a newer library. Build those packages again from source on the system that
makes the binary packages. A [targeted update](update.md#updating-selected-packages)
can leave the same version installed without rebuilding it. During maintenance,
glus checks Nokogiri directly with Ruby and rebuilds it if it warns and source
builds are allowed. Other `built-with` findings do not trigger this step.

`glus doctor --json` lists the packages that need a rebuild first, followed by
the other differences. For libxml2 and OpenSSL the check compares versions of
the library the program links. If only Portage keeps the old library after a
change of soname, look at `preserved-libs` instead. The check misses programs
that keep only the number of the version, such as OpenSSH and `lxml`, those that
link the library into themselves and those that a vendor built.

`postgresql` asks each server with a socket in `/run/postgresql`, as the account
that runs it, for the databases whose text was sorted by another version of
glibc or ICU than the one that it uses now. PostgreSQL records it since version 15,
and warns about it when a client connects. A new version may sort some words
otherwise, and an index that was built in the old order may then miss rows or
accept a duplicate. Building PostgreSQL again changes nothing. In each database,
build the indexes again, and only then record the new version:

```sql
REINDEX DATABASE name;
ALTER DATABASE name REFRESH COLLATION VERSION;
```

`REINDEX` blocks the writes to each table meanwhile; `REINDEX DATABASE
CONCURRENTLY name` does not, but takes longer. A standby repeats what its primary
does, so run both there; the versions of glibc of the two should match. The check
does not see the servers in containers without a socket there, nor the
collations that single columns name.

`modules` compares the packages that inherit `linux-mod-r1` or `linux-mod` with
the newest kernel, the one that boots next, as [glus kernel
modules](kernel.md#external-modules) does: without its modules, that kernel
boots without the driver. `emerge @module-rebuild` builds them, for the kernel
that `/usr/src/linux` selects; the hint asks for it before the reboot when a
newer kernel waits for one. In a container, which runs the kernel of its host,
`modules`, `kernel` and `boot` are `skipped`. If a damaged package file list
or an unreadable module path prevents the check, `modules` is `unknown`.
Use `glus kernel modules` to see the diagnostic on its own.

`boot` reads fstab and the mount table: `/boot` with `noauto`, which the system
mounts only when asked, may stay unmounted. On a `/boot` that is mounted, or
that is a directory of the root file system, a kernel takes as much as the files
of its release there, its image, `System.map`, `config` and initramfs, without
the `.old` or `-old.efi` copies that installing a release again keeps; [glus
kernel clean](kernel.md) removes the old ones.

On a system whose tree another host shares, listed in fstab for glus update to
mount while it runs (`mount: auto`), the checks that read the tree, `profile`,
`tree`, `etc-update`, `ebuild-permissions`, `no-ebuild`, `masked`, `eapi` and
`binpkgs`, are `skipped` while it is not mounted: below the mount point is no
tree, or an old one. So is `binpkgs` while a shared tree that holds `PKGDIR` is
not mounted. `free-space` leaves out the directories below it, and a shared tree
that is too old asks for the host that shares it, which syncs it.

`masked` tells the installed packages that a `package.mask` masks, of a
repository, of the profile or of `/etc/portage`: a repository masks a package
some weeks before it removes it, and says why above its line. Each item names
the atom of the mask and its file, and what `emerge` would do: install another
version that is visible, or nothing, as no version replaces it. A package
without ebuild is left to `no-ebuild`.

`no-ebuild` leaves out the sources of the running kernel and of the newest
installed kernel. External modules may still need those sources after the
repository drops the ebuild. The check lists them once other kernels have
taken their place.

A damaged `CONTENTS` file can hide the source directory of a kernel in use.
For example, if the last line is cut short, `glus doctor --json` can include
this entry in `checks`.

```json
{
  "name": "no-ebuild",
  "state": "unknown",
  "summary": "sys-kernel/gentoo-sources-6.12.9: malformed CONTENTS line"
}
```

Check the package's `CONTENTS` under `/var/db/pkg` before considering removal.
Unreadable ebuild metadata can also leave the result `unknown`. If other
packages definitely lack ebuilds, the state is `attention`. In that case the
summary still warns about incomplete data and the advice applies only to
the packages in `items`.

`profile` is the one of `/etc/portage/make.profile` or, as Portage still reads it without that,
`/etc/make.profile`. `binpkgs` reads the binary packages of `PKGDIR` as Portage lays them out: in
`category/`, or in `category/name/` with their build number, as
`FEATURES=binpkg-multi-instance` keeps them, as `.gpkg.tar`, `.tbz2` or `.xpak`.
The packages that `--buildpkg-exclude` of `EMERGE_DEFAULT_OPTS` leaves out make
no binary package, and do not count. A host that installs the binary packages
of another, with `binary` in `glus.yml` and without `buildpkg`, builds itself
those that `--usepkg-exclude` leaves out, which do not count either, and the
hint asks the host that makes the binary packages to build the others. Each
item names the versions that have a binary package, oldest first: an update
waits to be installed, or the package never had one. As for emerge, the option takes one word:
quote a list of several atoms, as in
`--buildpkg-exclude 'virtual/* sys-kernel/*-sources'`. `restart` leaves out the
helpers that the kernel starts, as `bpfilter_umh`, which no service restarts.
`restart`, `kernel` and `free-space` are
those that end the summary of `glus update` (see
[run logs](../README.md#run-logs-and-summaries)).

The text names up to 20 items of each check; `--json` gives them all:

```json
{"host":"host","checks":[{"name":"news","state":"attention","summary":"2 unread","hint":"eselect news read"}],"attention":1}
```

Exit status: 0 nothing needs attention, 1 something does, 2 usage errors, 3
nothing needs attention but a check could not be done.

## Debian and Ubuntu

On Debian and Ubuntu, `glus doctor` asks apt and dpkg instead of Portage:

```text
GLUS doctor on host: 4 checks need attention
  attention  release: Ubuntu 18.04.6 LTS, past its support since 2023-05-31, but for the paid one until 2028-04-26; …
  ok         lists: published 2026-12-09 06:25, 3 hours ago
  ok         update: the last one succeeded, started 2026-12-09 06:25:02 CET
  skipped    hooks: no update hooks configured
  attention  upgrades: 1 package to upgrade or install; glus update
               openssl: 1.1.1-1ubuntu2.1~18.04.23 → 1.1.1-1ubuntu2.1~18.04.24
  attention  security: 1 security upgrade waits; glus update
               openssl: 1.1.1-1ubuntu2.1~18.04.23 → 1.1.1-1ubuntu2.1~18.04.24
  ok         unfinished: dpkg left no package unfinished
  ok         etc-update: no configuration updates pending
  ok         held: no package is held
  ok         removed: 1 removed package keeps its configuration files; apt-get purge removes them
               postfix
  ok         unattended-upgrades: not enabled: only glus update upgrades the system
  ok         restart: no process runs replaced files
  skipped    postgresql: no server has its socket in /run/postgresql
  attention  kernel: Reboot required by the packages linux-image-4.15.0-213-generic; reboot
  ok         boot: 512.0M free, and a kernel takes 96.4M
  ok         free-space: /var/cache/apt/archives (archives): 18.4 GiB, / (installed): 18.4 GiB
```

| Check | Needs attention when |
| --- | --- |
| `release` | the release is past its support, by the dates of `distro-info-data` in `/usr/share/distro-info` |
| `lists` | the newest `Release` or `InRelease` file is more than 7 days old, or there is none |
| `update`, `hooks` | as on Gentoo, ignoring client hooks |
| `upgrades` | `apt-get -s dist-upgrade` would upgrade, install or remove packages, or keeps back some not held |
| `security` | some of those upgrades come from the security archive, such as `noble-security` |
| `unfinished` | dpkg left packages between two states, as an interrupted upgrade does; `glus maintain` ends them |
| `etc-update` | dpkg or ucf left new versions of edited configuration files in `/etc`; `glus etc-update` |
| `restart`, `kernel` | as on Gentoo; `kernel` also when packages ask for a reboot in `/run/reboot-required` |
| `postgresql` | as on Gentoo |
| `boot`, `free-space` | as on Gentoo, with the free space of `/var/cache/apt/archives` and of `/` |

`held`, `removed` and `unattended-upgrades` tell, without asking for attention,
the packages held at their versions, those that `glus clean` removed and that
keep their configuration files, and whether unattended-upgrades upgrades the
system too, besides `glus update`, which then waits for its lock. The
simulation of `upgrades` takes no lock and runs while apt runs.

The `lists` check uses the latest modification time of the release files
in `/var/lib/apt/lists`. A successful sync may leave that time unchanged
when the archives have published nothing new.

The `release` check includes Debian LTS and Ubuntu server support. After
that support ends, it also reports any remaining Ubuntu ESM or Debian ELTS
period. If the distribution's CSV file is missing, the check is `skipped`.
Empty dates and omitted optional columns are valid. A nonempty support date
that cannot be parsed as `YYYY-MM-DD` makes the result `unknown`. Check the
named column in the row for the installed release.

In a container, which runs the kernel of its host, `kernel` tells only the reboot
that packages ask for, a restart of the container, and `boot` is skipped.
