# glus update

`glus update` is the maintenance run of the `glus.sh` script, ported to Go. It syncs
Portage, updates Portage itself, the toolchain and the chosen package sets,
rebuilds what the update breaks and checks the system. It takes the same
options and settings, runs the same commands in the same order, and keeps the
same logs, summary and notifications. The README
describes the run itself: [How it works](../README.md#how-it-works),
[shared Portage trees](../README.md#shared-portage-trees),
[run logs](../README.md#run-logs-and-summaries),
[retries and cancellation](../README.md#retry-and-cancellation-controls) and
[notifications](../README.md#email-and-slack-notifications). This page covers
what is particular to the Go command.

```sh
glus update                                  # sync and update the security set
glus update --plan                           # the steps and commands, run nothing
glus update --pretend --world                # Portage in pretend mode
glus update --world --binary only --notify always
glus update --packages-only dev-lang/rust-bin
glus update --packages-only app-backup/restic --deep --with-bdeps=y
glus update --rebuild "dev-ruby dev-python"   # rebuild every package of these categories
glus update --world -i                       # choose on a full-screen list what is built
glus update --help
```

For the same options, `glus update --plan` writes the same plan as
`glus.sh --plan` did, command for command.

With `--world`, the plan ends the step that updates world with how long its
merges are expected to take, unless the run only downloads:

```text
Estimated duration: about 1h12m30s for 11 of 12 packages, merged one after another, by the tree as it is now
```

The packages are those that [glus emerge](emerge.md) `--deep @world` tells:
the installed ones with another version to install or a rebuild pending,
without those that `--exclude` leaves out. Each counts as
[glus history --predict](history.md#how-long-is-left-and-how-long-it-would-take)
estimates it, by the last merges like it that the emerge log keeps; a package
that never merged is not counted, and the line says how many are. The run may
sync first, emerge adds the new dependencies that only it tells, and with
`--jobs` the merges take less. While a tree that the run mounts is not mounted,
the plan says that it is not estimated: below the mount point is no tree, or an
old one. The plan also leaves out the free space of directories on a share
that it would mount. The run checks their space after mounting it.

## Rebuilding external modules

On Gentoo, preview which drivers need a rebuild for the newest kernel.

```sh
glus kernel modules
glus update --plan --no-security --modules
```

The [module check](kernel.md#external-modules) compares the drivers on disk
with the installed packages. The update builds missing or refused drivers
from source. It warns and skips the build if the binary policy allows only
binary packages or `/usr/src/linux` selects other sources. If the inventory
is incomplete, the step reports an error. Check the named package or path
and run the preview again before rebooting.

## Updating selected packages

`--packages-only` asks emerge to update the selected packages with `-u`.
The build uses `-1` (`--oneshot`) to leave the world set alone. If the installed
version is current, Portage may have nothing to build, even when
[`glus doctor`](doctor.md) recommends a rebuild against a changed library.

```sh
glus update --packages-only app-backup/restic --plan
glus update --packages-only app-backup/restic --pretend
```

The plan prints the commands without running them. The second command asks
Portage to resolve the dependencies. It takes the lock, keeps logs and can
mount shared trees. Neither command installs packages.

Use `--deep` (`-D`) with selected packages to update their installed
dependencies too. `--with-bdeps=y` includes build dependencies, so an update
of Go can rebuild an otherwise current application. These options reach both
the fetch and build commands. Without them, `--packages-only` keeps its
limited update behavior; Portage decides whether to include build
dependencies, including its binary-package policy.

`--go` includes `@golang-rebuild` with `--deep --with-bdeps=y`. Updating that
set without `--deep` can leave Go and the applications unchanged, even when
the compiler has a new sub-slot. `--world` and `--full` already include deep
build dependencies. An explicit `--with-bdeps=n` overrides the build
dependency default of these three modes.

## Choosing what is built

With `-i` (`--interactive`), each build of the run first shows on a full-screen
list what emerge would merge, as emerge lists it, which with `--tree` is from the
last to the first: how emerge shows each merge, the version, and how long it is
expected to take by the last merges like it. The first line tells the time of all
those that stay in the build:

```text
glus update  about 3h22m10s for 41 of 43 packages, merged one after another
build     [ebuild     U  ] dev-lang/rust-1.92.0     about 48m12s
excluded  [ebuild     U  ] net-libs/webkit-gtk-2.52.1  about 1h31m5s
build     [ebuild  N     ] dev-libs/new-1.0         time unknown
```

Space or `x` leaves the package under the cursor out, or takes it in again, and
`e` builds. `q` or Ctrl-C builds nothing and ends the run with exit status 130:
of the steps that follow, only those that run after any failure do. When
something was left out, emerge calculates the build again and
the list comes back with the result, as a package left out may bring others in
or out; `e` on a list without changes starts the build. If emerge cannot do the
rest without a package left out, because another one needs it, the list comes
back as it was and says which.

What is left out is so for the rest of the run, as with `--exclude`, and is not
downloaded either: a list of a later step does not show it again. A build with
nothing to merge shows no list. The mode works with any selection, such as
`--packages-only`, `--rebuild` or `--rebuild-compiler`, and with `--pretend` and
`--fetch`; `--plan` shows no list. It needs a terminal: without one, the run
does not start. Nor does it build when emerge lists the packages in a form that
glus cannot read, as with `--columns` in `EMERGE_DEFAULT_OPTS`. The steps that
repair the system after the updates, such as `@preserved-rebuild`, show no list.

## Configuration

`/etc/portage/glus.yml` holds the settings of the runs on Gentoo, and
`/etc/glus/glus.yml` on Debian and Ubuntu, as `/etc/os-release` tells; `$ETCDIR`
replaces `/etc` when it is set. [`conf/glus.yml`](../conf/glus.yml) is the
default one, with every key commented out. Each key sets the `GLUS_*` variable
of `glus.sh` whose name is the key in capitals, `log_dir` sets `GLUS_LOG_DIR`,
the environment of `glus` may set the same variables, and options override
both:

```yaml
sync: auto
binary: auto
exclude:
  - sys-kernel/gentoo*
  - sys-kernel/bliss-kernel-bin
packages:
  - app-admin/salt
hooks:
  before_compile: /usr/local/sbin/before-compile --quiet
  after_compile: /usr/local/sbin/after-compile
email: admin@example.com
notify: failures
environment:
  EMERGE_OPTS: '${EMERGE_OPTS:+${EMERGE_OPTS} }--usepkg=n --getbinpkg=n'
```

| Keys | Variables |
| --- | --- |
| `sync`, `mount`, `binary`, `clean`, `check`, `qcheck`, `fetch`, `pretend` | `GLUS_SYNC` … `GLUS_PRETEND` |
| `webapps` | `GLUS_WEBAPPS` |
| `exclude`, `packages`: a list of atoms, or atoms separated by spaces | `GLUS_EXCLUDE`, `GLUS_PACKAGES` |
| `go`, `modules`, `live`, `security` | `GLUS_GO` … `GLUS_SECURITY` |
| `hooks`: `before_sync`, `after_sync`, `before_compile`, `after_compile` | `GLUS_BEFORE_SYNC` … `GLUS_AFTER_COMPILE` |
| `clients`, `clients_clean`, `clients_etc`, `clients_etc_exclude`, hooks | [docs/clients.md](clients.md#configuration) |
| `email`, `slack_webhook`, `notify` | `GLUS_EMAIL`, `GLUS_SLACK_WEBHOOK`, `GLUS_NOTIFY` |
| `healthchecks`: `update`, `sync`, `clean`, `maintain`, `clients`, `webapps` | `GLUS_HEALTHCHECKS_UPDATE` … |
| `log_dir`, `log_rotations`, `log_retention_days` | `GLUS_LOG_DIR` … `GLUS_LOG_RETENTION_DAYS` |
| `fetch_attempts`, `fetch_delay`, `cancel_grace`, `lock_file` | `GLUS_FETCH_ATTEMPTS` … `GLUS_LOCK_FILE` |
| `min_free_gb`: the GiB that the builds want free, 0 for no check | `GLUS_MIN_FREE_GB` |
| `audit_exclude`: the directories that `glus audit` does not walk | [docs/audit.md](audit.md#the-walk) |
| `world_keep`: the entries of world that `glus world --redundant` keeps | [docs/world.md](world.md#redundant-entries) |
| `config_readonly`: the files that `glus config-check` shows and does not change, nor with `--fix` | [docs/config-check.md](config-check.md#the-full-screen-list) |
| `quiet`, `debug`, `color` | `GLUS_QUIET`, `GLUS_DEBUG`, `GLUS_COLOR` |
| `environment`: `NAME: value` | `NAME`, for the commands of the run |

A key without a value sets nothing, so the environment or the default applies;
the values are those of the variables, such as `true`, `false` and `auto`, and
the messages name the variables. The `environment` section sets other
variables, such as `EMERGE_OPTS`, and expands `$VAR`, `${VAR}`, `${VAR-word}`,
`${VAR:-word}`, `${VAR+word}` and `${VAR:+word}` as the shell does within double
quotes, with the environment of `glus`, the keys and the variables above.

The file is YAML: keys with a value or a list of values, and the sections
`hooks`, `healthchecks` and `environment`, whose keys take one value each. An
error in it, a key set twice, an unknown key, any other expansion, or a value
that holds a command substitution, `$(…)` or backquotes, stops the run with
exit status 2 and errors that name the file and each line.

As with `glus.sh`, the settings reach the commands of the run, except
`GLUS_SLACK_WEBHOOK` and the `GLUS_HEALTHCHECKS_*` ping URLs: neither the builds
nor the hooks get them.

### glus.conf

Without `glus.yml`, and not when it is a link to a file that is gone, which
stops the run, `glus` reads `/etc/portage/glus.conf`, the shell file that
`glus.sh` sourced, and warns that it is deprecated; with both, it reads
`glus.yml` and warns that `glus.conf` is not read. `glus.conf` is read, not run:
it may hold `VAR=value` lines, quotes, `$VAR` and `${VAR}`, `export` and
`source`, as Portage reads `make.conf`, and the same expansions as the
`environment` section. A line that is not an assignment, any other expansion in
braces, or a command substitution stops the run as in `glus.yml`. To move to
`glus.yml`, write each `GLUS_*` variable as its key and any other variable in
`environment`, then remove `glus.conf`; `glus update --plan` shows the same plan
with both.

## Differences from glus.sh

* The help says `glus update`, and describes `--world` as the update of the
  whole world set with its dependencies.
* An empty word after `-e` or `-X` (`--exclude`) or `--email` excludes nothing or
  sends no email, as an empty `GLUS_EXCLUDE` or `GLUS_EMAIL` does, and one
  after `-b` is refused with the values it may take; `glus.sh` stopped on a
  shell error for all three.
* The run needs neither `flock`, `curl` nor `mailx`: `glus update` takes the
  lock, posts to Slack and writes the email itself, which it hands to the
  `/usr/sbin/sendmail` of the mail transfer agent. The Slack request follows no redirect and uses the
  proxy of the environment (`https_proxy`), and the webhook stays out of every
  argument list and log, as before.
* The lock file is created with mode 0600.
* The run is the process `glus`, not a shell that runs `glus.sh`. Called
  through the link `/usr/sbin/glus.sh`, it keeps that name in its arguments,
  where a tool such as a hook finds the run, as the next section tells.
* The unmounts at the end of a run that a signal stopped are logged as
  `command-standalone-*.log`, because they belong to no step.
* A build that fails while the OOM killer kills its processes runs once more
  without packages in parallel, when it had them. The summary tells what was
  killed, while which packages were built, and how many jobs of make to give them
  (see [retry controls](../README.md#retry-and-cancellation-controls)).
* The summary ends with the warnings and errors that the packages of the run
  told, and the run directory keeps all their messages in `messages.txt` (see
  [run logs](../README.md#run-logs-and-summaries)), then the Gentoo news that
  came during the run and the count of those unread, and what still runs the
  old code: the services and processes that run replaced files, and a pending
  reboot.
* `--clean` removes nothing when `emerge --depclean` would remove a package
  that a service or a running program uses, and removes exactly what it
  simulated otherwise (see
  [docs/clients.md](clients.md#removing-unused-packages)), so the plan shows
  `emerge --pretend --depclean` where `glus.sh` showed `emerge --depclean`.
* With clients in `glus.yml`, the update ends by installing its binary packages
  on them (see [docs/clients.md](clients.md)).

## Parts of the run

`glus sync`, `glus clean`, `glus maintain` and `glus clients` run some of the steps of
`glus update`, with what makes a run: `glus.yml`, the lock, the mounts of the
shared trees, the logs and the summary, the notifications and the handling of
signals. Each takes the options of `glus update` that apply to it and refuses
the others; its `--help` lists them. `fetch` of `glus.yml` holds only for
`glus update`, and `pretend` only for the commands that take `--pretend`:
`glus sync` syncs whatever it says.

```sh
glus sync                   # sync Portage where GLUS_SYNC lets it
glus sync -S                # sync even where GLUS_SYNC=false or the tree is shared
glus clean --pretend        # what depclean and glus eclean would remove
glus clean app-misc/screen  # remove screen and its entry of world, then clean
glus maintain --qcheck      # rebuild what updates broke, and check the packages
glus maintain --plan
```

* `glus sync` runs `GLUS_BEFORE_SYNC`, `emaint -a sync` and `GLUS_AFTER_SYNC`.
  `GLUS_SYNC` decides as in an update: `false` skips the sync, and `auto` skips
  it when the gentoo repository is on a network file system; `-S` syncs anyway.
  The location comes directly from `repos.conf` and legacy `PORTDIR` settings,
  including trees awaiting a mount, without calling `portageq get_repo_path`.
  Build settings are also read in Go: `profile.env`, `make.globals`, profile
  defaults, `make.conf`, then the environment. `FEATURES` keeps its incremental
  additions and removals. `PORTAGE_CONFIGROOT` selects the configuration files.
* Automatic mounting reads `/etc/fstab` and `/proc/self/mountinfo` locally
  and checks each real mount again. An unknown mount state stops the run.
  On clients only mount targets and types are returned over SSH.
* glus reads the local package database, procfs, enabled services and kernel
  links directly. On a client it checks that client's files over SSH.
* If a selected package has disappeared, glus simulates removal once more.
  A stale result or an unreadable or malformed package inventory stops removal,
  including on clients. Named removals require the same selection on retry.
* `glus clean` runs `emerge --depclean`, unless it would remove a package in
  use (see [docs/clients.md](clients.md#removing-unused-packages)), then
  `glus eclean packages` when the host uses binary packages (`--binary`) or
  has clients, and then `glus eclean distfiles`, as `glus update --clean` does.
  It builds nothing and runs no hook. With `--with-bdeps=n`, depclean removes
  too the packages that only build others, such as compilers and build tools
  outside `@system`: for a host that installs binary packages, as
  `clients_clean` does on the clients; one that builds from source installs
  them again with its next build.
* `glus clean PACKAGE...` first removes the installed packages that the
  atoms name, as `category/name` or a version such as `=category/name-1.2`,
  with their entries of world: `emerge --depclean` of each, which removes a
  package that world selects too, as long as no other installed package needs
  it. The same guard as above applies, as does `--with-bdeps`. When another
  package needs one, it names them, as `emerge --depclean --verbose` tells,
  removes nothing and stops; it removes nothing either when an atom matches no
  installed package, or a package that a client of the host has. Then the
  usual clean removes what only they pulled in. It is only for Gentoo.
* `glus clients` installs the binary packages of the host on its clients; see
  [docs/clients.md](clients.md).
* `glus maintain` runs the end of an update without updating packages:
  `GLUS_BEFORE_COMPILE`, the merge of the updates of `/etc/portage`,
  `glus webapps` (unless `--no-webapps`), `@preserved-rebuild`, the build of
  Nokogiri when it warns that libxml2 or libxslt changed, `glus perl-cleaner`,
  `glus revdep` when `--check` is on, `glus qcheck` when `--qcheck` is on too,
  `GLUS_AFTER_COMPILE`, [`glus world --fix`](world.md) and the check of systemd.
  It skips depclean and archive cleanup even with `GLUS_CLEAN=true`.
  [Perl maintenance](perl-cleaner.md) can still remove known leftovers, and
  `glus world --fix` can drop invalid or uninstalled selections.

Each command checks only the hooks that it runs. Its run directories are named
after it, `sync-…`, `clean-…`, `maintain-…` and `clients-…`, beside the `run-…` of the
updates, and each command rotates its own: a sync every hour does not remove the
logs of the weekly update. The summary and the subject of the email name the
command, as in `GLUS sync on host: success (exit 0)`; those of `glus update`
keep the words of `glus.sh`.

## Following the runs

`glus status` tells whether a run of any of these commands is in progress. If
one is, it shows the process that holds the lock, when the run started, the
steps that it finished, the command that it runs with its log, and what it
mounted. Below a command that merges packages, it tells each merge that runs
with how long is left, as
[glus history --running](history.md#how-long-is-left-and-how-long-it-would-take)
does, and how long the merges that the command listed and have not begun are
expected to take, one after another:

```text
Running: step 6, for 25m10s: emerge -v -1 --keep-going --fail-clean y --ask=n -uDN world --complete-graph=y --with-bdeps=y
  Log: /var/log/glus/run-20261204T020000Z-812/command-6-1823641.log
  Merge of sys-devel/gcc-14.3.0 (3 of 12), for 10m0s: about 20m25s left by the median of its last 3 merges of 14.3.0
  Still to merge: about 41m30s for 8 of 9 packages, merged one after another
```

A failed merge drops out of the estimate. With `--keep-going`, emerge goes on
with the others. When no run is active, `glus status` shows how the last run
ended and lists any newer runs that stopped without a summary. It reads
`/proc/locks` and the run logs without taking the lock.

In a script, wait only while `glus status` returns 1 (a run is active).
Pass on exit codes 2 (usage error) and 3 (unreadable lock or logs).
Exit code 0 means the lock was free when checked. The last run may have
failed, and another run can start at any time.

```sh
until glus status >/dev/null; do
    status=$?
    [ "$status" -eq 1 ] || exit "$status"
    sleep 60 || exit "$?"
done
```

### Skipping packages of a build that runs

`glus queue` shows what the emerge that runs has left: the packages that it
builds now, with how long is left of each, and those that it goes on with, as it
listed them. On a terminal they show on a full-screen list, where packages can be
skipped without stopping the run:

```text
glus queue  about 1h52m30s for 2 of 3 packages, merged one after another
skip     [ebuild     U  ] dev-db/big-8.3.13     for 25m10s: about 2h10m0s left by its last merge
build    [ebuild     U  ] sys-devel/gcc-14.3.0  about 1h40m0s
build    [ebuild     U  ] dev-libs/foo-1.2      about 12m30s
install  [binary  N     ] app-misc/ready-1.0    time unknown
```

Space or `x` skips the package under the cursor, or builds it after all, and `e`
tells the run, after asking. `q` changes nothing. The run stops the build of a
skipped package when emerge reaches it, or at once if it is being built, and
goes on with the others. It never stops a merge: a package whose files are
already going to the system is merged, and the run warns of it.

emerge does not build either the packages that need the version that was
skipped. When it builds packages in parallel, it waits for those that it already
began before it goes on. Neither the skipped packages nor those fail the run,
which goes on with its next steps and tells both in its summary:

```text
Skipped with glus queue: dev-db/big-8.3.13
Not built, as they need a skipped package: dev-db/big-tools-8.3
```

A version stays skipped for the rest of the run, in its later updates and in the
rebuild of the preserved packages too, until the list takes it back. The steps of
Perl and of the broken libraries, which rebuild installed versions, do not look
at it. The next run builds it again: to leave it out from the start, use
`--exclude`, or [`-i`](#choosing-what-is-built) before the build.

Elsewhere, and with `--no-interactive`, `glus queue` writes the packages, as it
does for a build that cannot skip them: that of a run that an older glus began,
or of a command other than emerge, such as `glus revdep`. With `--quiet` in
`EMERGE_DEFAULT_OPTS`, emerge does not tell what it goes on with, and `glus queue`
writes only what it builds now. Run it as the user that runs glus.

### Reading the logs

`glus logs` lists the runs in the log directory, oldest first, with the command,
the state, the exit status and the duration of each one. Both `glus logs`
and `glus status` mark a run as `(partial)` if it only simulates an update,
downloads packages or updates selected packages or clients. `glus doctor`
leaves these runs out of its last update check.

Partial runs still count towards [log rotation](../README.md#run-logs-and-summaries).
To simulate an update without removing any earlier logs, disable both limits
for this run.

```sh
glus update --pretend --log-rotations 0 --log-retention-days 0
```

The next update applies its own limits again. Copy any logs you need to keep
outside the log directory before then.

`glus logs RUN` shows
the summary of a run, or what an unfinished run recorded, and the log of each
command with the number of its step; `glus logs RUN STEP` prints the output of
the commands of that step. RUN is `last`, the name of a command for its newest
run, or a part of the name of a run directory:

```sh
glus logs
glus logs last
glus logs update 6                  # the output of step 6 of the newest update
glus logs 20261204T1152 standalone  # its mounts and unmounts
```

To read a copy of the logs, pass the directory that holds the run directories.
Quote its name so the shell passes any spaces or brackets literally.

```sh
glus logs --log-dir '/srv/logs[1]' update 6
```

An empty or missing `summary.txt` is normal during a run. A run that no
longer holds the lock and still has no summary appears as `unfinished`.
If the summary exists but cannot be read, `glus logs` lists the run as
`unknown`, reports the error on standard error and exits with 3. Other runs
remain accessible. To read a step of the affected run, use `glus logs RUN STEP`
with its metadata and command logs intact.

If a selected command log is missing or unreadable, `glus logs RUN STEP`
continues printing the readable logs, reports the affected file on stderr
and exits with 3 (incomplete). A run or step that names nothing exits with 2.

Both read the lock and the log directory that the runs use, from
`/etc/portage/glus.yml` and the environment; `--log-dir` points `glus logs` and
`glus status` at another directory. They also read the logs that `glus.sh` left.

[glus mcp](mcp.md) exposes `status` by default. Its `logs` tool requires
explicit policy opt-in and accepts a run reference and optional step; it does
not accept an alternate log directory. MCP applies output limits and filtering
and preserves the diagnostic exit code, including incomplete log reads.

## Moving from glus.sh

`glus update` reads the `glus.conf` that `glus.sh` read, until `glus.yml`
replaces it (see [glus.conf](#glusconf)), and writes its logs in the same
directory. `make install`, or the package of the distribution, turns
`/usr/sbin/glus.sh` into a link to `glus`, which runs `glus update` when it is
called by that name: scheduled jobs and scripts that call `glus.sh` run
`glus update` with the same options. Keep the script to compare the plans:

```sh
cp -p /usr/sbin/glus.sh /root/glus.sh.bash
make build
make install
glus.sh --plan     # compare with: /root/glus.sh.bash --plan
```

The name matters to hooks. A hook may look for `glus.sh` among its parent
processes to learn that the run already holds the lock; if it does not find
it, the hook finds the lock taken and fails, and the run stops before it
builds. Through the link, the run's process is `glus.sh`, as the script was.
A wrapper must keep that name too, with `exec -a /usr/sbin/glus.sh`.
`--plan` and `--pretend` run no hooks, so only a real run shows such a failure.

`make build` writes a static binary, which also runs on the hosts that receive
it from another machine. To go back, restore `/root/glus.sh.bash` as
`/usr/sbin/glus.sh`.

## Rebuild by compiler

```sh
glus update --rebuild-compiler gcc,clang --plan
glus update --rebuild-compiler gcc,clang --include-unknown --pretend
glus update --rebuild-compiler go,rust --pretend
glus update --rebuild-compiler gcc --include-unknown --rebuild-packages app-arch/zstd --pretend
glus update --rebuild-compiler gcc -X "net-libs/webkit-gtk =dev-lang/python-3.13* @heavy" --pretend
# After reviewing the inventory and Portage's resolution:
glus update --rebuild-compiler gcc --include-unknown --rebuild-packages app-arch/zstd
```

The selection uses the same [compiler inventory](emerge.md#inventory-by-compiler)
as `glus emerge`: `gcc` and `clang` take what they compiled, and
[`llvm`, `go` and `rust`](emerge.md#users-of-llvm-go-and-rust) what uses them:
`llvm` takes Mesa, and `clang` a Firefox built with `USE=clang`. Programs of Go
and Rust hold the standard library of the compiler that built them, so a fix
there reaches them only when they are built again.

`--rebuild-packages` limits the inventory to installed atoms
or sets; `--exclude` (`-X`, also `-e`) removes packages before inspection, and
replaces the `exclude` of `glus.yml`. It takes sets here too, such as one of
`/etc/portage/sets`. emerge accepts only names and slots to exclude, so Glus gives
it the installed slots that a set, a version or a repository stands for.
Configured `packages` is not a compiler filter. `--include-unknown` broadens coverage and can select
packages containing only scripts or data; review its output before a large run.

A blocked or incomplete plan refuses the entire selection before fetching or
building. Resolve the reported missing ebuilds, masks or read errors, or
explicitly exclude a package; excluded packages are not rebuilt. Original
versions, slots and repositories remain pinned. Portage resolves dependencies
and may need to install or change dependencies; `--pretend` is the authoritative
preview of that graph. USE flags and compiler choice follow current Portage
configuration, including package.env; this option does not force CC or restore
historical flags or compiler versions.

The operation uses explicit atoms without `--update`, with `--oneshot`,
`--with-bdeps=y` and binary package reuse disabled. It ignores `EMERGE_OPTS`
and passes `--ignore-default-opts` so inherited update, binary-only or removal
options cannot change the operation. An explicit/configured binary-only policy
is refused. `--plan` runs no external commands; `--pretend` calls emerge only
in pretend mode. Ordinary logging, locking and mount handling remain active
for real runs. Sync, toolchain switching, hooks and general maintenance are
omitted, as for category rebuilds. Compiler versions should already be prepared.

A compiler rebuild records the evidence and exact command in its run log.
It does not install a global provenance hook or automatically resume a failed
run: inspect the failure and narrow `--rebuild-packages` for the remaining work.

## Debian and Ubuntu

On Debian and Ubuntu, as `/etc/os-release` tells, the runs maintain the
system with apt, and read their settings from `/etc/glus/glus.yml`. The
options of Portage, such as `--world`, `--binary` or `--exclude`, are a
mistake on the command line; the settings that only Gentoo uses, such as
`mount`, `binary`, `packages`, `clients` and its hooks, are ignored with a
warning, so one `glus.yml` may serve hosts of either distribution.

```sh
glus update                       # update the lists, upgrade every package, check
glus update --pretend             # what apt-get would upgrade, changing nothing
glus update --packages-only "openssl libssl3t64"
glus sync                         # apt-get update, between the sync hooks
glus clean                        # apt-get autoremove, then apt-get clean
glus clean --pretend
glus maintain                     # dpkg --configure -a, then the checks
```

`glus update` updates the package lists as `glus sync` does, runs the
`before_compile` hook, has dpkg configure what an interrupted upgrade left
(`dpkg --configure -a`), and upgrades every package with
`apt-get dist-upgrade`, which installs and removes packages as their
dependencies change, as `apt full-upgrade` does. Then, unless `check` is false,
`apt-get check` checks the dependencies and, with `qcheck`, `glus qcheck` the
files of the packages; the `after_compile` hook follows. With `clean`, it
removes the packages that nothing needs before the checks, and apt's archives
at the end.

`--pretend` simulates the upgrade with `apt-get -s`, and what dpkg would
configure with `dpkg --no-act`, and does not update the lists; `--fetch`
updates them and downloads the upgrade without installing it.
`--packages-only` upgrades the packages named, if installed, with
`apt-get install --only-upgrade`, and nothing else: no sync, hooks or
maintenance.

Before the upgrade, the run checks that the filesystems of
`/var/cache/apt/archives` and `/` have `min_free_gb` free, and that `/boot`, out
of a container, has room for a kernel as large as the largest one that it holds:
an upgrade of the kernel writes the new one before it removes any, and fills a
small `/boot` midway. A failure of apt-get or dpkg is told in the summary with
the errors that they reported, such as the script of a package that failed.
The summary also tells the reboot that packages ask for in
`/run/reboot-required`, with those that asked; in a container, which runs the
kernel of its host, it tells nothing of the kernel.

`glus sync` runs `apt-get update` between the `before_sync` and `after_sync`
hooks, and tries again after a failure, up to `fetch_attempts` times and
`fetch_delay` seconds apart. A run that could not download some lists fails
too, though `apt-get` keeps the old lists, warns and exits 0 then, as when a
mirror does not answer. `glus clean` removes the packages that nothing
needs, without `--purge`, so their configuration files stay, and then the
package archives that apt downloaded; with `--pretend`, it shows what
`apt-get -s autoremove` would remove. `glus maintain` runs the end of
`glus update` without upgrading packages: between the compile hooks, dpkg
configures what an interrupted upgrade left, and `apt-get check` and
`glus qcheck` check the system. It does not run `apt-get -f install`, which may
remove packages to mend broken dependencies.

Every command of apt runs without questions, as `DEBIAN_FRONTEND=noninteractive`
sets, and keeps the configuration files that the administrator changed
(`--force-confdef --force-confold`); `glus etc-update` reviews the new ones.
needrestart lists the services to restart without restarting them. apt waits up
to ten minutes for the lock of dpkg that another program, such as
unattended-upgrades, holds; apt before 1.9, as that of Ubuntu 18.04, does not
wait, and the run tries again as after a failed fetch.
