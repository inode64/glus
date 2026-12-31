# glus webapps

`glus webapps` brings the web applications of a system up to date after their
packages update. Portage installs each version of a web application in
`/usr/share/webapps`, but the copies that `webapp-config` made of it, in the
document roots, stay at the version they had until someone upgrades them; and
some packages need `emerge --config` again after each update, to migrate their
database, or another command, such as `mariadb-upgrade` for MariaDB. `glus
webapps` does both, as a definition per package tells:

```sh
glus webapps --pretend            # or -p: what it would run, and the copies that wait
glus webapps                      # upgrade and configure what needs it
glus webapps nextcloud            # only Nextcloud
glus webapps --check              # list the definitions and their files
```

It touches only the packages that have a definition: the copies of other
applications that could be upgraded are only listed, as `manual`.

`glus update` and `glus maintain` run it after the updates, and before the
cleanup that would remove the versions that an upgrade goes through; with
`--pretend`, they run `glus webapps --pretend`. They also run it when an
update fails, as `glus webapps --no-healthchecks`, so that the packages merged
before the failure are configured and the ping stays that of the update. The
check of the systemd version still runs after a failure; the other steps after
it are skipped. When it needs attention, the
step fails without stopping the run, which goes on with the rebuilds and fails
at its end. `webapps: false` in `/etc/portage/glus.yml`, or `--no-webapps`,
leaves it out.

## Copies of webapp-config

For each copy that `webapp-config` recorded in `/var/db/webapps`, it reads the
`.webapp` file of the copy for the host (`-h`), the directory (`-d`) and the
owner of the configuration files (`-u`, `-g`) with which it was installed, and
takes the newest version of the application in `/usr/share/webapps`. It then
runs, in this order:

1. the `before` commands of the definition, in the directory of the copy;
2. `webapp-config -U APP VERSION -h HOST -d DIR -u USER -g GROUP`;
3. the `after` commands, in the directory of the copy.

The first command that fails stops the upgrade of that copy, and the run goes on
with the others. `webapp-config` records the new version as soon as it replaced
the files, so `/var/lib/glus/webapps-unfinished` keeps the upgrade until its
`after` commands succeed: the next run runs them again, with the same
`WEBAPP_FROM` and `WEBAPP_TO`, before any other step.

### Previewing an upgrade across major versions

With `step: major`, glus first applies the newest maintenance release of the
current major version, then the newest release of each following major in
order. For example, suppose a copy is at 31.0.9 and Portage has installed
32.0.6, 33.0.5 and 35.0.1 in `/usr/share/webapps/nextcloud`. Preview the
upgrade without running any commands.

```sh
glus webapps --pretend nextcloud
```

The summary starts with the two steps glus can take.

```text
would be upgraded: nextcloud in /var/www/cloud/htdocs: 31.0.9 → 32.0.6
would be upgraded: nextcloud in /var/www/cloud/htdocs: 32.0.6 → 33.0.5
```

The next line says `held` and suggests `emerge --oneshot '=www-apps/nextcloud-34*'`.
Portage keeps each version in its own slot. Install the missing 34.x release
and repeat the preview before upgrading. If glus cannot determine the next
major version, it holds the upgrade without suggesting a command. Check
the version recorded for the copy and the available version directories.

### Checking a copy before pruning its record

A record is `stale` if its directory or `.webapp` is missing or the file
identifies another application or version. Check that the directory is
mounted and the record is obsolete before using `webapp-config --prune-database`.

An unreadable copy or an incomplete identity in `.webapp` is reported as
`failed`. For example, `glus webapps --pretend roundcube` can report this
when the file ends partway through the version.

```text
failed: roundcube 1.6.14 in /var/www/mail/htdocs: .webapp has an incomplete WEB_PN or WEB_PVR
```

Check the name (`WEB_PN`) and version (`WEB_PVR`) against the installed copy
and restore the missing information before retrying. Glus leaves this copy
alone and continues checking the others.

### Merging protected configuration files

After an upgrade, the new versions of the configuration files that
`webapp-config` set aside beside the ones that the copy changed, as
`._cfg0000_name`, are listed with the command that merges them,
`glus etc-update DIR`.

## emerge --config

A definition with `config: true` runs
`emerge --ask=n --config =CATEGORY/NAME-VERSION` when the installed version is
not the one for which it last ran, which `/var/lib/glus/webapps/CATEGORY/NAME`
records. emerge gets no terminal, where it refuses the `--ask` that
`EMERGE_DEFAULT_OPTS` may hold. A package that never ran it under
`glus webapps` runs it once. It runs only where the application is in use:
where the path of `if_exists` exists, and where one of `services` is enabled,
when the definition names them. The `before` and `after` commands run around it,
in `/`.

