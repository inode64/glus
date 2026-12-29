---
name: glus-code-change
description: >-
  Use when adding, extending, fixing, refactoring or deduplicating glus code:
  a command or an option, a key of glus.yml, a step of glus update, a check of
  doctor or audit, an MCP tool, a lostfiles rule, a webapps definition, a
  parser of Portage or dpkg data, or anything that removes files or runs
  emerge. Also when hunting logic errors in glus. Lists where things are, what
  has to change together, the omissions that no test reports, the mistakes that
  reviews keep finding, the linters that fail most and the quickest checks.
---

# Changing the code of glus

[AGENTS.md](../../../AGENTS.md) has the rules of the repository. This skill is
about getting a change complete and right at the first attempt.

## Find the code

- `cmd/glus/main.go` maps each command to its package: `internal/NAMEcmd` for
  most of them, and `internal/updatecmd` for `update`, `sync`, `clean`,
  `maintain`, `clients`, `queue`, `status`, `logs`, `metrics`, `doctor` and
  `audit`.
- The packages outside `internal` read the system and know nothing of the
  command line: `portage/*`, `debian/*`, `pkgdb` (what both databases share),
  `lostfiles`, `webapps`, `etcupdate`, `distro`, `fsroot`. They are public API,
  so an exported function that nothing here uses is not dead code by itself.
- `README.md`, `docs/lostfiles.md`, `docs/mcp.md` and `docs/update.md` are long.
  Find the heading with `grep -n '^#'` and read that section.
- Start from the closest existing feature and the commit that added it:
  `git log --oneline -S'"min_free_gb"' -- internal`, then `git show --stat`.

Use these instead of writing them again:

| Need | Use |
| --- | --- |
| Read a file of the system that `--root` selects | `fsroot.Root`, which follows links as inside that root |
| Open Portage's tree, or its profile | `fstab.OpenPortage`, `fstab.LoadProfile`: they fail while it is not mounted |
| Installed packages of either distribution | `internal/installed`, `pkgdb` |
| Files of `/etc/portage` that may be directories | `portage/conffile` |
| Run emerge for the user | `cli.Emerge`, which adds `--ask=n` unless it pretends |
| Exit statuses, errors, JSON, plurals, quoting, sizes | `internal/cli` |
| An option with a short form, uncolored output, a program to run | `cli.BoolFlag`, `cli.Uncolored`, `cli.Program` |
| Services of OpenRC, units of systemd, tables of cron | `internal/openrc`, `initsys`, `unitfile`, `crontab` |
| The plan, the files and the links of a conversion | `internal/migration` |
| The atom of an installed slot | `SlotAtom` of `vdb.Package` |
| Replace a file at once | `internal/atomicfile` |
| Read `glus.yml` in a command of `internal/updatecmd` that is no run | `commandConf` |
| Post a notification | `healthchecks.Client`, which follows no redirects |
| Work in parallel, take Portage's locks | `internal/parallel`, `internal/portagelock` |
| Full-screen lists | `internal/tui` |
| Fixtures | `vdbtest`, `portagetest`, `dpkgtest`, `lostfilestest`, `ecleantest`, `revdeptest`, `tuitest` |

## What changes together

*Caught* is what a test reports when it is missing. Nothing reports what is
*silent*, not even `make check`: go through it by hand.

- **Command.** Caught: `commands()` without its line in `gentooUsage`, and a name
  that no document tells. Silent: `debianUsage` if it also serves Debian, its
  guide in `docs/`, and the lists of README.md (features, Debian, Development).
- **Option of `update` and its parts.** Caught: the help of each command that
  takes it, and the Help block of README.md. Silent: `gentooOptions()` if only
  Portage has it, `docs/update.md`, and the list of features of README.md.
- **Option of another command.** All silent: its `usage` text, its guide, and its
  paragraph in README.md, which says for some commands "as text or JSON".
- **Bash completion** (`internal/completioncmd`) reads the help of each command:
  it needs a line that starts with the option and its value, as `--root DIR`, and
  two spaces before what the option does. Silent: a new word in capitals that
  stands for installed packages goes in `expand`.
- **Key of `glus.yml`.** Caught: its example in `conf/glus.yml`. Silent: that
  something reads it, `gentooSettings()`, and `docs/update.md`.
- **Check of `doctor` or `audit`.** Caught: the tests that compare the whole
  report. Silent: `docs/doctor.md` or `docs/audit.md`, and `debianChecks`.
- **MCP tool.** Caught: the lists of tools by level. Silent: the tables of
  `docs/mcp.md`, and whether `read` is the right level for what it shows.
- **Rule file of lostfiles.** Caught: the number of files in
  `internal/lostfilescmd/settings_internal_test.go`, and a section that does not
  name the package of its file. Silent: whether the paths are right, and
  `generated` for what a tool makes again.
- **Definition of webapps.** All silent: compare it with the documentation of the
  application, and run it on a fixture.
- **Fuzz target.** Silent: its entry in the matrix of
  `.github/workflows/check.yml`.
- **File that glus itself keeps.** Silent: `glusRules` in
  `internal/lostfilescmd/portage.go`, without which glus reports it as lost.
- **Exit status, JSON field or message.** Caught where a test compares it.
  Silent: the usage text and the guide.

In `cli.WriteJSON` a nil slice is `[]`, but a nil map is still `null`.

## Mistakes that reviews keep finding

