# glus cron2systemd

`glus cron2systemd` converts the jobs of cron to timers of systemd. It first
tells every timer it would write and what is in the way, and with anything in
the way it changes nothing. [`glus systemd2cron`](systemd2cron.md) goes the other
way.

```sh
glus cron2systemd --dry-run                     # show the timers and change nothing
glus cron2systemd                               # write them, start them and stop the cron
glus cron2systemd --cron fcron                  # the tables of a cron that does not start
glus cron2systemd --skip /etc/crontab:12        # omit this line from the conversion
```

It serves Gentoo, Debian and Ubuntu.

## Which cron

The crons differ in where their tables are and in how they read them, so glus
first finds the one that starts with the system: in the runlevels of OpenRC, or
in the enabled units when systemd runs. With several, or with none that starts,
it asks for `--cron`.

* `fcron`: the tables of `fcrontab`, and, when `check_system_crontabs` makes its
  `systab` from those of the system, `/etc/crontab`, `/etc/cron.d` and
  `/etc/fcron/fcrontab`. It takes the options of the lines `&`, `!` and `@`, asks
  for both the day of the month and that of the week unless `dayor` is set, counts
  the days from 0, lets the hours go past midnight, as `22-3`, and uses the shell
  of `fcron.conf`. A variable holds for the whole table, wherever its line is.
* `cronie`: `/etc/crontab`, `/etc/cron.d` and the tables of `crontab`. Any of the
  two days is enough, a `%` begins the input of the command, `-n` mails only the
  failures, and `RANDOM_DELAY` and `CRON_TZ` change the times.
* `cron`, that of Debian: the same tables, but for the names of `/etc/cron.d` that
  it ignores. It reads the days and the `%` as cronie does.
* `dcron`: `/etc/cron.d`, without a column for the user, and the tables of
  `crontab`. It takes `ID=`, runs `@daily` and the like as soon as it can when
  their time has passed, and counts the days from 0.

`systemd-cron` makes timers of the tables by itself. When it is enabled, the jobs
that it reads as the cron does stay with it, and glus converts the others: those
of `fcrontab`, the lines with options of fcron, those that it cannot run, as one of
`/etc/crontab` without a user, and those of a file of `/etc/cron.d` called as a
timer, which it leaves out. When only `systemd-cron` starts, there is nothing to
convert, and glus tells which other crons are installed.

### Check a shared schedule

Suppose `systemd-cron` is enabled and the only line of `/etc/crontab` is
`0 4 1 * 1 root /opt/report`. Cronie runs the job at 04:00 every Monday and
on the first of every month. For `systemd-cron`, the first must fall on a
Monday. Even though the user and command match, glus stops the conversion.
A different time zone or random delay also stops it.

```sh
glus cron2systemd --cron cronie --dry-run
```

The preview exits with 1 and includes these lines.

```text
In the way: Jobs that systemd-cron also runs, in another way: change them, or leave them to it with --skip:
  /etc/crontab:1
```

The two `OnCalendar=` entries in the plan show the dates cronie would use.
If you want only the dates that `systemd-cron` selects, preview the
conversion with that line left out.

```sh
glus cron2systemd --cron cronie --dry-run --skip /etc/crontab:1
```

With no other jobs, this prints `Nothing to convert` and exits with 0.
The line stays in the table and `systemd-cron` can still run it.

## What it does

1. Writes a service and a timer for each job in `/etc/systemd/system`. Those of a
   file of `/etc/cron.d` take its name, and the others that of the program that
   they run. If a name is taken, glus tries `-2`, `-3` and so on. It also
   leaves dangling links and unrelated `.service.env` files in place.
2. Enables the timers.
3. When systemd runs the system, starts the timers and stops the cron. A job at
   the start of the system waits for the next one. Under OpenRC, the timers wait
   until systemd starts the system, and the cron goes on until then.
4. Disables the cron in systemd, and `glus rc2systemd` does not enable it again.
   Its runlevel in OpenRC stays, so that the system can go back.

The tables stay as they are. systemd does not read them: when one changes, run
`glus cron2systemd --cron NAME` again. It writes its timers again, and names those
whose job is no longer in a table. Remove the first line of a unit,
`# Written by glus cron2systemd`, to keep your own changes.