The `commands` of a definition run in the same way, after `emerge --config` when
`config` is true, or alone: as root, in `/`, once after each update of the
package, where it is in use. Those that fail run again in the next run. The
definition of MariaDB runs `mariadb-upgrade` where the server runs, as its
socket tells: it brings the system tables up to a new major or minor version,
does nothing after the other updates, and fails until the server that the
update installed runs. That of PM2 runs the `update` command of each service
of OpenRC that runs a daemon of PM2 for a user, `pm2.USER`, which starts the
new daemon with the processes of the old one. That of Bareos runs
`update_bareos_tables` where the director is enabled, with the director
stopped: the director does not start while the tables of its catalog are of an
older version. That of RabbitMQ enables the stable feature flags of the node
that runs, which the next minor or major version needs to start. That of
SpamAssassin runs `sa-update` with spamd stopped: the package installs no
rules, and spamd does not start until they are there for its version. That of
Open vSwitch converts the database of ovsdb-server online, while it runs, when
the schema of the installed version differs.

With `watch`, `emerge --config` and the `commands` also run again when one of
the packages that it names merged since they last ran, as the `COUNTER` of
Portage tells, which the same file records. Redmine watches its gems,
`dev-ruby/*`: Bundler holds their versions in `Gemfile.lock`, and Redmine does
not start once an update removes one of those versions, until `emerge --config`
writes the file again.

## Definitions

glus ships a definition for each application that it knows, in
[`webapps/defaults`](../webapps/defaults), as `CATEGORY/NAME.yml`; the name of
the package is the name of the application in `webapp-config`. A system adds
its own in `/etc/portage/webapps.d`, laid out the same way:
`/etc/portage/webapps.d/mail-client/roundcube.yml` adds to the shipped
definition of `mail-client/roundcube`, and a file for another package defines
it. Its lists follow the shipped ones, and the values that it sets replace the
shipped ones. `--config-dir` reads another directory instead.

```yaml
# www-apps/nextcloud.yml
step: major
run_as_owner_of: config/config.php
before:
  - php occ maintenance:mode --on
after:
  - php occ upgrade || [ $? -eq 2 ]
  - php occ maintenance:mode --off
```

* `step`: `major` to upgrade one major version at a time; `any`, the default,
  to go to the newest version at once.
* `run_as_owner_of`: a file of the copy, relative to its directory, whose owner
  runs `before` and `after`, with its groups and home. A link that an account
  other than root made to a file that is not its own fails the upgrade before
  any command runs, and so does a file of root in a directory of another
  account, which may have put it there: give the file to the account that runs
  the application, or the directory to root.
* `before`, `after`: shell commands, one per item, run with `/bin/sh -c`.
* `config`: `true` to run `emerge --config` after each update of the package.
* `commands`: shell commands, one per item, run as root in `/` after each update
  of the package, after `emerge --config` when `config` is true.
* `watch`: other packages, as `category/name` with the wildcards of a file name
  such as `dev-ruby/*`, whose merges also run `emerge --config` and `commands`
  again.
* `if_exists`: an absolute path that must exist for `emerge --config` and
  `commands` to run.
* `path`: a directory searched first for the programs of the commands, such as
  `/usr/lib64/php8.4/bin` on a system where the `php` that `eselect php`
  chose is a version that the application does not run on.
* `services`: services stopped while the application is brought up to date,
  those that run, and started again after it, even when the run is interrupted.
  When the command that stops one fails, the application is not brought up to
  date, and the service starts again if it no longer runs.

The commands of a copy get `WEBAPP_NAME`, the application; `WEBAPP_DIR`, the
directory of the copy; `WEBAPP_HOST`, its host; and `WEBAPP_FROM` and
`WEBAPP_TO`, the version before and after. `emerge --config` and `commands`
get `WEBAPP_NAME`, an empty `WEBAPP_DIR`, `WEBAPP_FROM` and `WEBAPP_TO`, and
no `WEBAPP_HOST`. A file with only comments is a
valid definition: `webapp-config -U` is all that its application needs. The
file is YAML, read as `glus.yml` is; a key or value that it does not take
stops the run with exit status 2 before anything runs.

The services are those of OpenRC (`rc-service`), or of systemd (`systemctl`)
where systemd booted the system.

## Output and exit status

Each copy or package that needs something is a block that starts with `>>>`,
followed by the commands, each after `$`, and their output. The summary at the
end lists what was upgraded, configured, failed, waits (`held`), has no
definition (`manual`), is `stale`, or has configuration files to `merge`.

* **0** means nothing needs attention. A `stale` record alone returns 0.
* **1** means a copy or package needs attention. This includes a failed
  command, an unreadable copy, a held upgrade and a missing definition for
  an available upgrade.
* **2** indicates invalid arguments, configuration or definitions.
* **3** means the run was interrupted, glus could not read the webapp-config
  database or it could not write the output.

An interrupt stops glus between commands. It restarts the services it stopped.

## Healthchecks

With the `webapps` key of the `healthchecks` section of `/etc/portage/glus.yml`
(see [Healthchecks](../README.md#healthchecks)), or `--healthchecks URL`, the
run pings that check when it starts, and when it ends with its exit status and
the summary as the body of the ping. A run that pretends, or that is limited to
some applications, pings nothing; `--no-healthchecks` turns the pings off for
one run. A ping that fails is warned about and does not change the exit status.
A `glus.yml` that is not valid stops the run with exit status 2, as it stops
`glus update`.
