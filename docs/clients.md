# glus clients

A host that builds binary packages can install them on other systems, its
clients, over SSH. `glus update` does it at its end, once the host is up to
date, checked and clean, and `glus clients` does it on its own:

```sh
glus clients                 # every client of glus.yml, in its order
glus clients vm2             # the client vm2.example.com only
glus clients 'web[0-9]+'     # those whose name matches the expression
glus clients --plan          # the commands for each client, run nothing
glus clients --pretend       # what each client would install, change nothing
glus clients --clients-clean # and remove what nothing needs from each
```

The clients build nothing: they need `emerge`, `glus` for the check of their
libraries with `glus revdep`, `rsync` for the copy of the configuration, and the
POSIX tools that the check of what is in use runs (`sh`, `awk`, `readlink` and
`find`; those of BusyBox do). They install the packages from the trees of the
host, which their `fstab` mounts, over NFS or Sermo.

`glus clients` takes the lock, the logs, the summary and the notifications of
the other commands. Its run directories are named `clients-…`, and the
`clients` key of `healthchecks` names its check, which a run that names some
of the clients does not ping.

## Configuration

The clients are SSH destinations in `/etc/portage/glus.yml`. Root of the host
logs in to each with its key, without a password and without a question: ssh
runs with `BatchMode=yes`, so a host key that `known_hosts` lacks fails the
client. A connection waits 15 seconds and is tried 8 times, for a network whose
tunnel takes over a minute to come back.

```yaml
clients:
  - root@vm1.example.com
  - vm2.example.com
clients_clean: true
clients_etc_exclude:
  - savedconfig
hooks:
  before_clients: /usr/local/sbin/copy-packages
  client_keeps_etc: /usr/local/sbin/keeps-portage-config
  client_prepare: /usr/local/sbin/prepare-update
  client_mounted: /usr/local/sbin/apply-portage-config
  client_finish: /usr/local/sbin/after-update
```

| Keys | Variables | |
| --- | --- | --- |
| `clients`: a list of SSH destinations | `GLUS_CLIENTS` | none by default |
| `clients_clean` | `GLUS_CLIENTS_CLEAN` | `false`; `--[no-]clients-clean` |
| `clients_etc` | `GLUS_CLIENTS_ETC` | `true`: copy `/etc/portage` |
| `clients_etc_exclude`: a list of paths | `GLUS_CLIENTS_ETC_EXCLUDE` | what the copy leaves alone |
| `hooks`: `before_clients` and the four `client_*` | `GLUS_BEFORE_CLIENTS`, `GLUS_CLIENT_*` | below |

`before_clients` runs on the host, before the first client, and must exist
there. The other hooks run on each client, through ssh, so glus checks their
syntax only. Each is a command with its arguments, without shell operators, as
the other hooks.

## The update of a client

For each client, in the order of `glus.yml`:

1. `ssh … true`: a client that cannot be reached fails, and the next one starts.
2. `client_keeps_etc` tells whether the client keeps its own Portage
   configuration: it does when the hook exits with 0, and takes that of the host
   when it exits with 1. Any other status fails the client.
3. Unless the client keeps its configuration, or `clients_etc: false`,
   `rsync -a -i --delete-during` copies `/etc/portage` of the host to the
   client. It never copies `glus.yml` and `glus.conf`, which hold the clients,
   the hooks and the secrets of the notifications, and leaves alone the paths of
   `clients_etc_exclude`, as `rsync --exclude` takes them.
4. `client_prepare`. When it fails, the update of the client goes on, and the
   client counts as failed.
