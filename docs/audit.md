# glus audit

`glus audit` checks the security of a Gentoo system, without changing
anything: who can log in, as whom, with what, and who can change the files that
decide it. Each check takes a line, with what to do about what it found.

```sh
glus audit           # every check, the walk of the file systems included
glus audit --quick   # without the walk: the accounts and the files of /etc
glus audit --json    # one JSON object, for monitoring
```

```text
GLUS audit on host: 5 checks need attention
  ok         base-layout: the base directories have their owners and modes
  ok         sensitive-files: 241 files of the accounts, logins and root's programs have their owners and modes
  ok         preload: no /etc/ld.so.preload
  attention  sysctl: 2 kernel settings to harden; set them in /etc/sysctl.d, and run sysctl --system
               kernel.dmesg_restrict = 0, 1 wanted
               dev.tty.ldisc_autoload = 1, 0 wanted
  attention  passwd: 1 problem; the accounts of a shared UID own each other's files
               UID 120: app, app-old
  ok         group: 88 groups, each with its own name and GID
  ok         shadow: a line in /etc/shadow for each account, and in /etc/gshadow for each group
  ok         superusers: only root has UID 0
  ok         primary-groups: the primary group of every account exists
  ok         packaged-accounts: 96 account packages applied as installed
  attention  removed-accounts: 2 accounts; userdel NAME removes one, once nothing needs its files
               postfix (UID 207): removed 2026-03-02, owns 12 files
               nagios (UID 268): removed 2025-11-20
  attention  homes: 1 account
               jane: its home /home/jane does not exist
  ok         passwords: every account has a strong password or none that logs in
  ok         login-shells: every login shell is a program of /etc/shells
  ok         ssh-files: only their accounts can change the SSH files of the homes
  ok         sshd: no setting lets someone log in too easily
  ok         listening: 6 sockets wait, each held by a program of a package or by the kernel
               tcp 0.0.0.0:22: sshd: /usr/sbin/sshd of net-misc/openssh-10.2_p1
               tcp [::]:22: sshd: /usr/sbin/sshd of net-misc/openssh-10.2_p1
               tcp 127.0.0.1:3306: mariadbd: /usr/sbin/mariadbd of dev-db/mariadb-11.4.8
               tcp [::]:443: nginx: /usr/sbin/nginx of www-servers/nginx-1.28.0
               udp 0.0.0.0:123: chronyd: /usr/sbin/chronyd of net-misc/chrony-4.7
               udp [::1]:123: chronyd: /usr/sbin/chronyd of net-misc/chrony-4.7
  attention  unowned-files: 1 path; give them an owner with chown, or delete them
               /home/joe: UID 1005 without an account, and 840 paths below it
  ok         setuid-files: 29 setuid or setgid files, each as its package installed it
  ok         capabilities: 3 files with capabilities, each as its package installed it
  ok         world-writable: no file that everyone can write, and the sticky bit on the directories that everyone can write
```

Run it as root: a user reads neither `/etc/shadow` nor the directories of the
others, and the checks that need them are `unknown`.

## Checks

| Check | Needs attention when |
| --- | --- |
| `base-layout` | a base directory is missing, is not root's, or others can write it; `/tmp` and such are not 1777 |
| `sensitive-files` | a file that decides who logs in or what root runs is not root's, or others can change or read it |
| `preload` | `/etc/ld.so.preload` names libraries, which every program loads |
| `sysctl` | a setting of the running kernel could harden it more, such as `kernel.dmesg_restrict = 0` |
| `passwd` | a line of `/etc/passwd` is malformed, or accounts share a name or a UID |
| `group` | a line of `/etc/group` is malformed, groups share a name or a GID, or a member has no account |
| `shadow` | `shadow` or `gshadow` miss an account or a group, or hold others; `passwd` or `group` hold a password |
| `superusers` | an account besides root has UID 0, or root is missing |
| `primary-groups` | the primary group of an account does not exist |
| `packaged-accounts` | an account or a group differs from what its `acct-user` or `acct-group` package sets |
| `removed-accounts` | accounts remain whose packages were removed |
| `homes` | an account that logs in lacks a home of its own that only it writes, or others can write a home |
| `passwords` | an account logs in without a password, or with a DES, MD5, NT or SHA-1 hash |
| `login-shells` | a login shell is no program of `/etc/shells`, or a system account logs in with a password |
| `ssh-files` | others can change a `.ssh` or its authorized keys, or read a private key there |
| `sshd` | a setting of the SSH server lets someone in too easily, such as `PermitRootLogin yes` |
| `listening` | a program that no package installed holds a socket that waits for connections or datagrams |
| `unowned-files` | the user or the group of a file has no account |
| `setuid-files` | no package installed a setuid or setgid file, or its content changed since |
| `capabilities` | no package installed a file with capabilities, or its content changed since |
| `world-writable` | others can reach a file that everyone can write, or such a directory without the sticky bit |

