# glus etc-update

`glus etc-update` merges the configuration updates that Portage sets aside, as
`etc-update` does, on a full-screen list. Below a path of `CONFIG_PROTECT`,
Portage does not install a new version of a file over it, because the file may
have been edited: it installs it next to it as `._cfg0000_NAME` and leaves it
there to be reviewed. Each update can be compared with the current file and
accepted whole, merged block by block, or discarded.

```sh
glus etc-update                  # review the updates of CONFIG_PROTECT
glus etc-update /etc/portage     # only those below /etc/portage
glus etc-update --preen          # merge what needs no review, and quit
glus etc-update --list           # list the updates, changing nothing
```

## What needs no review

Before the list appears, the updates that need no review replace their files,
as `etc-update` merges them on its own. Each one prints a line:

```text
merged /etc/ssh/sshd_config without review: only comments and blank lines change
```

* An update below `CONFIG_PROTECT_MASK`, which Portage would have written over
  the file anyway.
* A link to the same target as the current link.
* A file with the same mode, owner and group as the current file whose lines
  differ only in comments, blank lines and blanks at the end of lines. A
  comment is a line whose first character after blanks is `#`. A change of
  indentation, or of a comment at the end of a line, needs a review, and so
  does a change of mode or owner, or an access control list (`setfacl`) that
  the update does not have: a file whose permissions were changed by hand does
  not lose them without asking.

`--no-automerge` leaves them on the list, marked "needs no review", and
`--preen` merges them and quits without a terminal, as `etc-update --preen`.

## The list

```text
glus etc-update  3 updates  root /  merged 2 without review
changed /etc/ssh/sshd_config  +4 -1 in 2 blocks
new     /etc/conf.d/foo  new file: 12 lines
link    /etc/localtime  link to ../usr/share/zoneinfo/UTC → link to ../usr/share/zoneinfo/Europe/Madrid
```

Each line tells what the update is: `changed`, `new` for a file that does not
exist yet, `link` for a symbolic link on either side, or `binary`. It then tells
how many lines it adds and removes in how many blocks, a change of mode, owner
or group (`-rw-r--r-- root:root → -rw------- root:root`), and how many older
updates the newest supersedes.

| Key | Action |
| --- | --- |
| ↑ ↓ `k` `j`, PgUp PgDn, Home End `g` `G` | Move |
| Enter, → `l` | Review the update |
| `a` | Accept it: the update replaces the file |
| `d` | Discard it: the file stays as it is |
| `q`, Esc, Ctrl-C | Quit |

## A review

```text
/etc/ssh/sshd_config  ←  /etc/ssh/._cfg0000_sshd_config  block 1 of 2
current -rw------- root:root 2026-11-02 10:14   update -rw------- root:root 2026-12-04 09:30
    @@ -10,7 +10,8 @@
     #Port 22
[ ] -PermitRootLogin yes
[ ] +PermitRootLogin prohibit-password
     PasswordAuthentication no
```

The review shows the unified diff of the current file and the update, as
`diff -u` writes it. Each block of changed lines has a marker: `[ ]` keeps the
current lines, `[x]` takes those of the update; the marker of the current block
is highlighted. `m` writes the file with the taken blocks: this is how only
part of an update is accepted.

| Key | Action |
| --- | --- |
| ↑ ↓ `k` `j`, PgUp PgDn, Home End `g` `G` | Scroll; the current block follows the screen |
| `n` Tab, `p` Shift-Tab | Next or previous block |
| Space | Take or keep the current block |
| `m` | Write the file with the taken blocks |
| `a` | Accept the whole update |
| `d` | Discard the update |
| `q`, Esc, ← `h` | Back to the list |

Links, binary files and files that do not exist yet cannot be merged in part:
the review tells what each side is, and `a` or `d` decides.

## Safety

* Every change asks for a `y` first; any other key cancels it.
* Nothing is written when the file or the update changed since they were read,
  for example when the file was edited in another terminal: the screen says so,
  and a new run shows the new state.
