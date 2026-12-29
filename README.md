# Glus

**Automate package maintenance on Gentoo, Debian and Ubuntu.**

[Installation](#installation) · [Usage](#usage) · [Debian and Ubuntu](#debian-and-ubuntu) · [MCP](#mcp-diagnostics)

Start with a read-only diagnosis before planning an update.

```sh
glus doctor
```

On Gentoo, check for pending configuration updates, preserved libraries and outdated profiles.
The [INODE64 overlay](https://github.com/inode64/inode64-overlay) includes a live ebuild for glus.

Glus is a set of maintenance tools for Gentoo Linux systems, which also serve
Debian and Ubuntu (see [Debian and Ubuntu](#debian-and-ubuntu)), and Go packages
that other projects can use to read a Gentoo system or the package database of
Debian and Ubuntu:

* `glus update`, the maintenance run described below, ported from the
  `glus.sh` script with the same options, settings and steps. Installed as
  `glus.sh` too, it runs `glus update` under that name. With `-i`, what each
  build would merge shows first on a full-screen list, with how long it is
  expected to take, where packages can be left out of the run. See
  [docs/update.md](docs/update.md);
* `glus sync`, `glus clean` and `glus maintain`, which run parts of
  `glus update`, with its lock, mounts, hooks, logs and notifications: the sync
  of Portage, the removal of unused packages and archives, and the rebuilds and
  checks that end a run. See [docs/update.md](docs/update.md#parts-of-the-run);
* `glus clients`, which installs the binary packages of a host on its clients
  over SSH, as the end of `glus update` does: with the configuration and the
  toolchain of the host, and the trees of the host mounted. See
  [docs/clients.md](docs/clients.md);
* `glus status` and `glus logs`, which tell whether a run is in progress, at
  which step and how long its merges have left, and list the runs with their
  summaries and the output of their commands. See [docs/update.md](docs/update.md#following-the-runs);
* `glus queue`, which shows what a run has left to build, with how long each
  package is expected to take, on a full-screen list where packages can be
  skipped while the run goes on. See
  [docs/update.md](docs/update.md#skipping-packages-of-a-build-that-runs);
* `glus doctor`, which tells what the system needs without changing anything:
  a deprecated profile, a tree or an update that is too old, unread news,
  pending configuration updates, preserved libraries, interrupted merges,
  ebuilds the build user cannot read, packages without ebuild, masked, of a
  banned EAPI or without binary package, older slots of gcc,
  Python and LLVM that nothing needs, services to restart, a pending reboot, a
  `/boot` that is not mounted or is full, and too little free space, as text or
  JSON. See [docs/doctor.md](docs/doctor.md);
* `glus metrics`, which writes how the last runs ended and how old the system and
  its repositories are as metrics of Prometheus. See
  [docs/metrics.md](docs/metrics.md);
* `glus audit`, which checks the security of the system without changing
  anything: the owners and modes of the base directories and of the files that
  decide who logs in and what root runs; the settings of the kernel that harden
  it; the accounts, with their homes, groups, shells and passwords, those their
  `acct-user` packages set and those of removed packages; the settings of the
  SSH server; the sockets that wait for connections, with their programs and
  packages; and the files without an owner, the setuid files and those with
  capabilities that no package installed, and the files that everyone can
  write. See [docs/audit.md](docs/audit.md);
* `glus lostfiles`, which lists the files that no installed package records:
  leftovers of removed packages, files copied by hand and other clutter, and
  with `-i` lets you browse them, delete them or exclude them, leaving and
  telling why what a mount, the kernel, a process or a service of OpenRC or
  systemd that may run uses. See
  [docs/lostfiles.md](docs/lostfiles.md);
* `glus emerge`, which tells which packages `emerge --update` would install,
  every slot of each one included, from the repositories and the configuration
  without running `emerge`. See [docs/emerge.md](docs/emerge.md);
* `glus qcheck`, which checks that the files of the installed packages are as
  Portage recorded them, as `qcheck` does: missing files, changed contents and
  links, leaving out configuration files. See [docs/qcheck.md](docs/qcheck.md);
* `glus config-check`, which reviews the package files of `/etc/portage`, as
  `eix-test-obsolete` does: the lines that Portage skips, those whose atoms
  match no ebuild, the keywords, unmasks and licenses that change nothing, the
  USE flags and licenses that apply to no version, the repeated lines and the
  missing files of `package.env`, with their file and line. On a terminal they
  show on a full-screen list, where a line can be deleted or its file edited at
  that line. `--fix` sorts the package files and the USE flags of `make.conf`,
  and takes away the flags that no ebuild declares and those whose USE the rest
  of the configuration already gives, after checking that the USE, keywords,
  masks and licenses stay the same; `--diff` shows it first. See
  [docs/config-check.md](docs/config-check.md);
* `glus ebuild-diff`, which tells how the ebuilds of the installed packages
  changed in their repositories since Portage merged them, without a new
  revision, leaving out comments, messages and the assignments of dependencies
  and metadata, and gives the command that rebuilds them. On a terminal they
  show on a full-screen list, with their changes in colour, where a package can
  be left out of the rebuild and a key rebuilds the others with emerge. See
  [docs/ebuild-diff.md](docs/ebuild-diff.md);
* `glus query`, which tells what the database of installed packages records,
  as `equery` and `qfile` do: installed versions with their slots and repositories
  (`glus query list`), the packages that record a path, the packages that depend
  on a package, the paths of a package, how much the packages take, the largest
  first, and the USE flags a package was built with, as text or JSON. See
  [docs/query.md](docs/query.md);
* `glus mcp`, which exposes read-only diagnostics to an MCP client over
  standard input and output, with an optional restricted root helper. See
  [docs/mcp.md](docs/mcp.md) for the policy, sudo and SSH setup;
* `glus world`, which checks the world file and `world_sets`, as `emaint world`
  does, and repairs them with `--fix`: the entries that are invalid or not
  installed; with `--redundant`, also those that other packages already need, on
  a terminal on a full-screen list. See [docs/world.md](docs/world.md);
* `glus security`, which tells the security advisories of Gentoo, the GLSAs,
  that affect the installed packages, as `glsa-check -t all` does, and the
  version that fixes each package; on a terminal, on a full-screen list from
  which a key upgrades them. See [docs/security.md](docs/security.md);
* `glus history`, which tells what `emerge` merged and unmerged, and how long
  each package took, from `emerge.log`, with the batch position and previous
  and new versions on one line. `--limit 20 --reverse` shows the 20 most recently
  completed operations. It accepts genlop-style `--date`, `-t` and `-c`;
  with `--average`, how long a package takes to build; with `--running`, what
  `emerge` merges now and how long is left; with `--predict`, how long merging some packages, or what
  `emerge --pretend` lists, would take. The key `t` tells the same of each package on the full-screen lists of
  `glus ebuild-diff`, `glus revdep` and `glus security`, and the option `-t` in
  what they and `glus emerge` write. See [docs/history.md](docs/history.md);
* `glus revdep`, which finds the programs and libraries that need a library
  the system no longer has, as `revdep-rebuild` does, and builds their packages
  again; with `-i`, those chosen on a full-screen list. See
  [docs/revdep.md](docs/revdep.md);
* `glus binpkg-check`, which checks the binary packages of `PKGDIR` against
  their index, as `emaint binhost --check` does: the entries whose packages are
  gone, the packages that it does not describe or that changed, their
  checksums, and the files left behind. See
  [docs/binpkg-check.md](docs/binpkg-check.md);
* `glus eclean`, which removes the distfiles and the binary packages that the
  installed packages no longer need, as `eclean --deep` does; with `-i`, from
  a full-screen list where a file can be kept for good. See
  [docs/eclean.md](docs/eclean.md);
* `glus inventory`, which tells the host, its kernel, profile, flags and world
  file, and each installed package with its slot, repository, USE flags and
  build time, as text or JSON, to keep an inventory of the hosts or compare
  them. See [docs/inventory.md](docs/inventory.md);
* `glus kernel`, which lists the kernels of the system and removes those it no
  longer needs: their files of `/boot`, their modules and the source trees
  they were built from, but the running one, the newest and those a package
  installed, or those chosen on a full-screen list with `-i`; it also tells the
  packages that build kernel modules without those of the newest kernel. See
  [docs/kernel.md](docs/kernel.md);
* `glus perl-cleaner`, which builds again the packages that installed Perl
  modules for another Perl, or link to another `libperl`, after an update of
  Perl, as `perl-cleaner --all` does, and removes the files that the old Perl
  is known to leave behind. See [docs/perl-cleaner.md](docs/perl-cleaner.md);
* `glus rc2systemd`, which converts a system that starts with OpenRC to start with
  systemd: the settings, the profile, the packages and the units of its
  services, which it writes from their scripts when they have none. It first
  tells what would keep systemd from starting the system, and leaves OpenRC as
  the init until the kernel gets `init=`. See
  [docs/rc2systemd.md](docs/rc2systemd.md);
* `glus cron2systemd`, which converts the jobs of fcron, cronie, Debian's cron or
  dcron, each read as that cron does, to timers of systemd. See
  [docs/cron2systemd.md](docs/cron2systemd.md);
* `glus systemd2cron`, which converts timers of systemd to jobs of cron. It finds
  which cron the system uses, and writes them as that one reads them. See
  [docs/systemd2cron.md](docs/systemd2cron.md);
* `glus etc-update`, which merges the configuration updates that Portage sets
  aside, as `etc-update` does, on a full-screen list: compare each one with the
  current file, accept it whole or block by block, or discard it. Updates that
  change only comments merge on their own. See
  [docs/etc-update.md](docs/etc-update.md);
* `glus webapps`, which brings the web applications up to date after their
  packages update: it upgrades the copies that `webapp-config` installed, with
  what each application needs around it, one major version at a time where the
  application demands it, and runs `emerge --config`, or commands such as
  `mariadb-upgrade`, again for the packages that need them. See
  [docs/webapps.md](docs/webapps.md).

| Package | What it reads |
| --- | --- |
| `github.com/inode64/glus/fsroot` | A system tree as Portage's `ROOT` sees it, with links resolved inside it |
| `github.com/inode64/glus/distro` | The distribution of a tree, by its `os-release`, and where glus reads settings |
| `github.com/inode64/glus/portage/atom` | Package names, versions, slots and dependency atoms |
| `github.com/inode64/glus/pkgdb` | The paths of installed packages, the package of a path and whether it changed |
| `github.com/inode64/glus/portage/vdb` | Portage's installed-package database, a source of `pkgdb`, and its metadata |
| `github.com/inode64/glus/debian/dpkg` | dpkg's installed-package database, a source of `pkgdb`, and its diversions |
| `github.com/inode64/glus/debian/apt` | What `apt-get -s` would do, with the archive of each version, and its errors |
| `github.com/inode64/glus/debian/dpkglog` | `dpkg.log` and its rotations: what dpkg installed or removed, and when |
| `github.com/inode64/glus/portage/repo` | The repositories of `repos.conf` and the metadata of their ebuilds |
| `github.com/inode64/glus/portage/config` | Portage's configuration: profile, masks, keywords, licenses and sets |
| `github.com/inode64/glus/portage/update` | What `emerge --update` would install, behind `glus emerge` |
| `github.com/inode64/glus/portage/world` | The selected packages that are obsolete, behind `glus world` |
| `github.com/inode64/glus/portage/conffile` | The files of a path of `/etc/portage`, a file or a directory |
| `github.com/inode64/glus/portage/emergelog` | `emerge.log`: when each merge and unmerge began and finished |
| `github.com/inode64/glus/portage/glsa` | The security advisories of Gentoo and what they affect |
| `github.com/inode64/glus/portage/eclean` | The distfiles and binary packages not needed, behind `glus eclean` |
| `github.com/inode64/glus/portage/revdep` | The programs that lack a library, behind `glus revdep` |
| `github.com/inode64/glus/portage/perlclean` | What a Perl update leaves behind, behind `glus perl-cleaner` |
| `github.com/inode64/glus/etcupdate` | Pending configuration updates and their merges, behind `glus etc-update` |
| `github.com/inode64/glus/lostfiles/rules` | Rules for the paths that are expected without a package |
| `github.com/inode64/glus/lostfiles` | The scan behind `glus lostfiles` |
| `github.com/inode64/glus/webapps` | The copies of web applications and the definitions behind `glus webapps` |

The maintenance script keeps Portage and
selected package sets up to date, rebuilds packages affected by toolchain,
Perl, Python, or shared-library changes, and optionally removes obsolete
packages and downloaded source archives.

It is intended for periodic system maintenance, from small daily security
updates to larger system, world, or full rebuild runs. The script can also show
the planned operations with `--plan`, and how long updating world is expected
to take, run Portage in pretend mode with
`--pretend`, and print commands without executing them with `--debug`.

## Features

* Unify the regular Gentoo maintenance workflow: sync Portage, update Portage
  itself, update selected package sets, rebuild affected packages, and clean old
  packages or source files when requested.

* Use the executable `emerge` wrapper found under
  `/usr/lib/python-exec/python*/emerge`. This helps when the regular `emerge`
  command is temporarily broken during Python upgrades or when the system is
  between two Python versions.

* Update the active binutils and GCC configuration before compiling packages so
  newly built binaries use the latest available development toolchain.

* Check and repair packages with missing shared-library dependencies using
  `glus revdep`.

* Optionally verify installed package file integrity with `glus qcheck`,
  reporting the changed or missing files while ignoring protected configuration
  paths.

* Rebuild Perl packages and headers affected by Perl upgrades using
  `glus perl-cleaner`.

* Rebuild preserved packages, repair Portage merge metadata, and check the
  world file with [`glus world`](docs/world.md), which also finds and removes
  the entries that other packages already need, on a terminal from a
  full-screen list.

* Support binary package modes, package exclusions, live package rebuilds,
  kernel module rebuilds, Go package rebuilds, hooks, quiet output, colored
  output, error email notifications, and dry-run planning.

* Report each scheduled run to its own [Healthchecks](https://healthchecks.io)
  check: its start, and its end with the exit status and the summary.

* Work on hosts that share the Portage tree over NFS: mount it only for the
  run and leave the synchronization to the host that exports it.

## MCP diagnostics

`glus mcp` exposes read-only diagnostics over standard input and output to an
MCP client. It runs as an unprivileged user; `glus mcp --sudo` delegates each
query to a restricted root helper authorized by a local policy.

The policy grants an access level, with the names netbrida uses: `read`, the
default, offers `doctor`, `security`, `status`, `query` and `history`;
`backup` adds `audit`, `logs` and `plan`, whose output can hold account data
or secrets. Named clients, such as the SSH key of one person, can have a level
of their own. The MCP interface does not execute updates, cleanup or
configuration changes.

Queries have time and output limits, preserve diagnostic exit codes and
structured JSON numbers, and filter common credentials. Privileged queries
are serialized and audited through local syslog. A missing or stalled audit
service prevents a successful privileged query. Redaction cannot guarantee
that arbitrary logs contain no secrets.

See [the MCP guide](docs/mcp.md) for tool arguments, result examples, policy
settings, sudo and SSH installation, and troubleshooting.

## Debian and Ubuntu

On Debian and Ubuntu, Proxmox VE included, as `/etc/os-release` tells, glus
maintains the system with apt and reads dpkg's database, with the same lock,
run logs, hooks, Healthchecks, email and Slack notifications as on Gentoo. Its
settings live in `/etc/glus`: `glus.yml`, `lostfiles.yml` and the MCP policy
`glus-mcp.json`. The settings that only Gentoo uses are ignored with a warning,
so one `glus.yml` may serve hosts of either distribution. It has been checked
in containers of Debian 13 and Ubuntu 24.04 and 18.04.

| Command | On Debian and Ubuntu |
| --- | --- |
| `update` | `apt-get update`, `dpkg --configure -a` and `apt-get dist-upgrade`, which keeps changed conffiles |
| `sync` | `apt-get update` |
| `clean` | `apt-get autoremove`, which keeps the configuration files, and `apt-get clean` |
| `maintain` | `dpkg --configure -a`, `apt-get check` and `glus qcheck` |
| `doctor` | Release support, package lists, upgrades, held and unfinished packages, restarts, reboot and space |
| `security` | The upgrades that apt's security archive offers, from the package lists, without the network |
| `query`, `qcheck`, `kernel`, `lostfiles`, `audit` | As on Gentoo, from dpkg's database; `query uses` is Gentoo's |
| `etc-update` | The `.dpkg-dist`, `.dpkg-new`, `.ucf-dist` and `.ucf-new` files that dpkg and ucf set aside |
| `history` | What dpkg installed, upgraded and removed, from `dpkg.log`, without durations |
| `inventory` | The release, the architecture, and each package with its version, whether asked for and whether held |
| `status`, `logs`, `metrics`, `mcp`, `completion`, `cron2systemd`, `systemd2cron` | As on Gentoo |

The commands that serve Portage alone, `binpkg-check`, `clients`,
`config-check`, `ebuild-diff`, `eclean`, `emerge`, `perl-cleaner`, `queue`,
`rc2systemd`, `revdep`, `webapps` and `world`, answer `only for Gentoo` with exit
status 2, and `glus --help` does not list them. The guides of the other commands in [docs](docs) have a section on
Debian and Ubuntu, and [docs/update.md](docs/update.md#debian-and-ubuntu) tells
the maintenance run.

## How it works

Glus performs the update in a conservative order so that the package manager and
the base build toolchain are refreshed before larger package updates are
attempted:

1. Load `/etc/portage/glus.yml`, validate options and hooks, and build the ordered
   list of steps shared by planning and execution. Executing the plan acquires
   an instance lock, creates a persistent run log directory and mounts the
   shared Portage trees (see [Shared Portage trees](#shared-portage-trees)).

2. Run `GLUS_BEFORE_SYNC` when it is set, then sync Portage with
   `emaint -a sync`, unless synchronization is disabled, the run pretends, or
   `GLUS_SYNC=auto` and the gentoo repository is on a network filesystem. A
   failed sync is retried once, except for exit 2, 126, 127 and signals, since
   a second run usually picks another mirror when one fails Manifest
   verification.

3. Run `GLUS_AFTER_SYNC` when it is set.

4. When the run neither pretends nor only downloads, prepare the builds: run
   `GLUS_BEFORE_COMPILE` when it is set, leave build-directory cleanup to
   Portage, which coordinates its own locks, and merge the updates of
   `/etc/portage` with `etc-update --automode -5`. Glus no longer deletes
   `/var/tmp/portage/*`: checking for processes cannot prevent a different
   build from starting during deletion. Then stop, before anything is built,
   when the filesystem of `PORTAGE_TMPDIR/portage`, `DISTDIR` or, with
   `FEATURES=buildpkg` or `buildsyspkg`, `PKGDIR` has less free space than
   `GLUS_MIN_FREE_GB` (`min_free_gb`, `--min-free-gb`; 2 GiB by default, 0
   disables the check): a build that fills it fails midway, maybe after hours.
   `glus maintain` checks it too.

5. Update Portage first.

6. Refresh development tools before and after package compilation: select the
   latest available binutils and GCC profiles, run `env-update`, and refresh
   Python wrappers with `eselect python update --python3` when the optional
   `eselect-python` module is installed. If it is absent, Glus skips the
   selector updates and continues; failures from an installed selector still
   stop the run.

7. Resolve `emerge` through the Python exec wrappers in
   `/usr/lib/python-exec/python*/emerge`, which can recover from situations
   where the default `emerge` command is not usable during Python transitions.

8. Fetch required package sources before compiling, retrying downloads before
   giving up.

9. Update the requested target: security packages, explicit packages, live
   packages, Go packages, kernel modules, the base system, world, or a full
   empty-tree world rebuild.

   Then bring the web applications up to date with `glus webapps` (see
   [docs/webapps.md](docs/webapps.md)), unless `GLUS_WEBAPPS=false` or
   `--no-webapps`: before the cleanup, which would remove the versions that an
   upgrade goes through. It runs after an update that fails too, so that the
   packages merged before the failure are configured. When it needs attention,
   such as a copy that waits for a version, the run goes on with the next steps
   and fails at its end.

10. With `--clean`, remove unused packages with `emerge --depclean` before the
    rebuilds, unless it would remove a package that a service or a running
    program uses (see
    [docs/clients.md](docs/clients.md#removing-unused-packages)). Then rebuild
    preserved packages, rebuild Perl packages, and run `glus revdep` to find
    and repair binaries linked against missing or updated libraries.
    `glus revdep` runs when `--check` is on, the default. While pretending,
    `glus perl-cleaner` and `glus revdep` only show what emerge would build,
    with their `-p`, so that a Perl that cannot be updated fails the pretend
    run as it would fail the real one. Perl maintenance is skipped in effective binary-only mode
    (`only`, or `autoonly` when binary packages are available), with the reason
    included in the final summary. Modes that allow source builds run
    `glus perl-cleaner`, which builds from source without the binary package
    options of the run or of Portage's configured defaults.
    Nokogiri warns when the libxml2 or libxslt that it loads is not the version
    that it was built against, and Portage builds it again only when their
    subslot changes: when Ruby finds that it would warn, the run builds it
    again from source, with `emerge --keep-going --oneshot --usepkg=n
    --getbinpkg=n`, unless it is binary-only.
    When `GLUS_QCHECK=true` or `--qcheck` is enabled, and `--check` is on, also
    run `glus qcheck` to verify installed package file integrity. `--no-check`
    leaves both out.

11. When the run does not pretend, run `GLUS_AFTER_COMPILE`. Then run
    [`glus world --fix`](docs/world.md). With `--clean`, remove old binary packages with
    `glus eclean packages` when the host uses binary packages or has clients,
    then distfiles with `glus eclean distfiles`. Install the binary packages
    on the clients of `GLUS_CLIENTS` (see [docs/clients.md](docs/clients.md)),
    re-exec systemd with `systemctl daemon-reexec` when the running version is
    not the installed one, and write a final summary. Optionally send that
    summary by email, Slack, or both, and report the run to a Healthchecks
    check.

## Shared Portage trees

Several hosts can use the Portage tree, distfiles and binary packages of one
server over NFS. Two options keep those clients out of each other's way:

* `GLUS_MOUNT=auto` (default; `--no-mount` or `GLUS_MOUNT=false` disables it)
  mounts the `/etc/fstab` entries at or below `/usr/portage`, `/var/db/repos`,
  `/var/cache/binpkgs` and `/var/cache/distfiles` that are not mounted yet,
  parents first. At the end of the run, including failed and interrupted
  runs, it unmounts only those, in reverse order. Mounts that were already in
  place are never touched, so the entries can use `noauto` and stay unmounted
  between runs. A mount that fails stops the run before any maintenance; an
  unmount that fails turns a successful run into exit 1 and is listed as
  `Still mounted:` in the summary.

  When [Sermo](https://github.com/inode64/Sermo) is installed, glus mounts
  with `sermoctl mount` and releases with `sermoctl umount` instead of
  `mount` and `umount`. Sermo counts the users of each mount, unmounts only
  when the last one releases it and pauses its storage watch meanwhile, so the
  unmount raises no alert. A mount that Sermo did not make (at boot or by
  hand, reference count 0) is still left alone; one that other Sermo users
  hold is acquired as well, so that it cannot be unmounted during the run.

* `GLUS_SYNC=auto` (default) skips the sync when the `gentoo` repository is
  on a network filesystem (NFS, CIFS, Ceph, GlusterFS, SSHFS, 9p, virtiofs…):
  the server that exports it is the one that must sync it, and two hosts
  syncing the same tree at once corrupt it. `--sync` or `GLUS_SYNC=true`
  forces the sync and `--no-sync` or `GLUS_SYNC=false` disables it.

Schedule the clients after their server has finished, so that they update
against a freshly synced tree. `--plan` shows the mounts and unmounts that the
run would perform, and decides the sync with the filesystem type that
`/etc/fstab` gives for a tree that is not mounted yet.

The binary package modes `auto` and `autoonly` are resolved after mounting:
they use binary packages when the `PKGDIR` that Portage resolves has a
`Packages` index.

## Run logs and summaries

`--color false` (or `GLUS_COLOR=false`) also exports `NOCOLOR=true` and
`NO_COLOR=1` to synchronization and build tools, keeping their output suitable
for plain-text logs and Healthchecks. `--color auto` does the same when output
is not a terminal.

With color, the summary that ends a run shows in red what failed: the run itself,
its steps and commands, the packages, those with error messages, what is still
mounted and the builds that ran out of memory. In yellow are what was interrupted
or passed only when retried, the packages with warnings and what waits for a restart
or a reboot. `summary.txt`, the email and Healthchecks get the same text without color.

Each execution creates a private directory under `/var/log/glus`, named
`run-<UTC timestamp>-<unique suffix>`; those of `glus sync`, `glus clean`,
`glus maintain` and `glus clients` start with the name of the command instead of
`run`.
`glus logs` and `glus status` read them. Override the parent directory with
`GLUS_LOG_DIR` or `--log-dir /absolute/path`. Failure to create logs stops the
run before maintenance begins.

* `summary.txt`: final status, exit code, total duration and each step's result,
  then why the builds failed and the warnings and errors that the packages of
  the run told (see below).
* `messages.txt`: every message that the packages merged or removed during the
  run told, as Portage appended them to `/var/log/portage/elog/summary.log`.
* `steps.tsv`: step index, result, exit code, seconds and title. Remaining steps
  are marked skipped if a previous step fails, but for the update of the web
  applications and the check of systemd, or if the run is interrupted.
* `command-<step>-*.log`: unique output file for each command, including retries.
  The accompanying `.meta` file records the command, duration and exit status;
  an interrupted command may retain `Status: running` without an exit entry.
  A build also has a `.skip` file, with the packages that `glus queue` leaves
  out of it.
* `commands.tsv`: exit code, log filename, seconds, step index, quoted command
  and short command label.
* `retries.log` and `notifications.log`: retry decisions and delivery results,
  when applicable.

Use `--quiet` (or `GLUS_QUIET=true`) when wrapping Glus with runitor: the final
summary includes each command's name, duration and exit code, while full command
output stays in the local logs. Failures show only the last 20 output lines.

When a command of emerge fails, the summary tells why, from its log: each
package that failed, with the cause, the phase, what `die` told, the first
errors of the build, such as those of the compiler, and its build log. The
causes are the disk filled, the memory exhausted, a sandbox violation, a signal
that stopped the build, a file collision, a read-only file system, a download
that failed or whose checksum differs, and otherwise the phase: `compile error`,
`test failure` and such.
A package that emerge did not build because it needs one that failed is told so.
Of a command that ran again, as a download or a build without packages in
parallel, only the last time counts.
When emerge stops before building anything, the summary tells why: a slot
conflict, blocked or masked packages, a package without an ebuild, or without a
binary package when emerge only installs those, unmet `REQUIRED_USE`,
configuration changes needed or circular dependencies. The
build log of a package that failed on this host gives the errors when emerge
did not show the build, as with `--quiet-build` or `--jobs`; Portage keeps it
only with `PORTAGE_LOGDIR`, since glus builds with `--fail-clean y`. Slack gets
a line for each of the first three failures.

```text
Failures (the logs of the commands tell the rest):
  dev-libs/foo-1.2: compile error
    emake failed
    foo.c:12:5: error: implicit declaration of function 'bar' [-Wimplicit-function-declaration]
    Build log: /var/tmp/portage/dev-libs/foo-1.2/temp/build.log
  net-misc/baz-1.0: checksum mismatch
    !!! Fetched file: baz-1.0.tar.gz VERIFY FAILED!
    !!! Reason: Filesize does not match recorded size
```

The messages of the packages, such as a `pkg_postinst` that asks to run a
command after the update, scroll past in a run that nobody watches. The summary
ends with the warnings and errors among them, up to 15 lines for each package,
so the email and Healthchecks get them too, and counts the packages that told
only other messages, which `messages.txt` keeps. glus reads them from the
`summary.log` that Portage's `save_summary` module writes, which Portage's
default `PORTAGE_ELOG_SYSTEM` includes; `PORTAGE_LOGDIR` moves it.

The summaries of `glus update`, `glus sync` and `glus maintain` also tell the
Gentoo news, which announce the changes that need a hand, such as a new profile
or the end of a package: the title of each news item that came during the run,
with its sync or its emerge, and how many wait to be read in all, as
`eselect news count new` does. They read the lists of unread items that Portage
keeps in `/var/lib/gentoo/news` for the configured repositories.

The summaries of `glus update` and `glus maintain` end with what still runs the
old code, bugs and security holes included, until it restarts:

* the services of OpenRC or systemd whose processes run a program or map a
  shared library that the run, or an earlier one, replaced or removed, with the
  commands of those processes when they are not named as the service: under
  OpenRC a service also holds what it started, such as the shells of the
  sessions of `sshd`, which restarting it does not replace;
* the other processes that do, such as those of a desktop session: the PIDs of
  each command, up to ten commands;
* a pending reboot, when `/boot` holds a kernel newer than the running one, or,
  with `/boot` unmounted, `/lib/modules` does;
* a running kernel whose modules were removed, which cannot load a module that
  it did not load yet.

They read `/proc`, so a run without root sees only the processes of its user.
The session of the run is left out: it ends with the run.

Logs survive both failure and interruption. The summary is printed even with
`--quiet`. `GLUS_LOG_ROTATIONS` / `--log-rotations` defaults to **10 runs**,
including the current one; 0 disables the count limit. The oldest completed,
marked Glus run directories are removed first. Unfinished runs, symlinks and
unrelated directories are retained and do not count towards the limit.
`GLUS_LOG_RETENTION_DAYS` / `--log-retention-days` optionally expires runs by
age as well; it defaults to 0 (disabled). Set both limits to 0 to keep all runs.

`--plan` and `--debug` use the same ordered steps but do not acquire a lock,
create run logs, run maintenance commands or send notifications. Conditional
steps can depend on the current machine state; the basic-system fallback only
executes when the initial system update fails. `--pretend` executes Portage
checks and keeps logs, but sends no notifications.

## Retry and cancellation controls

| Option | Configuration | Default |
| --- | --- | --- |
| `--fetch-attempts` | `GLUS_FETCH_ATTEMPTS` | 3 total attempts |
| `--fetch-delay` | `GLUS_FETCH_DELAY` | 300 seconds |
| `--cancel-grace` | `GLUS_CANCEL_GRACE` | 10 seconds |

Only the download phase is retried. Invocation errors (exit 2), missing or
non-executable commands (126/127), signal exits and recognized invalid-argument
diagnostics stop immediately. Portage uses exit 1 for several different causes,
so unclassified exit-1 failures are retried up to the configured limit. Use
`--fetch-attempts 1` to disable retries or `--fetch-delay 0` to retry immediately.

A compiler that runs out of memory dies with a message that does not say so.
While emerge updates packages, Glus follows the `oom_kill` counter of `/proc/vmstat` and the
log of the kernel, and the summary tells each process that the OOM killer killed,
its memory, its user and the packages that emerge was building:

```text
Out of memory during the builds: the OOM killer killed 2 processes; lower MAKEOPTS for the heaviest packages in …
  cc1plus (4.0G, user portage) and 1 more, while emerge built net-libs/webkit-gtk-2.50.4 with 12.0G
  Build net-libs/webkit-gtk with 3 jobs of make instead of 8:
    /etc/portage/env/jobs3.conf: MAKEOPTS="${MAKEOPTS} -j3"
    /etc/portage/package.env: net-libs/webkit-gtk jobs3.conf
```

The jobs to try are half of those that `package.env` and `make.conf` give the
package, or fewer: as many processes as large as the largest one as the builds had
memory for. Glus only proposes the lines, and leaves `MAKEOPTS` alone: one in the
environment of emerge would override those of `package.env`.

A process counts as one of the builds when it runs as the account of Portage, or as
root in the cgroup of the run, and so does one that the kernel log does not tell. A
service or a virtual machine that the kernel killed counts too when the whole system
ran out of memory and the builds held more than it. The other processes, as those of
a program that somebody else ran meanwhile, are told apart and change nothing else.

If a build fails while processes of it were killed, and emerge built packages in
parallel (`--jobs` in `EMERGE_DEFAULT_OPTS` or the options), which compete for the
memory, Glus builds once more with `--jobs=1`; otherwise the build stays failed.

Maintenance runs in a dedicated process group. On TERM, INT or HUP, Glus sends
TERM to the group, waits up to the grace period, then kills remaining members.
It preserves the logs and exits with 143, 130 or 129 respectively. Hooks should
run in the foreground and must not detach into their own session if they need
to participate in cancellation: a process that did, as a daemon, goes on, and
Glus ends without waiting for its output. While nothing cancels the run, a
command that leaves such a process with its output open is not over until the
process closes it. The instance lock remains held during shutdown.
Maintenance is unattended: the worker receives closed interactive input
(`/dev/null`). Hooks and Portage options must not require terminal prompts.

## Email and Slack notifications

Configure either destination or both in `/etc/portage/glus.yml`:

```yaml
email: admin@example.com
slack_webhook: https://hooks.slack.com/services/T_EXAMPLE/B_EXAMPLE/REPLACE_ME
notify: failures
```

`notify` (`GLUS_NOTIFY`) / `--notify` accepts `failures` (default), `always` or `never`.
Once an execution has started, one final summary is sent according to that
policy, including interrupted runs. Email now receives the final summary
instead of separate messages for individual command failures. Slack receives
the host, result, duration, step counts and the local log path, and a line for
each of the first three failures of emerge; command output is retained locally.
A local path is not a downloadable link in Slack.

Create an [incoming webhook in Slack](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/)
for the destination channel. glus posts to it itself, through the proxy of the
environment (`https_proxy`). `--slack-webhook` overrides the configured URL and
`--no-slack` disables Slack for a single run. Prefer the configuration file
over the CLI for the secret URL; restrict the configuration file's permissions.
Glus does not print the URL or pass it in any command line, and removes the
configured webhook environment variable before running package commands.

Delivery failures are recorded and warned about without changing the update's
exit status. `sendmail` has five minutes to take the email. Slack requests have
a 10-second connection timeout and a 20-second overall timeout, with no automatic
resend to avoid duplicate messages after ambiguous responses. No notifications
are sent by `--plan`, `--debug` or `--pretend`. The documented example is a
placeholder, not a usable webhook.

```bash
glus update --plan --world --binary only
glus update --world --fetch-attempts 2 --fetch-delay 60 --notify always
glus update --security --no-slack
```

For a targeted update, use `glus update --packages-only dev-lang/rust-bin`.
This mode only fetches and updates the selected packages and any dependencies
Portage requires. It skips synchronization, the automatic Portage update,
toolchain selection, hooks, Perl maintenance, rebuilds and cleanup, even when
those are enabled in the configuration. Locks, retries, logs and notifications
remain active. Preview the exact scope with `--plan` or `--pretend`.
It cannot be combined with `--system`, `--world` or `--full`.

To rebuild every installed package of some categories, such as after a change
of the Ruby or Python targets, use
`glus update --rebuild "dev-ruby dev-python"`. glus lists the installed slots
of each category itself, as emerge takes no wildcard, and emerge builds each
one again from the best version it can install in it, with what the binary
setting allows. It is a mode of its own, as `--packages-only` is, and skips the
same steps. A slot that no repository has any more, or whose versions are all
masked, is left out with a warning, as it would stop emerge before it builds
anything; one whose ebuild has no metadata cache yet stays, for emerge to
decide. `--exclude` leaves out others. A category without installed packages
fails the run, as the mistyped name it likely is.

## Healthchecks

glus reports its runs to [Healthchecks](https://healthchecks.io) checks, hosted
or self-hosted, without a wrapper such as runitor. Give each command that runs
on a schedule the ping URL of its own check in `/etc/portage/glus.yml`:

```yaml
healthchecks:
  update: https://hc-ping.com/YOUR-CHECK-UUID
  webapps: https://hc-ping.com/ANOTHER-CHECK-UUID
```

The keys are `update`, `sync`, `clean`, `maintain`, `clients` and `webapps`, and a command
without one pings nothing: a manual `glus sync` cannot tell the check of the
updates that the system is up to date. The run pings `/start` when it starts,
once it holds the lock (a run that another one keeps waiting pings nothing),
and at the end `/STATUS` with its exit status, 0 for a success and any other for
a failure, an interrupted run included, and its summary as the body, which the
check keeps as the log of the ping. Runs that plan, debug, pretend or only
download (`--fetch`), `--packages-only`, `--rebuild`, `--rebuild-compiler`, a
`glus clients` limited to some clients and a `glus webapps` limited to some
applications ping nothing. `--healthchecks URL` names another check for one run and
`--no-healthchecks` turns the pings off; the variables are
`GLUS_HEALTHCHECKS_UPDATE` … `GLUS_HEALTHCHECKS_WEBAPPS`.

The ping URL is a secret, as the webhook is: glus does not print it, and the
commands of the run do not get it. Each ping has a 10-second connection timeout
and a 20-second overall timeout, goes through the proxy of the environment, and
is sent up to three times, 5 seconds apart, when the network or the server
fails. A ping that fails, or that Healthchecks ignores because it has no check
with that URL or got too many pings, is recorded in `notifications.log` and
warned about, without changing the exit status; a run that never ends makes its
check alert when the grace time of the check ends.

## Prerequisites

* **sendmail** (virtual/mta)

  The `/usr/sbin/sendmail` of the mail transfer agent, which glus hands the
  email of the summary to when `GLUS_EMAIL` or `--email` is configured.

* **sudo and local syslog**, for `glus mcp --sudo`

  The restricted helper needs `/usr/bin/sudo`, a writable `/run/lock` for
  root, and a working local syslog socket. The MCP account needs the exact
  sudoers rule and read access to the root-owned policy described in the
  [MCP installation guide](docs/mcp.md#installation).

## Installation

Building needs Go 1.27.5 or newer. `make build` writes a static binary,
`bin/glus`, and `make install` installs it as `/usr/sbin/glus` with the link
`/usr/sbin/glus.sh`, and the default [`conf/glus.yml`](conf/glus.yml) and
[`conf/lostfiles.yml`](conf/lostfiles.yml) as `/etc/portage/glus.yml` and
`/etc/portage/lostfiles.yml` unless the system already has them, or has the
`glus.conf` of `glus.sh`, which `glus` still reads (see
[docs/update.md](docs/update.md#glusconf)). It also installs
`/usr/share/mcp-programs/glus.yml`, which [describes glus to other
tools](docs/mcp.md#description-for-other-tools), and a script for
[bash completion](#bash-completion):

```sh
git clone https://github.com/inode64/glus.git
cd glus
make build
make install
```

On Debian and Ubuntu, `make install confdir=/etc/glus` installs the settings in
`/etc/glus`, where glus reads them.

MCP runs on demand as an unprivileged user. To enable privileged diagnostics,
install its separate policy with `make install-mcp-policy` and configure the
restricted helper as described in [docs/mcp.md](docs/mcp.md#installation).
The regular installation does not grant sudo access or start an MCP service.

### Bash completion

`make install` puts a script in `/usr/share/bash-completion/completions`, which
the `bash-completion` package loads by itself, so that the Tab key completes the
commands of glus, their options with the values that their help lists, and the
installed packages. Without that package, or with a binary copied by hand,
`glus completion` prints the same script to load it from `~/.bashrc`:

```sh
source <(glus completion bash)
```

## Help

```text
  PORTAGE OPTIONS:
     -S, --[no-]sync, ${GLUS_SYNC}
        Sync portage. GLUS_SYNC=auto skips it when the gentoo repository is on a
        network filesystem: the host that shares it is the one that syncs it.
        (default: auto)

     --[no-]mount, ${GLUS_MOUNT} <auto|false>
        Mount the /etc/fstab entries under /usr/portage, /var/db/repos,
        /var/cache/binpkgs and /var/cache/distfiles that are not mounted, and
        unmount at the end only those mounted by this run. With Sermo
        installed it uses sermoctl mount/umount.
        (default: auto)

     -e, -X, --exclude <EXCLUDE>, ${GLUS_EXCLUDE}
        Exclude packages.
        (default: "")

     -i, --interactive
        Before each build, show on a full-screen list what emerge would build,
        with how long each package is expected to take, and leave out of the run
        the packages left out there.

     -P --[no-]pretend, ${GLUS_PRETEND}
        Instead of actually performing the merge, simply display what *would* have
        been installed if --pretend weren't used.
        (default: "false")

     -c --[no-]check, ${GLUS_CHECK}
        Check the system.
        (default: true)

     --[no-]qcheck, ${GLUS_QCHECK}
        Check that the files of the installed packages are as Portage
        recorded them, with glus qcheck.
        (default: false)

     --[no-]webapps, ${GLUS_WEBAPPS}
        Bring the web applications up to date with glus webapps after the updates,
        before the clean. Its failure fails the run at its end, without stopping it.
        (default: true)

     -C --[no-]clean, ${GLUS_CLEAN}
        Clean packages and source files after compile.
        (default: false)

     -f, --[no-]fetch, ${GLUS_FETCH}
        Only download, no compile or install.
        (default: false)

     -b, --binary <auto|autoonly|true|false|only>, --no-binary, ${GLUS_BINARY}
        Use binary packages.
        Force use only binary packages for only option selected.
        (default: false)


  SETS:
     -p --packages <PACKAGES>, ${GLUS_PACKAGES}
        Add this packages for update.
        (default: "")

     -D, --[no-]deep
        Pass --deep to emerge, including updates of installed dependencies.
        Useful with --packages-only; --world and --full already use it.

     --with-bdeps <y|n>
        Include or omit installed build dependencies in emerge's calculation.
        By default emerge decides, except that the updates of world and of Go
        use y. With n, glus clean also removes what only builds packages, for
        a host that installs binary packages.

     --packages-only <PACKAGES>
        Update only these packages and their required dependencies.
        Skip sync, toolchain changes, hooks and general maintenance.

     --rebuild <CATEGORIES>
        Rebuild the installed packages of these categories, such as
        "dev-ruby dev-python", and only them, each slot from the best version
        it can install. Skip sync, toolchain changes, hooks and general
        maintenance, as --packages-only does.

     --rebuild-compiler <gcc|clang|llvm|go|rust|gcc,clang>
        Inventory the packages that gcc or clang built, by the evidence of
        their compiler, or those that use llvm, as Mesa does, go or rust, by
        their recorded dependencies, and rebuild exact installed versions from
        source. Skip sync, hooks, toolchain changes and general maintenance.
        Ignore EMERGE_OPTS and EMERGE_DEFAULT_OPTS for this operation.
        Refuse binary-only policy or an incomplete/blocked selection.
     --include-unknown
        With gcc or clang, include indeterminate packages; this may also
        rebuild scripts and data.
     --rebuild-packages <ATOMS>
        Limit the compiler inventory and rebuild to these installed packages.
        --exclude removes packages before the inventory, and takes sets and
        versions here too. --plan only shows the commands; --pretend also asks
        Portage to resolve the proposed rebuild.

     -g --[no-]go, ${GLUS_GO}
        Update Go applications and their compiler dependencies with --deep
        and --with-bdeps=y, rebuilding applications when the Go sub-slot changes.
        (default: false)

     -m --[no-]modules, ${GLUS_MODULES}
        Build again from source the packages without the kernel modules of
        the newest kernel, when /usr/src/linux selects its sources.
        (default: false)

     -l --[no-]live, ${GLUS_LIVE}
        Add live packages for update. (force compile)
        (default: false)

     -s --[no-]security, ${GLUS_SECURITY}
        Compile security relevant packages (daily process, for example).
        (default: true)


  CLIENTS:
     --[no-]clients-clean, ${GLUS_CLIENTS_CLEAN}
        Remove the packages that nothing needs from each client after its
        world, unless one is in use. The clients are those of GLUS_CLIENTS.
        glus update installs its binary packages on them after cleaning and
        before the systemd check, by the same steps as glus clients.
        (default: false)


  ACTIONS:
     --[no-]system
        Compile only system core (weekly process, for example).
        (default: false)

     --world
        Update the whole world set with its dependencies (monthly process, for example).

     --full
        Recompile the entire system (annual process, for example).

     --dry-run, --plan
        Show the planned steps and commands without executing them.
        Shows commands like --debug and disables --quiet.
        (default: false)


  MISC OPTIONS:
     --[no-]debug, ${GLUS_DEBUG}
        Show the commands to run.
        (default: false)

     -q, --[no-]quiet, ${GLUS_QUIET}
        Suppress non-error messages.
        (default: false)

     -x, --color <auto|true|false>, ${GLUS_COLOR}
        Colorize the output.
        (default: true)

     --email <email> ${GLUS_EMAIL}
        Send mail for alerts and notifications.
        (default: "")

     --slack-webhook <URL>, --no-slack, ${GLUS_SLACK_WEBHOOK}
        Send the final summary to a Slack incoming webhook. URL is never displayed.

     --notify <failures|always|never>, ${GLUS_NOTIFY}
        Final email/Slack notification policy (default: failures).

     --healthchecks <URL>, --no-healthchecks, ${GLUS_HEALTHCHECKS_UPDATE}
        Ping this Healthchecks check when the run starts, and when it ends with its exit
        status and summary; glus.yml sets one per command. URL is never displayed.

     --log-dir <absolute path>, ${GLUS_LOG_DIR}
        Persistent run logs (default: /var/log/glus).

     --log-retention-days <days>, ${GLUS_LOG_RETENTION_DAYS}
        Also expire completed runs by age; 0 disables age expiration (default: 0).

     --log-rotations <count>, ${GLUS_LOG_ROTATIONS}
        Keep this many runs, including the current run; 0 disables the limit (default: 10).

     --min-free-gb <GiB>, ${GLUS_MIN_FREE_GB}
        Stop before the builds when the filesystem of PORTAGE_TMPDIR/portage,
        DISTDIR or, with FEATURES=buildpkg or buildsyspkg, PKGDIR has less free
        space; 0 disables the check (default: 2).

     --fetch-attempts <count>, ${GLUS_FETCH_ATTEMPTS}
        Total fetch attempts (default: 3).

     --fetch-delay <seconds>, ${GLUS_FETCH_DELAY}
        Delay between fetch attempts (default: 300).

     --cancel-grace <seconds>, ${GLUS_CANCEL_GRACE}
        Grace period before killing remaining update processes (default: 10).

     -v, --version
        Show version number and quit.

     -h, --help
        Show this help and quit.


    Hooks:
      GLUS_BEFORE_SYNC: ""
      GLUS_AFTER_SYNC: ""
      GLUS_BEFORE_COMPILE: ""
      GLUS_AFTER_COMPILE: ""
      GLUS_BEFORE_CLIENTS: ""
      GLUS_CLIENT_KEEPS_ETC: ""
      GLUS_CLIENT_PREPARE: ""
      GLUS_CLIENT_MOUNTED: ""
      GLUS_CLIENT_FINISH: ""

    Configuration file: /etc/portage/glus.yml
    Report bugs to: <https://github.com/inode64/glus/issues>
```

## Usage

The default behavior of Glus can be adjusted with multiple options. Use the --help option for the full list.
By default, Glus sync the portage and update the security packages with:

```sh
glus update
```

* Update security and live packages, and build the kernel modules that the
  newest kernel lacks

```sh
glus update --security --modules --live
```

* Update security packages and system

```sh
glus update --system
```

* Update world

```sh
glus update --world
```

* Update empty tree world and debug

```sh
glus update --full --debug
```

* Show the update plan without executing commands

```sh
glus update --plan
```

* Run the regular checks and verify installed package file integrity with glus qcheck

```sh
glus update --qcheck
```

## Development

The `glus` command in `cmd/glus` runs `glus update` and its parts, `glus sync`,
`glus clean`, `glus maintain` and `glus clients`, `glus status`, `glus logs` and
`glus queue`, which follow their runs, and `glus audit`, `glus binpkg-check`,
`glus completion`, `glus config-check`, `glus cron2systemd`, `glus doctor`,
`glus ebuild-diff`,
`glus eclean`, `glus emerge`, `glus etc-update`, `glus history`,
`glus inventory`, `glus kernel`, `glus lostfiles`, `glus mcp`,
`glus perl-cleaner`, `glus qcheck`, `glus query`, `glus rc2systemd`,
`glus revdep`, `glus security`, `glus systemd2cron`, `glus webapps` and
`glus world`. Build it with `make build`; it lands in `bin/glus`.

The MCP frontend is in `internal/mcpcmd`. `internal/mcpbridge` validates the
allowed requests independently of the frontend and runs the single-request
helper. Its tests cover malformed requests and replies, numeric precision,
output redaction and limits, access levels and clients, cancellation, process
cleanup and audit failures.

Install the pinned analysis tools under `bin/` and run the gates that CI runs:

```sh
make tools
make check
```

`make check` lints, tests and scans the Go module, the GitHub workflows, YAML
and Markdown, and looks for secrets in the tree and in the Git history. It runs
four steps at once, or one by one with `GATE_JOBS=1`, and installs the tools
again when their versions change.
It includes `make deadcode`, which flags unreachable functions and reports
when only tests reach command or internal code. Public Go packages can have
callers outside glus, so their tests count as callers. `make lint-production`
checks unused declarations and parameters without tests.
`make privacy-check` also rejects files that name a host, client or address of
the operator's fleet, with the operator's private scanner
(`PRIVACY_CHECK`, by default `../herramientas-proyectos/comprobar-privacidad.py`);
without it, as in CI, it is skipped. `make fuzz FUZZ_PACKAGE=…
FUZZ_TARGET=…` fuzzes one of the parsers, as CI does for each of them.
To fuzz the MCP request validator:

```sh
GOMAXPROCS=2 make fuzz FUZZ_PACKAGE=./internal/mcpbridge FUZZ_TARGET=FuzzRequestCommand
```

Where Python can import Portage, as on Gentoo, the tests also compare how glus
orders versions and matches atoms with Portage itself, on the corpus of
`portage/atom/testdata/portage`; CI runs them in a Gentoo container.
`make bench` runs the benchmarks and compares them, with `benchstat`, with
those that `make bench-base` kept; CI compares those of a pull request with
those of its base, for information.