`base-layout` checks `/`, `/etc`, `/usr`, `/usr/bin`, `/var`, `/dev`, `/root`,
`/tmp` and `/var/tmp`, which must exist, and `/bin`, `/sbin`, `/lib`, `/boot`,
`/home`, `/opt`, `/run`, the directories of `/usr` and `/var` and such when
they do: root owns them and only root writes them, but for `/var/log`, which
the group `syslog` may write, as the rsyslog of Ubuntu needs, and `/proc` and
`/sys` in an unprivileged user namespace, which the kernel's overflow UID owns;
`/tmp`, `/var/tmp` and `/dev/shm` have mode 1777; others cannot enter `/root`.
A link, such as `/bin` on a merged `/usr`, must lead to a directory.

### Accounts

An account logs in when its shell is not `nologin`, `false`, `true`, or `sync`,
`halt` and `shutdown`, the shells of the accounts that run them; an empty shell
is `/bin/sh`. A system account is one with a UID below `UID_MIN` of
`/etc/login.defs`, 1000 without it, root aside. A password logs in unless it
starts with `!` or `*`, which lock it; an empty one logs in without asking.

`homes` asks a home of its own, that its group and others cannot write, only of
the accounts that log in: those of services often have a home that does not
exist, such as the `/var/spool/lpd` of `lp`, or one they share, such as
`/var/spool/mail`. Their homes are those of their `acct-user` packages, which
`packaged-accounts` compares. A system account with a login shell may also share
the home of root, as `operator` does, which only root can write, or have a
locked password and a home that does not exist: nothing logs in as it.

`packaged-accounts` reads from the environment that Portage saved for each
installed `acct-user` package what the eclass applies to its account when it
installs it: the home, the shell, the primary group and the other groups. It
reports an account that is missing or that the eclass marked as removed while
its package is installed, and leaves alone an account of a package with
`ACCT_USER_NO_MODIFY`. Of the home, it reports what lets someone else change or
read it: another owner than root, a group that can write it, and permissions
for others that the package does not give. A home that root owns instead, such
as `/var/www` of `acct-user/apache`, is safer than one its service can write,
and does not count; nor does a home that another package records as well, as
the services that share `/var/spool/mail` do, for that package may set others.
`emerge --oneshot` of the package applies them again. Of each `acct-group`
package, it reports a group that is missing.

`removed-accounts` lists the accounts whose comment holds `user account removed`,
which the `acct-user` eclass adds when it removes their package: it locks them
and gives them `/sbin/nologin`, and leaves them and their files. Each line says
when, whether the account is still unlocked or has a login shell, how many
files it owns, as the walk counted them, and whether its package is installed
again. `userdel NAME` removes it; give its files to another owner first, or an
account created later with its UID would own them.

`passwords` and `shadow` need `/etc/shadow`; `shadow` reads `/etc/gshadow`
only when the system has it.

### Files

