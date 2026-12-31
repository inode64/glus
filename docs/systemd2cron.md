# glus systemd2cron

`glus systemd2cron` converts timers of systemd to jobs of cron. It first tells
every table it would write and what is in the way, and with anything in the way
it changes nothing. [`glus cron2systemd`](cron2systemd.md) goes the other way.

```sh
glus systemd2cron --dry-run                     # show the jobs and change nothing
glus systemd2cron                               # the enabled timers of /etc/systemd/system
glus systemd2cron logrotate man-db              # only these timers, of packages too
glus systemd2cron --cron cronie                 # for a cron that does not start yet
glus systemd2cron --skip backup                 # leave a timer to systemd
```

It serves Gentoo, Debian and Ubuntu.

## Which cron

Each cron takes other options and reads the same line in another way, so glus
first finds the one that will run the jobs: the one that starts with the system,
in the runlevels of OpenRC or in the enabled units, or else the only one that is
installed. With several, it asks for `--cron`. A daemon goes before
`systemd-cron`, which needs that systemd runs the system.

| In the timer or its service | fcron | cronie | cron, of Debian | dcron | systemd-cron |
| --- | --- | --- | --- | --- | --- |
| Days of the month and of the week | Yes | Test | Test | Test | Yes |
| Either of the two days | `dayor` | Yes | Yes | No | No |
| `Persistent=` | `bootrun` | No | No | No | `PERSISTENT` |
| `RandomizedDelaySec=` | `jitter` | `RANDOM_DELAY` | `sleep` | `sleep` | `RANDOM_DELAY` |
| A time zone in `OnCalendar=` | `timezone` | `CRON_TZ` | No | No | `CRON_TZ` |
| `OnBootSec=` alone | `@runatreboot,runonce` | `@reboot` | `@reboot` | `@reboot` | `@reboot` |
| `OnUnitActiveSec=` | `@rebootreset,first(5) 120` | Clock | Clock | Clock | Clock |
| `Nice=` | `nice` | `renice` | `renice` | `renice` | `renice` |
| `User=` | Column | Column | Column | `su` | Column |
| `Environment=` | `export` | Table | Table | `export` | Table |
| Mail only after a failure | `erroronlymail` | `-n` | No | No | `CRON_MAIL_SUCCESS` |

*Test* is a look at the date in front of the command, since that cron takes any of
the two days. *Clock* is a time such as `0 */2 * * *`, for what divides an hour, a
day or a week. With *No*, the timer is in the way when the job would run at other
times, and a note tells the rest. `RANDOM_DELAY` takes whole minutes and `jitter`
up to 255 seconds; the command sleeps for any other wait.

fcron makes a single table of those of the system, where the variables and the
options of a file reach the next ones. So the lines for it begin with `reset`, and
their command sets its own variables.

## What it does

1. Writes a table in `/etc/cron.d` for each timer with schedules missing from
   cron. The file takes the timer name without `.timer`. Each run of characters
   outside ASCII letters, digits, `_` and `-` becomes a single `-`. For
   `systemd-cron`, glus appends `-cron` so the timer itself cannot hide the table.
   The command runs as the service does: as its user, in its directory, with its
   variables and the `PATH` that systemd gives, and with its commands in order,
   each after the one before it ends well. A file of `EnvironmentFile=` is read
   when the job runs, so it can change.
2. Has the cron start with the system.
3. When systemd runs the system, starts the cron and stops the timers.
4. Disables the timers. Their units stay, so `systemctl enable` brings them back.

Without names, the timers of packages stay with systemd, and a note names those
that are enabled. Under OpenRC, look there for the ones that no longer run.

### Check a timer against existing jobs

glus checks each schedule separately. It looks for the same user, command or
shell script, schedule and random delay. Two copies of one line cover the same
time. A calendar time such as `02:10:30` needs a 30-second wait in the command.
That wait applies only to the calendar, even if the timer also runs at boot.