The service runs the command as cron does: with the shell of the table, as the
user of the job, in the directory of that user, with the variables of the table,
and leaving alone what the command leaves in the background. The timer gets the
times of the line, and also:

| In the table | In the timer or its service |
| --- | --- |
| `@reboot` | `OnBootSec=1min` |
| `@ 30` and `@first(5) 2h` of fcron | `OnActiveSec=` and `OnUnitActiveSec=` |
| `bootrun` of fcron; `@daily` and the like in dcron | `Persistent=true` |
| `jitter` of fcron, `RANDOM_DELAY` of cronie | `RandomizedDelaySec=` |
| `timezone` of fcron, `CRON_TZ` of cronie | The zone at the end of `OnCalendar=` |
| Either day, of the month or of the week | Two `OnCalendar=` |
| `nice` of fcron | `Nice=` |

### Mail

cron mails what a job writes, and systemd keeps it in the journal. With
`sys-process/systemd-cron` installed, glus has its `cron-mail@.service` mail the
output as cron did: always, only after a failure, or never. It takes the
address from `MAILTO`. Without it, a note names the jobs whose output is no longer
mailed; `journalctl -u NAME.service` shows it.

### Secrets

systemd shows the units, with their command and their variables, to every user.
When not everyone may read a table, a command with something else than programs,
paths and options without a value, or a variable that glus does not know, may be a
secret. It then goes to `NAME.service.env`, with the mode and the owner of the
table, and the plan only shows the program. If the table sets `CRON_COMMAND`,
glus adds underscores to its own variable until it finds a free name.

Glus reuses a regular `NAME.service.env` file only when the service it wrote
refers to that file. For example, suppose the first line of the fcron table
`/var/spool/fcron/root.orig` is `10 2 * * * /opt/backup.sh`. With an unrelated
`/etc/systemd/system/backup.service.env` and the next name free,
`glus cron2systemd --dry-run` shows this timer.

```text
backup-2.timer, for /var/spool/fcron/root.orig:1: OnCalendar=*-*-* 02:10:00, as root: /opt/backup.sh
```

## What is in the way

Any of these keeps the conversion from starting, and `--pretend` exits with 1:

* a line that glus cannot follow, as one that cron ignores because it is wrong, or
  one that no timer does the same as: `%daily` of fcron, which runs once in a
  period, `runfreq`, `runonce` without `runatreboot`, `AFTER=` of dcron, or a
  random time as `0~30` of cronie. Correct it, or leave it out with `--skip` and
  write its timer;
* a table that the cron ignores: for its mode, told as its line 1, or, with the cron
  of Debian, for a single wrong line;
* a table or a line of a user who is not in `/etc/passwd`: the cron ignores those of
  an account that is gone. glus does not know the users of the network, as those of
  LDAP: leave their lines out with `--skip` and write their timers;
* a job with an input, after a `%`, in a table that not everyone may read: systemd
  would show it;
* a time zone that is not in `/usr/share/zoneinfo`, or characters that are not in
  UTF-8: systemd would not load the units;
* beside `systemd-cron`, a line that it runs too but reads in another way, as one of
  `/etc/crontab` with a `%` that fcron gives to the command: the job would run twice.
  Change it, or leave it to `systemd-cron` with `--skip`;
* jobs that the cron runs now, under systemd. Wait for them.

## What it leaves to you

The plan ends with notes, which do not stop the conversion:

* options of fcron that a timer does not have, as `lavg` or `serial`;
* jobs that count the time that the system is on for a day or more, which each
  start of the system begins again;
* lines that run the scripts of `/etc/cron.hourly` and the like in a table of
  `systemd-cron`, which runs them by itself: they would run twice;
* timers of an earlier run whose job is no longer in a table. Remove them.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend`, `--dry-run` | Show the plan and any blockers without changing anything. |
| `--cron NAME` | Convert the tables of `fcron`, `cronie`, `cron` or `dcron`, and not those of the cron that starts. |
| `--skip FILE:LINE` | Omit this line from the conversion. It can still run under `systemd-cron` or an existing timer. |

`--skip` can be repeated.

Exit status: 0 done, or nothing is in the way with `--pretend`; 1 something is
in the way, or could not be changed; 2 usage errors; 3 incomplete: the system
could not be read.
