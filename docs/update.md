# glus update

`glus update` is the maintenance run of `glus.sh`, ported to Go. It syncs
Portage, updates Portage itself, the toolchain and the chosen package sets,
rebuilds what the update breaks and checks the system. It takes the same
options, reads the same `/etc/portage/glus.conf`, runs the same commands in the
same order, and keeps the same logs, summary and notifications. The README
describes the run itself: [How it works](../README.md#how-it-works),
[shared Portage trees](../README.md#shared-portage-trees),
[run logs](../README.md#run-logs-and-summaries),
[retries and cancellation](../README.md#retry-and-cancellation-controls) and
[notifications](../README.md#email-and-slack-notifications). This page covers
what is particular to the Go command.

```sh
glus update                                  # sync and update the security set
glus update --plan                           # the steps and commands, run nothing
glus update --pretend --world                # Portage in pretend mode
glus update --world --binary only --notify always
glus update --packages-only dev-lang/rust-bin
glus update --help
```

For the same options, `glus update --plan` writes the same plan as
`glus.sh --plan`, command for command.

## Configuration

`/etc/portage/glus.conf` (or `$ETCDIR/portage/glus.conf`) sets the same
`GLUS_*` variables, and options override them as before. The file is read, not
run: it may hold `VAR=value` lines, quotes, `$VAR` and `${VAR}`, `export` and
`source`, as Portage reads `make.conf`. A line that is not an assignment, or a
value that holds a command substitution, `$(…)` or backquotes, stops the run
with exit status 2 and an error that names the file. `glus.sh` sourced the file
and would have run those commands.

As with `glus.sh`, the variables of the file reach the commands of the run,
except `GLUS_SLACK_WEBHOOK`: neither the builds nor the hooks get the webhook.

## Differences from glus.sh

* The help says `glus update`, and describes `--world` as the update of the
  whole world set with its dependencies.
* An empty word after `-e` (`--exclude`) or `--email` excludes nothing or
  sends no email, as an empty `GLUS_EXCLUDE` or `GLUS_EMAIL` does, and one
  after `-b` is refused with the values it may take; `glus.sh` stopped on a
  shell error for all three.
* The run needs neither `flock` nor `curl`: `glus update` takes the lock and
  posts to Slack itself. The Slack request follows no redirect and uses the
  proxy of the environment (`https_proxy`), and the webhook stays out of every
  argument list and log, as before.
* The lock file is created with mode 0600.
* The run is the process `glus`, not a shell that runs `glus.sh`. A tool that
  finds the run by the name `glus.sh` in its arguments finds it only through a
  wrapper that keeps that name, as the one below does.
* The unmounts at the end of a run that a signal stopped are logged as
  `command-standalone-*.log`, because they belong to no step.

## Moving from glus.sh

`glus update` reads the `glus.conf` that `glus.sh` reads and writes its logs in
the same directory, so a host moves by installing the binary and turning
`/usr/sbin/glus.sh` into a wrapper. Scheduled jobs and scripts that call
`glus.sh` then run `glus update` with the same options:

```sh
make build
install -m 0755 bin/glus /usr/sbin/glus
cp -p /usr/sbin/glus.sh /usr/sbin/glus.sh.bash
printf '#!/bin/bash\nexec -a /usr/sbin/glus.sh /usr/sbin/glus update "$@"\n' > /usr/sbin/glus.sh
glus update --plan     # compare with: /usr/sbin/glus.sh.bash --plan
```

`exec -a` keeps `glus.sh` as the first argument of the run's process. A hook
may look for that name among its parent processes to learn that the run
already holds the lock; without it, the hook finds the lock taken and fails,
and the run stops before it builds. `--plan` and `--pretend` run no hooks, so
only a real run shows such a failure.

`make build` writes a static binary, which also runs on the hosts that receive
it from another machine. To go back, restore `/usr/sbin/glus.sh.bash` as
`/usr/sbin/glus.sh`.
