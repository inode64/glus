# Glus

**See what your Gentoo system needs, and update it without watching emerge.**

A Gentoo server left alone piles things up: unread news, configuration updates waiting in `/etc`, old slots of
GCC, services that still run the library that an update replaced. `glus doctor` tells them all on one screen, with what
to do about each one, and changes nothing. `glus update` is the unattended run: it syncs, updates, rebuilds what the
update broke, and sends a summary that tells which packages failed and why. glus is one static binary, and it also
maintains Debian and Ubuntu, with apt.

![A terminal session on Gentoo: glus doctor lists 18 checks, and 3 need attention: 19 unread news, updates pending for
/etc/conf.d/hostname and /etc/rc.conf, and a cron daemon that runs replaced files](docs/images/demo.svg)

This session is on a Gentoo of six weeks ago, in a container on a Debian host, after somebody updated a few packages
and left. doctor finds the news that nobody read, two new configuration files that wait for a merge, and a `crond`
that still runs the PAM library that the update replaced. Each line that needs attention ends with what to do.

## Quick start

On Gentoo, amd64, as root:

```sh
curl -fLO https://github.com/inode64/glus/releases/latest/download/glus-linux-amd64.tar.gz
tar -xzf glus-linux-amd64.tar.gz
install -m 755 glus-linux-amd64/glus /usr/sbin/glus
glus doctor             # what the system needs; changes nothing
glus update --plan      # the steps and commands of an update; runs none
```

On Debian and Ubuntu, amd64:

```sh
curl -fLO https://github.com/inode64/glus/releases/latest/download/glus_amd64.deb
sudo apt install ./glus_amd64.deb
sudo glus doctor
```

