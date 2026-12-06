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
```

```text
2026-12-05T21:22:55 >>> net-vpn/nebula-mesh-0.23.13: 10s
2026-12-05T21:23:05 >>> dev-python/scikit-build-core-1.1.2: 4s
```

Merges, built or binary, are `>>>`; unmerges are `<<<`. The dates are in the
local time, as `qlop` writes them. A package without a category, such as `gcc`,
matches that name in every category.

## Options

| Option | Meaning |
| --- | --- |
| `--root DIR` | Read the log of the system mounted at `DIR` instead of `/`. |
| `--log FILE` | Read `FILE` instead of the `emerge.log` of `EMERGE_LOG_DIR`, such as a rotated log. |
| `--since WHEN` | Only what began at `WHEN` or later. |
| `--until WHEN` | Only what began before `WHEN`. |
| `--last` | Only what the last emerge run that merged or unmerged packages did. |
| `--autoclean` | Also the unmerges of the versions that merges replaced. |
| `--average` | For each package, how many times it merged, how long it took on average and the last time. |
| `--json` | Write one JSON object. |

`WHEN` is a date, such as `2026-12-01`, `2026-12-01T21:00` or
`2026-12-01T21:00:30`, in the local time, or a time ago in hours, days or
weeks, such as `12h`, `3d` or `2w`.

The unmerges that `--autoclean` adds are those that `emerge` does after a merge,
to remove the version it replaced; without it, the unmerges are those asked
for, as with `emerge --unmerge` or `--depclean`. `qlop -u` and `qlop -U` tell
them apart the same way.

With `--json`, `actions` holds each action, with its `action`, `merge`,
`unmerge` or `autoclean`, its `package`, when it `started`, as RFC 3339, and
how many `seconds` it took:

```json
{"actions": [{"action": "merge", "package": "net-vpn/nebula-mesh-0.23.13",
  "started": "2026-12-05T21:22:55+01:00", "seconds": 10}]}
```

With `--average` and `--json`, `packages` holds each package with its number of
`merges`, its `average_seconds`, the `last_seconds` and when the last merge
began, `last_started`.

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
* `qlop -r` and `qlop -p` tell the merges that are running and estimate when
  they end; `glus history` does not yet.

## Exit status

| Status | Meaning |
| --- | --- |
| 0 | Success. |
| 1 | A `PACKAGE` that nothing merged or unmerged matches, in the time given. |
| 2 | Usage errors, or a log that cannot be read. |
| 3 | Incomplete: the output could not be written. |