- **Assumed behavior.** Portage, dpkg, apt, OpenRC, systemd or installkernel
  decide what is right, not their manuals or common sense. Read their source or
  run them on a fixture, and compare the results. The tests named `*AsPortage`
  show how.
- **Unreadable taken for absent.** A permission error, a damaged record or a
  mount table that cannot be read means "unknown": tell it, end with
  `cli.ExitIncomplete` (3) and delete nothing that depends on it.
- **Not mounted taken for absent.** `/boot`, the EFI partition and a shared tree
  may be `noauto` or automounted. An empty directory there proves nothing. A
  command that does not need the tree must not stop for it either.
- **Links.** One file may have two paths; a link may leave the root, lead to a
  directory or to `/dev/null`. Write where the link leads, and count a file once.
- **A name taken for the thing.** A directory with an odd name, a leftover file or
  a dangling link is not one more item. Check what makes an item real before you
  count it, rank it or delete it.
- **Values that others wrote.** Bash may save a variable as `$'…'`, a package may
  record the resolved path of a directory that the configuration names through a
  link, and a file name may hold `+` or `=`, which a pattern reads otherwise.
- **Stale state before deleting.** Look again just before you remove: processes,
  merges and kernels change while a list is on the screen. Count as removed only
  what was removed.
- **emerge without a terminal.** `EMERGE_DEFAULT_OPTS` may hold `--ask`. The
  options of glus go before those of the user, so that theirs win.
- **Partial failure.** One failed step, client or file must neither hide the rest
  nor end as success.
- **Interruption.** A long loop checks its context between items, and a child
  must not outlive glus or keep its lock.
- **Order.** In the files of Portage a later line wins over an earlier one,
  wildcards included: do not sort them or remove "duplicates" without proof.
- **Text on the terminal.** Quote the names of files with `cli.Quote`, on the
  full-screen lists too, and pad and cut by characters, not by bytes.
- **Gentoo only.** Decide what happens on Debian: serve it, or refuse it.
- **The same mistake next door.** After a fix, search for the same pattern in the
  other commands. Then update the help and the guide that told the old behavior.

When asked to find logic errors, reproduce each one with a test before you change
the code, and report what you could not reproduce as a hypothesis. Go through the
whole list above for each place that deletes something, and say which points you
left unchecked.

## Linters that fail most

golangci-lint runs with nearly every linter on, for tests too. Write it right the
first time:

- `goconst`: a string used three times in a package, tests included, needs a
  constant. Look for one that already exists.
- `errcheck`: check every error, also of `Close` and `WriteRune`.
- `govet` shadow, `noinlineerr`: no `if err := …; err != nil`. Assign, then test,
  and do not declare `err` again in an inner block.
- `varnamelen`: names of three letters or more, except for very short scopes.
- `exhaustruct_v5`: a struct literal sets every field or none. A new field therefore
  changes the literals, those of the tests included.
- `gocognit`, `cyclop`, `gocyclo` (15) and `funlen` (60 lines): split early.
- `wsl_v5`, `nlreturn`: blank lines around blocks and before `return`.
- `lll` and `golines`: 120 columns. `make fmt` fixes the format.
- `funcorder`: exported methods before the others.
- `mnd`: name the numbers, except in tests. `gochecknoglobals`: no variables of
  the package.
- `gosec`: a path or a command from a variable. Read through `fsroot` rather than
  add a `//nolint`.
- `predeclared`, `revive`: no `real`, `len`, `max` or package names as variables.

Markdown has 120 columns, tables included (MD013), and aligned or compact table
pipes (MD060). `make markdown` skips hidden directories: after changing a skill,
run `markdownlint --config .markdownlint.yml` on its file.

## Tests

- Build a root in `t.TempDir()` with the fixture packages, and fake programs with
  `fakeprogram.Write`. In `internal/updatecmd`, use the ones of
  `fixture_internal_test.go`: writing an executable while another test forks
  fails with "text file busy".
- Serve HTTP with `httptest.NewTestServer`, and let `synctest` pass the time, as in
  `internal/healthchecks`: a delay that only the tests change is not needed.
- Compare the whole output or report, not a part of it.
- Undo the fix and see the test fail before you call it done.
- The comparisons with Portage are skipped where Python cannot import it, and
  those with dpkg and apt-get need `GLUS_REQUIRE_DPKG`. If your change touches
  them, say whether they ran.

## Check quickly

1. While you work: `go test ./internal/qcheckcmd` and
   `bin/golangci-lint run ./internal/qcheckcmd/...`, with your package. A few
   seconds each.
2. Before you finish, everything, with all the failures at once instead of only
   the first:

   ```sh
   make -k check > "${TMPDIR:-/tmp}/glus-check.log" 2>&1; echo $?
   grep -E '\*\*\* \[|^--- FAIL|^FAIL|\.go:[0-9]+:[0-9]+: |MD[0-9]{3}' "${TMPDIR:-/tmp}/glus-check.log"
   ```

   It takes under half a minute with warm caches, and minutes without them.

Failures that are not of the change: "no space left on device" (move `GOCACHE`,
`GOLANGCI_LINT_CACHE` and `BUILD_DIR` elsewhere), a missing tool in `bin/`
(`make tools`), `vuln` without the network, and the tests of full-screen lists
with a long `TMPDIR`, whose path they show cut. Say so instead of working
around the check.