For Portage to keep glus up to date, for arm64 and for building from source, see [Installation](#installation).

glus runs as root and can remove packages, kernels, archives and files. `glus lostfiles` only lists, and deletes what
you choose on its `-i` list; `glus clean`, `glus kernel clean` and `glus eclean` show with `--pretend` what they would
remove. No unused package goes while a service or a running program uses it, and what glus cannot read counts as
unknown, never as absent.

glus runs every day on the production servers that its author maintains. The [changelog](CHANGELOG.md) tells what each
version changes, and [SECURITY.md](SECURITY.md) how to report a vulnerability in private.

## Commands

Each command links to its guide, and `glus COMMAND --help` lists its options. Some serve only Gentoo: see
[Debian and Ubuntu](#debian-and-ubuntu).

### Know what the system needs

| Command | What it does |
| --- | --- |
| [`glus doctor`](docs/doctor.md) | Tells what needs attention: news, old slots, services to restart, a reboot, space |
| [`glus security`](docs/security.md) | Tells the advisories that affect the installed packages, and what fixes them |
| [`glus emerge`](docs/emerge.md) | Tells what `emerge --update` would install, slot by slot, without running `emerge` |
| [`glus ebuild-diff`](docs/ebuild-diff.md) | Tells which installed packages had their ebuild changed since merge |
| [`glus config-check`](docs/config-check.md) | Finds the lines of `/etc/portage` that do nothing; can fix them |

### Update

| Command | What it does |
| --- | --- |
| [`glus update`](docs/update.md) | The maintenance run: syncs, updates, rebuilds, checks and sends a summary |
| [`glus sync`, `glus maintain`](docs/update.md#parts-of-the-run) | The sync alone; the rebuilds and checks alone |
| [`glus status`, `glus logs`](docs/update.md#following-the-runs) | Tell how a run goes, and list the past ones |
| [`glus queue`](docs/update.md#skipping-packages-of-a-build-that-runs) | Shows what is left to build; skips packages |
| [`glus clients`](docs/clients.md) | Installs the binary packages of this host on other hosts, over SSH |
| [`glus etc-update`](docs/etc-update.md) | Merges configuration updates, whole or by block. Use `--list` for a read-only preview |
| [`glus revdep`](docs/revdep.md) | Rebuilds what needs a library that is gone, as `revdep-rebuild` |
| [`glus perl-cleaner`](docs/perl-cleaner.md) | Rebuilds the Perl modules after an update of Perl |
| [`glus webapps`](docs/webapps.md) | Upgrades the copies of web applications that `webapp-config` installed |

### Clean up

| Command | What it does |
| --- | --- |
| [`glus clean`](docs/update.md#parts-of-the-run) | Removes the packages that nothing needs or uses, and old archives |
| [`glus eclean`](docs/eclean.md) | Removes the distfiles and binary packages that no installed package needs |
| [`glus kernel`](docs/kernel.md) | Lists the kernels and removes the old ones, with their modules and sources |
| [`glus lostfiles`](docs/lostfiles.md) | Lists the files that no package installed; with `-i`, browse and delete them |
| [`glus world`](docs/world.md) | Finds the entries of the world file that are invalid or not needed; can fix them |

### Check integrity and security

| Command | What it does |
| --- | --- |
| [`glus qcheck`](docs/qcheck.md) | Checks that the installed files are as their packages left them |
| [`glus audit`](docs/audit.md) | Reviews accounts, logins, SSH, open ports, setuid files and permissions |
| [`glus binpkg-check`](docs/binpkg-check.md) | Checks the binary packages of `PKGDIR` against their index |

### Convert or migrate

| Command | What it does |
| --- | --- |
| [`glus rc2systemd`](docs/rc2systemd.md) | Converts a system with OpenRC to systemd, and keeps OpenRC to go back |
| [`glus cron2systemd`](docs/cron2systemd.md) | Converts the jobs of fcron, cronie, dcron or Debian's cron to timers |
| [`glus systemd2cron`](docs/systemd2cron.md) | Converts systemd timers to jobs of the cron that the system uses |

### Look things up

| Command | What it does |
| --- | --- |
| [`glus query`](docs/query.md) | Tells who owns a path, who depends on a package, its files, size and USE flags |
| [`glus history`](docs/history.md) | Tells what was merged and when, how long it took, and how long a build will take |
| [`glus inventory`](docs/inventory.md) | Writes the packages, the profile and the kernel of a host, to compare hosts |
| [`glus metrics`](docs/metrics.md) | Writes how the last runs ended as Prometheus metrics |
| [`glus mcp`](docs/mcp.md) | Gives an MCP client read-only diagnostics |

## Installation

The [releases](https://github.com/inode64/glus/releases/latest) have a tar.gz and a `.deb` for amd64 and for arm64, and
their checksums in `SHA256SUMS`.

### Gentoo

glus works without settings. To change them, copy `glus.yml` and `lostfiles.yml` of the tar.gz to `/etc/portage`.

To install it with Portage, use the [inode64 overlay](https://github.com/inode64/inode64-overlay), which is in the
official list of repositories. As root (on arm64, write `~arm64`):

```sh
emerge --ask --noreplace app-eselect/eselect-repository dev-vcs/git
eselect repository enable inode64-overlay
emaint sync -r inode64-overlay
echo 'app-portage/glus ~amd64' >> /etc/portage/package.accept_keywords/glus
emerge --ask app-portage/glus
```

glus needs Go 1.27.5, which the overlay has while Gentoo keeps it in testing, so the first time Portage builds Go too.
Both took under five minutes on one core of a recent processor, with about 1 GB of memory for each job. The defaults
of the settings are then in `/usr/share/glus`, with the policy and the sudo rule of [MCP](docs/mcp.md#installation).

That installs the latest release. To build the current `main` branch instead, accept `app-portage/glus **`.

### Debian and Ubuntu packages

The `.deb` keeps its settings in `/etc/glus`, and neither schedules nor starts anything. An upgrade keeps the settings
that you changed.

### From source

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

### Optional programs

* **sendmail** (virtual/mta)

  The `/usr/sbin/sendmail` of the mail transfer agent, which glus hands the
  email of the summary to when `GLUS_EMAIL` or `--email` is configured.

* **sudo and local syslog**, for `glus mcp --sudo`

  The restricted helper needs `/usr/bin/sudo`, a writable `/run/lock` for
  root, and a working local syslog socket. The MCP account needs the exact
  sudoers rule and read access to the root-owned policy described in the
  [MCP installation guide](docs/mcp.md#installation).

## Features

The maintenance script keeps Portage and
selected package sets up to date, rebuilds packages affected by toolchain,
Perl, Python, or shared-library changes, and optionally removes obsolete
packages and downloaded source archives.

It is intended for periodic system maintenance, from small daily security
updates to larger system, world, or full rebuild runs. The script can also show
the planned operations with `--plan`, and how long updating world is expected
to take, run Portage in pretend mode with
`--pretend`, and print commands without executing them with `--debug`.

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
  the run told (see below). It is empty until the run ends: glus creates it at the
  start, with its room on the disk, so that a build that fills the disk leaves it.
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
`--quiet`. Each command rotates its own logs at the start and end of a run,
including runs with `--pretend`. Unfinished runs, symlinks and unrelated
directories are kept and do not count towards either limit.

1. `GLUS_LOG_RETENTION_DAYS` / `--log-retention-days` defaults to **0** (off).
   When enabled, glus removes finished runs whose directories were last
   modified more than that many **whole days** ago. With a limit of 1, a
   directory aged 47 hours passes this check and one aged 48 hours expires.
2. `GLUS_LOG_ROTATIONS` / `--log-rotations` defaults to **10 runs**, including
   the current one. Glus removes the oldest remaining finished runs first,
   by directory modification time. Set both limits to 0 to keep all runs.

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
remain active. Use `--plan` to see the commands or `--pretend` to ask Portage
what it would install. A [targeted update](docs/update.md#updating-selected-packages)
does not force a rebuild of the installed version.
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

On Gentoo, `glus update` uses automatic sync and updates the security set by default.
Run `glus update --help` to see the settings in effect. Preview the commands first, especially before a full rebuild.
Neither of these examples runs the commands it prints.

```sh
glus update --plan           # preview the configured run
glus update --full --debug   # preview a rebuild of the entire world set
```

With the default settings, each of the following commands starts a maintenance run.

```sh
glus update                              # update the security set
glus update --security --modules --live  # also update live packages and build missing modules for the newest kernel
glus update --system                     # also update the system set
glus update --world                      # update the world set and its dependencies
glus update --qcheck                     # also check the integrity of installed files
```

## Go packages

Other projects can use the packages of glus to read a Gentoo system, or the package database of Debian and Ubuntu:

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

With Go, Python 3, Node.js and pnpm 12, install the pinned analysis tools under `bin/` and run the gates that CI runs:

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