5. The entries of the client's `fstab` below `/usr/portage`, `/var/db/repos`,
   `/var/cache/binpkgs` and `/var/cache/distfiles` that are not mounted are
   mounted, with `sermoctl` when the client has Sermo, as glus mounts them on
   the host (see [shared Portage trees](../README.md#shared-portage-trees)).
6. `client_mounted`, once the trees are there and before anything is installed.
7. `emerge -u1K --keep-going sys-libs/glibc sys-devel/gcc:SLOT`, the C library
   and the slot of GCC that the host builds with, which `gcc-config -c` tells.
   The packages of the host ask for their versions of the symbols of the C
   library and of `libstdc++`, and nothing depends on them, so world could
   install a program first, or skip them with `--keep-going`. When they fail,
   nothing else is installed on that client.
8. `emerge -u1K portage`.
9. `emerge -uKDN world --complete-graph=y --keep-going`.
10. With `clients_clean`, and only after a world that went, the removal of the
    packages that nothing needs, with `--with-bdeps=n`, as below.
11. `glus revdep --list`. A client where it does not find the system
    consistent stops the update of the clients after it, which would get the
    same packages.
12. What step 5 mounted is unmounted, also after a failure, and then
    `client_finish` runs, after a failure of steps 8 to 11 too. When step 5,
    `client_mounted` or step 7 fails, the update of the client ends with the
    unmount, without `client_finish`, and so it does when an unmount fails. A
    signal stops the update, and the end of the run unmounts it; what stays
    mounted is listed as `Still mounted:`, as `client:path`, in the summary.

A client that fails does not stop the others. The summary names the clients
with errors, and those that a broken one left out, and the run fails.

`glus update` updates the clients after cleaning the host and before the check
of systemd, when `glus.yml` has clients, unless it pretends, only downloads
(`--fetch`), or builds only some packages (`--packages-only`, `--rebuild`,
`--rebuild-compiler`).

A plan (`--plan`) shows the commands for each client and runs none of them: it
reaches no client. A pretend run (`--pretend`) reaches the clients, asks
`client_keeps_etc`, mounts and unmounts their trees, copies nothing
(`rsync -n`), runs `emerge` and the removal of unused packages in pretend
mode, and runs `glus revdep --list`. It does not run `client_prepare`,
`client_mounted` and `client_finish`, which change the client.

## Removing unused packages

`emerge --depclean` removes what the world set does not need. A package that a
service starts, or that a running program uses, but that world misses, goes
with it. So glus first asks `emerge --pretend --depclean` what it would remove,
then looks on that system for:

* the services enabled at boot: the links of the runlevels of OpenRC, with the
  slot of PHP-FPM that the link of `eselect php` names, and the units that
  systemd's `.wants`, `.requires` and `.upholds` directories enable, or a link of
  `/etc/systemd/system` itself, as that of a display manager;
* the files that processes run or map, from `/proc/PID/exe` and
  `/proc/PID/maps`, deleted ones included, through the real directories of the
  files, as `/lib64` is a link on merged-usr.
* the files of the running kernel: its modules, below `/lib/modules/RELEASE`,
  and the sources that its `build` and `source` links name. depclean removes
  the sources of a kernel that is no longer the newest one, even while it runs,
  and with them the builds of its external modules.

When a package that it would remove holds one of them, glus removes nothing and
fails, naming each such package with the running kernel, its services and the
first processes that use it:

```text
[ERROR] Depclean cancelled: it would remove packages in use, which world lacks:
[ERROR]   dev-db/redis-7.2.4: service redis in runlevel default
[ERROR] Add them to world with emerge --noreplace and run it again
```

Otherwise it removes what it simulated, and only that:
`emerge --depclean =category/name-version …`. This is the removal of
`glus clean`, of `glus update --clean` and of the clients.

On a host with clients, the removal leaves out every package that a client has
installed (`--exclude=category/name`), since the host builds it for them, and
`glus eclean packages` keeps the binary packages that only the clients need.
The host copies its own `/etc/eclean/packages.exclude`, if present, into a
temporary file and appends the packages installed only on clients. It passes
that file to [glus eclean](eclean.md#the-exclusion-file) with `-e`. If the
host cannot read its exclusions, including through a broken link, it reports
the failure and skips the cleanup of binary packages.

The packages of each client are read before the host is
cleaned: a client that cannot tell them, or that names none, stops the
cleaning, and nothing is removed.