* An accepted update is renamed over the file, so it keeps the mode, owner and
  group that Portage gave it. A merged file keeps those of the current file, as
  in `etc-update`, and the question says so when they differ, and its access
  control list.
* Writes go through a new file renamed over the old one, so no reader sees a
  file half written.
* Ctrl-C or a SIGTERM while the updates that need no review are merged leaves
  the others as they are.
* When the current file is a link and the update a regular file, the link
  stays and the file it points to gets the update, as in `etc-update`, also
  when that file is gone. A link to what is not a regular file, such as
  `/dev/null` to keep a file out, is left alone with its update: discard it, or
  change the link first.
* When a file has several updates, the newest counts and the older ones go with
  it once it is accepted, merged or discarded, as in `dispatch-conf`. Portage
  numbers its updates; of those of dpkg and ucf, it is the one with the latest
  modification time.

## What is searched

Without paths, `glus etc-update` searches `CONFIG_PROTECT` as Portage stacks
it: `/etc/profile.env`, which `env-update` writes from `/etc/env.d`,
`make.globals`, the profile and `make.conf`, where `-PATH` removes a path and
`-*` all of them. Unlike `etc-update`, it does not take `CONFIG_PROTECT` from the
environment. A protected path that is a directory is searched below it; one
that is a file, or does not exist, is searched for next to it. As `etc-update`,
it does not enter hidden directories, such as those of version control, and
skips editor backups of updates (`NAME~`, `NAME.bak`).

The paths given instead of `CONFIG_PROTECT` are absolute, of the system at
`--root`: a relative one is refused, as it would not be taken from the current
directory.

When the profile lies on an entry of `/etc/fstab` with `noauto` that is not
mounted, such as a `/usr/portage` shared over NFS that `glus update` mounts only
while it runs, `glus etc-update` stops with status 2 and names the mount point:
without the profile, it cannot tell `CONFIG_PROTECT`.

A directory that cannot be read is reported and makes the run incomplete; what
was found elsewhere is still listed.

## Debian and Ubuntu

On Debian and Ubuntu, `glus etc-update` merges the updates that dpkg and ucf
set aside below `/etc`, where Debian keeps every configuration file of a
package. When an upgrade brings a new version of a configuration file that was
edited, `glus update` keeps the edited one, as `--force-confold` tells dpkg, and
dpkg leaves the new version next to it:

* `NAME.dpkg-dist`, from dpkg, and `NAME.ucf-dist` or `NAME.ucf-new`, from ucf,
  which the scripts of some packages use for files that they generate, such as
  the `sshd_config` of openssh-server;
* `NAME.dpkg-new`, which dpkg unpacks and puts in place as it configures the
  package. While dpkg leaves a package unfinished, it is dpkg's own and is not
  listed; once dpkg is done, one that is left is an update that was never
  reviewed.

There is no `CONFIG_PROTECT_MASK`; the rest works as on Gentoo. dpkg records
the checksum of the version that the package shipped, not that of the file it
kept: once the update is accepted, the next upgrades of the file install
themselves, as for a file that was never edited. `NAME.dpkg-old` and `NAME.ucf-old`, the copies of a file that
an update replaced, are not updates: [`glus lostfiles`](lostfiles.md) reports
them with the hint `config_backup`.

## Options

| Option | Effect |
| --- | --- |
| `--root DIR` | Work on the system mounted at `DIR` instead of `/` |
| `-p`, `--preen` | Merge the updates that need no review and quit |
| `-l`, `--list` | List the updates and quit, changing nothing |
| `--no-automerge` | Show every update on the list, also those that need no review |

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | No updates left; with `--preen`, also when some need a review |
| 1 | Updates left |
| 2 | Usage, configuration or terminal error, such as a tree that is not mounted |
| 3 | Incomplete: a directory could not be read, an update could not be merged, or the run was stopped |
