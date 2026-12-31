# glus metrics

`glus metrics` writes what glus already knows in the
[text format of Prometheus](https://prometheus.io/docs/instrumenting/exposition_formats/),
for a collector to run it or to read it from a file. It changes nothing, takes
no lock, and leaves the checks that search the system to [glus doctor](doctor.md).

```sh
glus metrics                    # the metrics on standard output
glus metrics --log-dir /srv/log # the runs of glus kept elsewhere
```

```text
# HELP glus_last_run_success Whether the last run of the command succeeded.
# TYPE glus_last_run_success gauge
glus_last_run_success{command="sync"} 1
glus_last_run_success{command="update"} 0
```

Run it as root, or as the user that runs glus, whose lock and run logs it
reads: another user cannot read the logs, nor sees the run in progress.

## Metrics

All of them are gauges, and times are in seconds since 1970:

| Metric | Value |
| --- | --- |
| `glus_run_in_progress` | 1 while a run holds the lock, otherwise 0 |
| `glus_last_run_start_timestamp_seconds` | When the last run of `command` that ended or was cut short started |
| `glus_last_run_success` | 1 if that run succeeded, otherwise 0 |
| `glus_last_run_duration_seconds` | How long that run took; none if it was cut short |
| `glus_last_successful_run_start_timestamp_seconds` | When the last run of `command` that succeeded started |
| `glus_last_system_update_timestamp_seconds` | When the last update of the system that succeeded started |
| `glus_tree_timestamp_seconds` | The main Gentoo repository's sync time or the newest apt release file's timestamp |

The only label is `command`: `update`, `sync`, `clean`, `maintain` or
`clients`, for those with runs in the log directory. As in `glus doctor`, runs
marked as `(partial)` by [glus logs](update.md#following-the-runs) do not count, and
the last update of the system is that of `glus update` or, on Gentoo, a later
`emerge --update` of world or of the system, from `emerge.log`, also when a
`glus update` failed after it.

On Gentoo, `glus_tree_timestamp_seconds` comes from `metadata/timestamp.chk`.
On Debian and Ubuntu it uses the newest modification time of the `Release`
and `InRelease` files, as [glus doctor](doctor.md#debian-and-ubuntu) does.

A metric without a value is left out: a system that never ran `glus sync` has no
`command="sync"`, and there is no age of a shared tree that is not mounted. So is
what cannot be read, with the reason on standard error, or what takes more than 30
seconds, such as a shared tree whose server is gone.

If the latest relevant run has an unreadable summary, the metrics for that
command are omitted. For `update`, this also leaves out
`glus_last_system_update_timestamp_seconds`. If the last run failed and an
unreadable summary follows the last known success, glus reports the failure
and omits the uncertain timestamps of success. Check standard error and
[the run logs](update.md#reading-the-logs) before treating a missing value
as a failure.

The command exits with 0 when it can report metrics, even if some are
missing, 2 on a usage error and 3 when it cannot read any metrics.

## Textfile collector

The textfile collector of node_exporter reads the files of a directory. Write the
file beside its place and rename it, so that it is never read half written:

```sh
dir=/var/lib/node_exporter
glus metrics >"$dir/glus.prom.new" && mv "$dir/glus.prom.new" "$dir/glus.prom"
```
