# glus security

`glus security` tells the Gentoo Linux Security Advisories, the GLSAs, that
affect the installed packages, as `glsa-check -t all` does, and what fixes each
package. It reads the advisories that the main repository ships in
`metadata/glsa`, so `glus sync` keeps them current, and changes nothing
unless `e` on its full-screen list asks for the upgrades:

```sh
glus security                   # on a terminal, the advisories on a full-screen list
glus security --no-interactive  # the advisories that affect the system, written
glus security -t                # with how long building each upgrade takes
glus security --json            # as one JSON object
```

```text
202209-09: dev-php/smarty-3.1.48: Smarty: Multiple vulnerabilities; upgrade to dev-php/smarty-5.8.5
202508-06: dev-php/composer-2.11.3: Composer: Multiple Vulnerabilities; no version is fixed
glus security: 2 of 3872 advisories affect the system
```

Run after an update, it tells what the update left pending. Debian and Ubuntu
have [their own source](#debian-and-ubuntu).

## The full-screen list

On Gentoo, when standard output is a terminal, glus shows the affected
packages on a full-screen list rather than writing them, one advisory and
package to a row, with whether `e` upgrades it:

```text
glus security  2 of 3872 advisories affect the system  1 package to upgrade  root /
upgrade   202209-09  dev-php/smarty-3.1.48  Smarty: Multiple vulnerabilities; upgrade to dev-php/smarty-5.8.5
no fix    202508-06  dev-php/composer-2.11.3  Composer: Multiple Vulnerabilities; no version is fixed
```

Enter tells the advisory: its synopsis, the package and its slot, what fixes
it and the command that upgrades it, the day it was announced, and the links of
the advisory and its bugs. A package without a fixed version that emerge may
install stays whatever the keys.

| Key | On the list | On the advisory |
| --- | --- | --- |
| ↑ ↓ PgUp PgDn Home End, j k g G | move | scroll |
| Enter, → | tell the advisory | |
| n, p | | show the next or the previous one |
| Space, x | leave the package out of the upgrade, under each of its advisories, or take it back | the same |
| t | show or hide [how long each upgrade takes to build](ebuild-diff.md#build-times) | |
| e | upgrade the packages not left out, at once | the same |
| q, Esc | quit | go back to the list |
| Ctrl-C | quit | quit |

`e` closes the list and runs emerge at once, as PATH finds it, for the best
version of each slot from the one that fixes it, going on with the others when
one fails:

```sh
emerge --ask=n --oneshot --update --keep-going -- '>=dev-php/smarty-5.8.5:0'
```

It upgrades the running system alone: with another `--root`, the list says so.
Through a pipe, from cron or from a script, and with `--no-interactive` or
`--json`, glus writes the advisories, as above; when none affects the system it
shows no list either. Debian and Ubuntu have no list.

## What it tells

An installed package version is affected when one of the `vulnerable` ranges
of an advisory holds it and none of the `unaffected` ranges does, on the
architecture of the profile. The ranges are those of `glsa-check`: `lt`, `le`,
`eq`, `gt` and `ge` compare versions, with globs such as `7.4*` and with an
optional slot, and `rlt`, `rle`, `rgt` and `rge` compare the revisions of one
version alone.

Each affected package is a line, with the remedy:

* `upgrade to` names the lowest version of its slot, newer than the installed
  one, that the advisory names unaffected and that `emerge` may install: not
  masked, with its keywords and licenses accepted. It is the version that
  `glsa-check -f` would install, as `emerge --oneshot` of that version does;
* `no fixed version of its slot that emerge may install` tells that the fixed
  versions are masked, not keyworded, or in another slot: the configuration has
  to accept one, or the package has to move to another slot;
* `no version is fixed` tells that the advisory names no unaffected version:
  the package is to be removed, or replaced.

The advisories that `glsa-check --inject` marked as applied, in
`/var/lib/portage/glsa_injected`, are left out, and named after the summary.

## Against glsa-check

The advisories and the versions that both tell are the same: on a system with
the 3872 advisories of the tree, every range of every advisory matches the same
ebuilds in both, and for each of the 310 ebuilds that the advisories affect
both propose the same upgrade. `glus security` takes 0.2 seconds where
`glsa-check -t all` takes 2. Otherwise:

* `glsa-check -t` also lists the advisories marked as applied;
* `glsa-check` skips an advisory it cannot read unless `--verbose` is given;
  `glus security` tells it, and exits with status 3;
* `glsa-check -t` exits with status 6 when advisories affect the system;
  `glus security` with status 1;
* `glus security` neither applies nor marks the advisories: `glsa-check -f` and
  `--inject` do.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Check the system mounted at `DIR` instead of `/`. |
| `--json` | Write one JSON object. |
| `--no-interactive` | Write the affected packages rather than show them on the full-screen list. |
| `-t`, `--time` | Tell [how long each upgrade takes to build](ebuild-diff.md#build-times) (Gentoo only; not with `--json`). |

With `-t`, the full-screen list opens with the build times column shown, as
pressing `t` does.

With `--json`, `advisories` holds each advisory that affects the system, with
its `id`, `title` and `packages`; each package has its `package`, `slot`,
`repository`, the `upgrade` that fixes it, if any, and `unfixed` when the
advisory fixes no version. `applied` names the advisories marked as applied,
`checked` counts the advisories read and `problems` tells the advisories and
the ebuilds that could not be read:

```json
{"advisories": [{"id": "202209-09", "title": "Smarty: Multiple vulnerabilities", "packages": [
  {"package": "dev-php/smarty-3.1.48", "slot": "0", "repository": "gentoo",
   "upgrade": "dev-php/smarty-5.8.5", "unfixed": false}
]}], "applied": [], "problems": [], "checked": 3872}
```

When a repository or the profile lies on an entry of `/etc/fstab` with `noauto`
that is not mounted, such as a `/usr/portage` shared over NFS that
`glus update` mounts only while it runs, `glus security` stops with status 2
and names the mount point: below it lies an empty directory or an old copy, not
the tree. Entries without `noauto` are mounted when the system boots, and are
not checked.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | No advisory affects the system. |
| 1 | Some advisories affect the system. |
| 2 | Usage or configuration errors, such as a system without a main repository or a tree that is not mounted. |
| 3 | Incomplete: the database, `glsa_injected`, some advisories or ebuilds (or stale cache) could not be read. |

After `e` on the full-screen list, the status is that of emerge, or 3 when
emerge succeeded but some advisories or ebuilds could not be read.

## Debian and Ubuntu

Debian and Ubuntu publish their security fixes in archives of their own, such
as `trixie-security` and `noble-security`. On them, `glus security` tells the
installed packages that one of those archives offers an upgrade of, as
`apt-get -s dist-upgrade` tells them from the package lists that `glus sync`
last updated: it needs no network, takes no lock and changes nothing. It names
no advisory, DSA or USN, which the package lists do not hold.

```text
openssl: 3.0.13-0ubuntu3.4: upgrade to 3.0.13-0ubuntu3.5 of Ubuntu:24.04/noble-security
nano: 7.2-2build1: upgrade to 7.2-2ubuntu0.1 of Ubuntu:24.04/noble-security; held at its version, which glus update keeps
glus security: 2 of 4 upgradable packages have security upgrades
glus security: the archives of Proxmox tell no security upgrades: glus update installs theirs with the rest
```

The packages held with `apt-mark hold`, which `glus update` leaves at their
versions, are told too, and so are the upgrades that Ubuntu phases in. A
package that the upgrade would install anew, such as the kernel of a new ABI,
comes with the upgrade of another package, which is told. The archives of
others than Debian and Ubuntu, such as those of Proxmox VE, have no security
archive: their upgrades are not told, and the summary names them.

`--json` writes one JSON object with `packages` (each holding `package`,
`installed`, `upgrade`, `archive` and `held`), `others` (the origins of other
archives that offer upgrades) and `upgradable`:

```json
{"packages": [
  {"package": "openssl", "installed": "3.0.13-0ubuntu3.4", "upgrade": "3.0.13-0ubuntu3.5",
   "archive": "Ubuntu:24.04/noble-security", "held": false}
], "others": ["Proxmox"], "upgradable": 4}
```

`--root` is only for Gentoo:
apt-get tells the upgrades of the running system. Exit status 3 tells that
apt-get failed, with its error.
