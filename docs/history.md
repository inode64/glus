# glus history

`glus history` reads the `emerge.log` that Portage keeps, as `genlop` and
`qlop` do. It writes one line per completed merge or removal: start date,
position in the emerge batch, elapsed seconds, package and version change.
It needs no other package:

```sh
glus history --last                # what the last emerge run did
glus history --limit 20 --reverse  # the 20 most recently completed operations
glus history --limit 20 --reverse gcc # the last 20 operations for gcc
glus history --since 3d            # what the last three days did
glus history -t --date "3 days ago" # with readable times, and the build time in all
glus history --date 2026-12-01 --date 2026-12-09
glus history -c                    # current builds; also accepts -ct and -tc
glus history gcc dev-lang/rust     # every merge and unmerge of these packages
glus history --average gcc         # how long gcc takes to build
glus history --json --since 2026-12-01
glus history --running             # what emerge merges now, and how long is left
glus history --predict gcc =dev-lang/rust-1.99.1
emerge --pretend --update --deep @world | glus history --predict -
```

The same history filters and modes are available through the
[MCP history tool](mcp.md#history), with shared CLI validation. MCP uses
`packages` for space-separated atoms and `date_end` for the second `--date`.

```text
Wed Dec  9 09:43:04 2026 (2/10) 356 dev-util/electron-bin 45.6.1 -> 45.6.1
Wed Dec  9 09:49:00 2026 (3/10) 4 dev-python/scikit-build-core 1.1.1 -> 1.1.2
Wed Dec  9 10:00:00 2026 (-/-) 2 app-misc/example 1.0-r1 -> delete
```

The date is the local start time. `(2/10)` is Portage's package position in
that emerge batch, including when packages build in parallel or a filter hides
other entries; it is not a count of the displayed lines. `(-/-)` means the log
gives no batch position, as for removals. Seconds cover the whole operation,
from its start to completion, including fetching and installation; a binary
package therefore shows its installation time.

The previous version comes from successful autoclean removals during the merge,
so a reinstall can show the same version on both sides. Revisions such as `-r1`
are preserved. Multiple replaced versions are comma-separated. `-` means no
replacement was recorded, or that merges of the same package that copied their
files at once make it ambiguous. The last merge of a package is not enough to
infer the old version: it may belong to another slot. A removal ends in `version
-> delete`.

A package without a category, such as `gcc`,
matches that name in every category. `emerge.log` names each package by its
version alone, so a slot or a repository, as `gcc:14` or `gcc::gentoo`, is a
usage error.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Read the log of the system mounted at `DIR` instead of `/`. |
| `--log FILE` | Read `FILE`, an absolute path at `--root` such as a rotated log, not `EMERGE_LOG_DIR/emerge.log`. |
| `--since WHEN` | Only what began at `WHEN` or later. |
| `--until WHEN` | Only what began before `WHEN`. |
| `--date WHEN` | Start date; repeat once for the end date, which defaults to `now`. |
| `-t`, `--time` | Tell [how long the builds took](#build-times), as `1h2m3s` instead of in seconds, and in all. |
| `--last` | Only what the last emerge run that merged or unmerged packages did. |
| `--limit N` | Show at most `N` actions after filtering and ordering; `0` (the default) means no limit. |
| `--reverse` | Reverse completion order, showing the most recently completed actions first. |
| `--autoclean` | Also the unmerges of the versions that merges replaced. |
| `--average` | For each package, how many times it merged, how long it took on average and the last time. |
| `-c`, `--running` | What `emerge` merges and unmerges now, how long it has taken and how long is left. |
| `--predict` | How long merging each `PACKAGE` would take; `-` reads the packages that `emerge --pretend` lists. |
| `--json` | Write one JSON object. |

`--average`, `--running` and `--predict` go one at a time. `--since`, `--until`,
`--date` and `--last` also choose the merges that `--running` and `--predict` go
by. `-ct` and `-tc` are accepted as `-c -t`. `--average` and `--predict` tell
readable times without `-t`.

`--limit` and `--reverse` apply to completed actions, in text and JSON output.
Date, package and `--last` filters are applied first, then `--reverse`, then
`--limit`. Without `--reverse`, a limit keeps the earliest matching actions;
with it, the latest. Parallel builds are ordered by completion, even when
an earlier start appears first. A package excluded only by the limit does not
count as an unmatched filter. Negative limits are usage errors. These options
cannot be combined with `--average`, `--running` or `--predict`.

To see all completed actions that **started** on December 1 in local time,
use midnight on December 2 as the exclusive end. Both commands include an
action that started at 23:59:59 and finished the next day.

```sh
glus history --since 2026-12-01 --until 2026-12-02
glus history --date 2026-12-01 --date 2026-12-02
```

With one `--date`, the interval ends at `now`. With `--since` alone it has
no upper bound. Omit an unused option entirely. An empty or whitespace-only
date, an end at or before the start, or mixing `--date` with `--since` or
`--until` gives exit status 2. Put options before package names and quote
values containing spaces.

`WHEN` accepts local dates such as `2026-12-01`, `2026-12-01T21:00`,
`2026-12-01 21:00:30`, and the date format in the output; RFC 3339 timestamps
can specify an offset. Relative values include `30s`, `10m`, `12h`, `3d`, `2w`,
or phrases such as `"3 days ago"` and `"1 hour ago"`. Days and weeks in these
expressions are periods of 24 hours and seven days. `today` and `yesterday`
mean local midnight on that calendar date; `now` means the current time.

The unmerges that `--autoclean` adds are those that `emerge` does after a merge,
to remove the version it replaced; without it, the unmerges are those asked
for, as with `emerge --unmerge` or `--depclean`. `qlop -u` and `qlop -U` tell
them apart the same way.

With `--json`, `actions` holds each action, with its `action`, `merge`,
`unmerge` or `autoclean`, its `package`, when it `started`, as RFC 3339, how
many `seconds` it took, and whether it merged a `binary` package:

```json
{"actions": [{"action": "merge", "package": "net-vpn/nebula-mesh-0.23.13",
  "started": "2026-12-05T21:22:55+01:00", "seconds": 10, "binary": false}]}
```

With `--average` and `--json`, `packages` holds each package with its number of
`merges`, its `average_seconds`, the `last_seconds` and when the last merge
began, `last_started`.

## Build times

With `-t`, or `--time`, each line tells its time as a duration, `binary` before
that of a binary package, which built nothing. A last line, on standard error,
adds up the builds told, without binary packages and removals:

```text
$ glus history -t --last
Wed Dec  9 09:43:04 2026 (1/3) 1h12m5s dev-lang/rust 1.98.0 -> 1.99.1
Wed Dec  9 10:55:09 2026 (2/3) binary 14s app-editors/vim 9.2.1342 -> 9.2.1616
Wed Dec  9 10:55:23 2026 (3/3) 40s app-misc/screen 4.9.1 -> 4.9.1-r2
glus history: build time: 1h12m45s
```

The total is that of the builds one after another: with `--jobs`, they took
less. The time of a build is that of the whole merge, as without `-t`. `--json`
holds the `seconds` and `binary` of each action with or without the option, and
no total.

## How long is left, and how long it would take

An estimate goes by the last three merges like it, and is their median, so that
one that ran on a busy machine or with a warm cache does not move it: merges of
the same version, without its revision, or else of older versions, or else of
any. A merge of a binary package goes by merges of binary packages, which
Portage logs as such, and a build by builds: a build of hours tells nothing of
the minute that its binary package takes.

`--running` tells each merge and unmerge that began and has not finished, with
how long is left by that median; once it is past the median, by the longest of
those merges, and once past that too, by how much:

```text
Sun Dec  6 10:13:30 2026 (1/3) 30 app-misc/foo - -> 1.0 (running), about 1m left by its last merge of 1.0
```

The log keeps what each run left unfinished, as a build that failed; once every
run that began has ended, as each logs `*** terminating.`, those are not
running, and neither is what began before the system booted, or 10 days ago. A
run that the system went down in counts as ended at the boot, though it could
not log its end.
Root also sees in `/proc` which packages build, as `qlop` does, by the sandbox
that names each one or the build log that it writes, and tells only those; other
users see their own processes only, and get what the log alone tells: of two
slots of a package that build at once, the last that began.

`--predict` tells how long merging each package would take. A package of the
arguments, such as `gcc` or `=sys-devel/gcc-14.3.0`, merges as its last merge
did, built or binary; with `-`, the lines that `emerge --pretend` writes say
which, as `[ebuild` or `[binary`. It goes by the merges of the same version,
without its revision, or else of older versions, or else of any; with another
operator, as `>=sys-devel/gcc-15` or `=sys-devel/gcc-15*`, by those of the
versions that it takes first. With several packages, it adds them up, as if
they merged one after another: with `--jobs`, they take less.

```text
sys-devel/gcc-14.3.1_p20260604: about 30m25s, the median of its last 3 merges of older versions
sys-apps/baselayout-java-0.1.0-r3 (binary): unknown, it never merged as a binary package
app-misc/screen-4.9.1-r2: about 10s, the median of its last 3 merges of 4.9.1
total: about 30m35s for 2 of 3 packages, merged one after another
```

[glus update --plan](update.md) estimates an update of world this way, and
[glus status](update.md#following-the-runs) tells what is left of the command
that runs.

With `--json`, `--running` writes in `running` each action with its `action`,
`package`, `started`, `binary`, the `seconds` so far, the `expected_seconds` in
all, when known, and the `basis` of the estimate. `--predict` writes in
`packages` each package with its `seconds`, when known, `binary` and `basis`,
and the `total_seconds` of those known and how many are `unknown`.

## Against qlop

A merge or an unmerge pairs the line where it began with the line where it
finished, as in `qlop`. On a log of 1.8 million lines that goes back to 2007,
`qlop` tells 176 365 merges: `glus history` tells each of them with the same
time, but one that `qlop` pairs across a jump of the clock, and 90 more; the
unmerges agree as closely. It reads that log in a quarter of a second.
Otherwise:

* `qlop` skips every line whose time is earlier than that of a line before it,
  until the clock catches up: after the clock went back, it loses the merges
  that ran meanwhile, or pairs a line with the wrong one, as a build of 33 days.
  `glus history` reads them; it only leaves out an action that finished before
  it began, whose time is unknown;
* `qlop -u` and `qlop -U` pair the end of an unmerge with the last unmerge of
  their own kind that began, so an unmerge that failed can take the time of a
  later one; `glus history` pairs it with the last that began, of any kind;
* `qlop -p` extrapolates from the last two merges, and takes builds and binary
  merges alike: after builds of chromium of 4h and of 57m, it predicted 32s,
  where `glus history --predict` took the median of the last three, 4h1m;
* `qlop -r` forgets what the runs left unfinished once none is open, and so does
  `glus history --running`, which also leaves out what began before the system
  booted.

## Debian and Ubuntu

On Debian and Ubuntu, `glus history` tells what dpkg installed, upgraded,
removed and purged, from `/var/log/dpkg.log` and the older logs that logrotate
keeps beside it, `dpkg.log.1` and `dpkg.log.2.gz` on, or `dpkg.log-20261201`
with `dateext`, or from `--log` alone, one line per package in the order dpkg
began them:

```text
Tue Nov 14 22:15:01 2023 libc6 2.41-12 -> 2.41-13
Tue Nov 14 22:15:02 2023 libc6:i386 2.41-12 -> 2.41-13
Tue Nov 14 22:16:01 2023 nano - -> 8.4-1
Thu Nov 16 22:13:21 2023 nano 8.4-1 -> remove
```

* An action counts once its package reached the state that it was taking it
  to; one that failed, or that `dpkg --configure -a` has still to end, is left
  out, as `glus doctor` tells those packages.
* A package of another architecture than that of the system, and than `all`,
  is named with it, as `libc6:i386`. `PACKAGE` holds the wildcards of the
  shell and may end in `:ARCH`, as `dpkg-query` takes it: `'linux-image-*'`,
  `libc6:i386`.
* `--last` takes the last run. apt runs dpkg several times in a row for one
  upgrade, to unpack and configure the packages in turns: a pause of more than
  five minutes in the log begins a run, so those runs make one.
* dpkg logs no durations nor batches, and replaces a version in one action:
  `--time`, `--average`, `--running`, `--predict` and `--autoclean` are only for
  Gentoo. `--json` gives `action` (`install`, `upgrade`, `remove` or `purge`),
  `package`, `architecture`, `previous`, `version` and `started`.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Success. |
| 1 | A package filter matched no completed action, no running merge or no merge to base a prediction on. |
| 2 | Usage errors, or a log that cannot be read. |
| 3 | Incomplete: the output could not be written. |