`sensitive-files` checks the files and directories that hold the accounts
(`passwd`, `group`, `shadow`, `gshadow` and their `-` copies), decide who logs
in (`shells`, `login.defs`, `securetty`, `pam.d`, `security`, `nsswitch.conf`,
`sudoers`, `sudoers.d`, `doas.conf`, the configuration and host keys of
`/etc/ssh`) and what root runs (`crontab`, `cron.d` and the `cron.*` scripts,
`init.d`, `conf.d`, `local.d`, `profile`, `profile.d`, `bash/bashrc`,
`environment`, `ld.so.conf`, `ld.so.preload`, `fstab`, `make.conf` and the
`bashrc` of Portage, and on Debian and Ubuntu `bash.bashrc` and the sources,
keys, preferences and settings of apt in `/etc/apt`). Their group may be any but
for `shadow` and `gshadow`, `root` or `shadow`. Others may list `sudoers.d`,
which Debian installs with mode 0755, but not read its files. A crontab of
`/var/spool/cron/crontabs` may belong to the account of its name. A link is no
file of its own: the file it points to counts where a rule names it.

`sshd` runs the server's `sshd -T`, which tells the settings in effect, and
reports `PermitEmptyPasswords yes`, `PermitRootLogin yes`, `StrictModes no`,
`PermitUserEnvironment yes`, `HostbasedAuthentication yes` and
`IgnoreRhosts no`. It is `skipped` without `/usr/sbin/sshd`, and `unknown` when
`sshd -T` fails, as it does for a user who cannot read the host keys.

`sysctl` reads the settings of the running kernel in `/proc/sys`, not the files
of `/etc/sysctl.d`, and wants:

| Setting | Wanted | Why |
| --- | --- | --- |
| `kernel.kptr_restrict` | 1 or 2 | hides the addresses of the kernel from the users |
| `kernel.dmesg_restrict` | 1 | keeps the log of the kernel from the users |
| `kernel.yama.ptrace_scope` | 1 or more | a process traces only its children |
| `kernel.perf_event_paranoid` | 2 or more | the users do not profile the kernel |
| `kernel.unprivileged_bpf_disabled` | 1 or 2 | the users load no BPF programs into the kernel |
| `kernel.randomize_va_space` | 2 | the stack, the libraries and the heap lie at random addresses |
| `dev.tty.ldisc_autoload` | 0 | the users do not load line disciplines, an old source of exploits |
| `fs.protected_hardlinks`, `fs.protected_symlinks` | 1 | links in shared directories do not lead others astray |
| `fs.protected_fifos`, `fs.protected_regular` | 1 or 2 | nor FIFOs and files of others in sticky directories |
| `fs.suid_dumpable` | 0 or 2 | a setuid program leaves no core that its user can read |
| `net.ipv4.tcp_syncookies` | 1 | a SYN flood does not fill the queue of connections |
| `net.ipv4.icmp_echo_ignore_broadcasts` | 1 | the host does not answer pings to broadcast addresses |
| `net.ipv4.conf.{all,default}.accept_redirects` | 0 | no one changes the routes of the host with ICMP redirects |
| `net.ipv6.conf.{all,default}.accept_redirects` | 0 | nor with those of ICMPv6 |
| `net.ipv4.conf.all.accept_source_route` | 0 | the host drops packets that choose their own route |
| `net.ipv6.conf.all.accept_source_route` | 0 or less | the same with IPv6; -1 drops those of mobile IPv6 too |

A setting that the kernel lacks, such as `kernel.yama.ptrace_scope` without
Yama, does not count; one that cannot be read makes the check `unknown`.

`listening` reads the sockets of TCP that wait for connections and those of UDP
that take datagrams from anyone, in `/proc/net/tcp`, `tcp6`, `udp` and `udp6`,
and finds the processes that hold each through their open files. Each line
tells the protocol, the address and the programs, with their packages: `the
kernel` for a socket of the kernel, as that of NFS, `replaced since it started`
for a program that an update replaced, `of no package and deleted since it
started` for one whose path no package has any more, as malware that deletes
its own file, or a service that still runs after its package was removed or an
update moved its program, as those of Erlang do with `beam.smp`, and `in a
container` for a process whose root is not that of the system, whose program the
packages of the system do not tell. A service that systemd sandboxes keeps the
root of the system and counts. A program run by an interpreter, such as a Python
script, is the interpreter's. Those of no package come first. As a user, the
processes of the others cannot be read: their sockets tell `no process found`,
and the check is `unknown`.

### The walk

`unowned-files`, `setuid-files`, `capabilities` and `world-writable` walk the local file
systems, and `--quick` leaves them out. The walk does not follow links, walks a
file system mounted twice, as by a bind mount, once, where it is mounted
closest to the root (`/usr` rather than the `/usr` of a chroot), and still
walks a local file system mounted only within the other mount. It leaves out:

* the virtual file systems of the kernel, such as `proc`, `sysfs` and
  `devtmpfs`, those of FUSE and those of the network, such as NFS and CIFS,
  but not a local file system mounted within one of them, as the `tmpfs` of
  `/dev/shm`, unless it lies in `/proc`, `/sys` or a directory left out;
* the storage of containers, `/var/lib/docker`, `/var/lib/containers`,
  `/var/lib/lxc`, `/var/lib/lxd`, `/var/lib/incus` and `/var/lib/machines`,
  and that of the rootless containers of each home,
  `.local/share/containers` and `.local/share/docker`: their files belong to
  the accounts of other systems;
* the snapshots of snapper, `/.snapshots`, each a copy of the whole system;
* the directories of `audit_exclude` in `glus.yml`:

```yaml
audit_exclude:
  - /srv/chroot
  - /var/lib/libvirt/images
```

A directory stands for the paths below it with the same problem, and a file for
those beside it in its directory, so that an archive unpacked with the IDs of
another system takes a line:

```text
  attention  unowned-files: 2 paths; give them an owner with chown, or delete them
               /home/joe: UID 1005 without an account, and 840 paths below it
               /srv/www/old/index.html: UID 501 without an account, and 12 more files beside it
```

`unowned-files` leaves out what the services with `DynamicUser=` keep in
`/var/lib/private`, `/var/cache/private` and `/var/log/private` under an ID of
those that systemd allots to them, from 61184 to 65519: no account has it, and
systemd gives the files to the next one when it starts the service.

`world-writable` reports what others can reach: a file that everyone can write
in a home that only its account enters is no one else's to write. It leaves out
links, sockets and devices, and the directories with the sticky bit, such as
`/tmp`, where each one deletes only what is its own.

`setuid-files` compares each setuid or setgid file with the package database: a
file that no package recorded, and one whose content differs from what its
package recorded, as `glus qcheck` compares them. Packages record no
permissions: a file of a package that someone made setuid since does not show.
It leaves out the files on a file system mounted `nosuid` or `noexec`, where
the bit does nothing, such as one that keeps copies of other systems, and its
summary tells how many: `18739 more on file systems mounted nosuid or noexec,
where the bit does nothing`. A file system mounted within one of them without
those options counts again.

`capabilities` reads the file capabilities, the `security.capability`
attribute that `setcap` writes, of the regular files that someone can run, and
compares them with the package database as `setuid-files` does. Each line tells
them as `getcap` does, such as `cap_net_admin,cap_net_raw=p`. A package gives
them in `pkg_postinst`, with `fcaps`, and records none: a file of a package
whose capabilities someone changed since does not show. The kernel ignores them
on a file system mounted `nosuid` or `noexec`, and those are only counted.

When a path, a home, the passwords or a setting of the kernel could not be read,
the check that needs it says so, and is `unknown` if it found nothing.

## Debian and Ubuntu

On Debian and Ubuntu, `glus audit` reads the packages of dpkg: `listening`
names the package of each program, as `dpkg -S` would, and `setuid-files` and
`capabilities` compare each file with the checksum of its package's `md5sums`.
`sensitive-files` also checks the files of `/etc/apt`, from which apt takes the
packages that root installs and the keys that it trusts them with.
`packaged-accounts` and `removed-accounts` are left out: they read the
`acct-user` and `acct-group` packages, which only Gentoo has.

## Output and exit status

The text names up to 20 items of each check, and writes one that holds control
characters, as the name of a file that a user created may, in bash's `$'…'`
form; `--json` gives them all, on one line, as `glus doctor --json` does. Spread
over lines, with one check:

```json
{
  "host": "host",
  "checks": [
    {
      "name": "superusers",
      "state": "attention",
      "summary": "1 problem",
      "hint": "only root may have UID 0",
      "items": ["toor has UID 0, as root"]
    }
  ],
  "attention": 1
}
```

The exit status is 0 when nothing needs attention, 1 when something does, 2 for
a usage error and 3 when nothing needs attention but a check could not be done.
