# glus security

`glus security` tells the Gentoo Linux Security Advisories, the GLSAs, that
affect the installed packages, as `glsa-check -t all` does, and what fixes each
package. It reads the advisories that the main repository ships in
`metadata/glsa`, so `glus sync` keeps them current, and changes nothing:

```sh
glus security         # the advisories that affect the system
glus security --json  # as one JSON object
```

```text
202209-09: dev-php/smarty-3.1.48: Smarty: Multiple vulnerabilities; upgrade to dev-php/smarty-5.8.5
202508-06: dev-php/composer-2.11.3: Composer: Multiple Vulnerabilities; no version is fixed
glus security: 2 of 3872 advisories affect the system
```

Run after an update, it tells what the update left pending.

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
| 3 | Incomplete: some advisories or ebuilds could not be read, even when some advisories affect the system. |