Suppose `backup.timer` runs `/opt/backup.sh` as root at 02:10 and 06:35 every
day and `/etc/crontab` already contains `10 2 * * * root /opt/backup.sh`.
Preview the conversion with cronie installed.

```sh
glus systemd2cron --dry-run --cron cronie backup
```

Under `Tables to write in /etc/cron.d`, only the missing time appears.

```text
  backup, for backup.timer: 35 6 * * *, as root: /opt/backup.sh
```

If both schedules are already in cron, glus lists the timer as covered and
disables it on conversion without writing a table. A service setting such as
`DynamicUser=yes` still blocks conversion. The shell only needs access to an
`EnvironmentFile=` when a new line must read it.

When looking for matches, glus ignores its own tables for all timers in the
conversion. Any of those tables may change during the same run. To keep your
edits, remove the entire first line, for example
`# Written by glus systemd2cron from backup.timer`. glus then treats the
file as yours and refuses to overwrite it.

### Mail

systemd keeps the output of a job in the journal, and cron mails it. glus asks the
cron to mail only that of the jobs that fail, or all of it when the service has
the `OnSuccess=` of `systemd-cron`. Nothing is mailed with an empty `MAILTO`. The
cron of Debian and dcron always mail the output, and a note names the jobs.

## What is in the way

Any of these keeps the conversion from starting, and `--pretend` exits with 1:

* times that the cron cannot tell: a year, the days from the end of the month,
  several times in a minute, or what the table above has as *No*;
* a time zone that is not in `/usr/share/zoneinfo`, which cron takes for UTC;
* what the cron would read in another way: a variable of several lines, a line of
  more than 990 bytes in fcron, dcron or the cron of Debian, a backslash before a
  `%` in cronie, several blanks together in `systemd-cron`, or an `@daily` in fcron;
* a service that would not be the same without systemd, as with `DynamicUser=`,
  `LoadCredential=`, `StateDirectory=`, `ExecStopPost=`, an input, or a condition
  other than `ConditionPathExists=`, or one with a `|`;
* a group that is not the one of the user, and files that the user of the job may
  not read or write, since systemd opens them as root;
* a new job that would have to read an `EnvironmentFile=` that a shell reads
  in another way, or a pattern of several;
* a table of `/etc/cron.d` with the name of the timer that glus did not write;
* a timer that a package starts with a link in `/usr/lib/systemd/system`, as those
  of `timers.target.wants`: link the same name to `/dev/null` in `/etc/systemd/system`;
* fcron without `systab`, the table of those of the system:
  `check_system_crontabs` makes it.

Change the timer, or leave it to systemd with `--skip`.

## What it leaves to you

The plan ends with notes, which do not stop the conversion:

* settings that cron does not have, and are lost, as the protections of the
  service, its limits or `Requires=`;
* timers with `Persistent=true` that the cron does not run later when the system
  was off;
* jobs that cronie and the cron of Debian start again at their time while the last
  run goes on, and systemd does not: use `flock` when that is not safe;
* other jobs in the tables of a cron that did not start: it runs them from now
  on. Look for those that a timer of a package runs too, as the scripts of
  `/etc/cron.daily`.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend`, `--dry-run` | Show the plan and any blockers without changing anything. |
| `--cron NAME` | Write the tables for `fcron`, `cronie`, `cron`, `dcron` or `systemd-cron`. |
| `--skip TIMER` | Leave a timer to systemd. |

The `.timer` suffix is optional. glus converts a timer once even if you name it
several times or use an alias. You can repeat `--skip`. It takes precedence
over an explicit selection and covers aliases of the same unit. For example,
if `nightly.timer` links to `backup.timer`, this preview ends with
`Nothing to convert` and leaves the timer enabled.

```sh
glus systemd2cron --dry-run --skip nightly backup
```

Exit status: 0 done, or nothing is in the way with `--pretend`; 1 something is
in the way, or could not be changed; 2 usage errors; 3 incomplete: the system
could not be read.
