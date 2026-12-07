# glus history

`glus history` tells what `emerge` merged and unmerged, as `qlop` of
portage-utils does, from the `emerge.log` that Portage keeps: each package
version, with when it began and how long it took, in the order they finished.
It needs no other package:

```sh
glus history --last                # what the last emerge run did
glus history --since 3d            # what the last three days did
glus history gcc dev-lang/rust     # every merge and unmerge of these packages
glus history --average gcc         # how long gcc takes to build
glus history --json --since 2026-12-01
glus history --running             # what emerge merges now, and how long is left
glus history --predict gcc =dev-lang/rust-1.99.1
emerge --pretend --update --deep @world | glus history --predict -
```

```text
2026-12-05T21:22:55 >>> net-vpn/nebula-mesh-0.23.13: 10s
2026-12-05T21:23:05 >>> dev-python/scikit-build-core-1.1.2: 4s
```

Merges, built or binary, are `>>>`; unmerges are `<<<`. The dates are in the
local time, as `qlop` writes them. A package without a category, such as `gcc`,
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
| `--last` | Only what the last emerge run that merged or unmerged packages did. |
| `--autoclean` | Also the unmerges of the versions that merges replaced. |
| `--average` | For each package, how many times it merged, how long it took on average and the last time. |
| `--running` | What `emerge` merges and unmerges now, how long it has taken and how long is left. |
| `--predict` | How long merging each `PACKAGE` would take; `-` reads the packages that `emerge --pretend` lists. |
| `--json` | Write one JSON object. |

`--average`, `--running` and `--predict` go one at a time. `--since`, `--until`
and `--last` also choose the merges that `--running` and `--predict` go by.

`WHEN` is a date, such as `2026-12-01`, `2026-12-01T21:00` or
`2026-12-01T21:00:30`, in the local time, or a time ago in hours, days or
weeks, such as `12h`, `3d` or `2w`.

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
2026-12-06T10:13:30 >>> sys-devel/gcc-14.3.0: 38m20s so far, about 5m6s left by the median of its last 3 merges of 14.3.0
```

The log keeps what each run left unfinished, as a build that failed; once every
run that began has ended, as each logs `*** terminating.`, those are not
running, and neither is what began before the system booted, or 10 days ago. A
run that the system went down in counts as ended at the boot, though it could
not log its end.
Root also sees in `/proc` which packages build, as `qlop` does, by the sandbox
that names each one or the build log that it writes, and tells only those; other
users see their own processes only, and get what the log alone tells.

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

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Success. |
| 1 | A `PACKAGE` that nothing merged or unmerged matches, that is not merging, or with no merge to go by. |
| 2 | Usage errors, or a log that cannot be read. |
| 3 | Incomplete: the output could not be written. |
