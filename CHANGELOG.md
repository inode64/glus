# Changelog

All notable changes to glus are documented in this file. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [1.0.1] - 2027-01-01

### Added

- `glus doctor` checks update hooks even when the last update succeeded. It names invalid settings without
  printing their arguments or running the commands. For hooks that run on clients it checks only the syntax.
- On Gentoo, `glus doctor` finds programs that still contain an older, statically linked glibc. It also compares
  the library versions recorded at build time with those installed and reports when a rebuild may be needed.
- `glus doctor` reports PostgreSQL databases whose recorded collation version differs from the current glibc or
  ICU version, with instructions for rebuilding the affected indexes.
- On Gentoo, `glus history --time` shows readable durations, labels binary packages and totals the build time.
  The JSON output still gives durations in seconds.

### Changed

- An update reserves space for its summary when it starts. If the disk fills up, glus still tries to unmount
  the trees it mounted, including those on clients, and writes any output it cannot log to standard error.
- `glus history` rejects empty `--since` and `--until` values. On Debian and Ubuntu it also rejects `--time`,
  since the dpkg log records no durations.

### Fixed

- A failed emerge that exits with 137 or 143 could make glus report that the update was interrupted and skip
  a retry. glus now distinguishes a signal sent to the child process from one sent to glus itself.
- A quoted summary in a log can no longer turn a failed update into a success. Unreadable summaries are reported
  as unknown, and `glus metrics` omits the last success time when it cannot establish it.
- Update plans defer the free space check for an unmounted share until the update mounts it. Hook validation
  rejects a directory even when the user has permission to enter it.
- `glus etc-update` rechecks pending files and link targets before applying a decision. A change during review
  could otherwise be overwritten or deleted.
- `glus eclean` stops if it cannot read the configured directories from `make.conf` or follow a link to the
  exclusions. `glus webapps` keeps an installation whose version it cannot establish.
- Incomplete package records no longer allow unsafe removals in `glus world` or `glus perl-cleaner`.
  `glus revdep` and `glus binpkg-check` report gaps in file ownership or package scans.
- `glus doctor` checks the actual files of external kernel modules before reporting them available after a reboot.
  `glus audit` handles unprivileged containers and reports checks with unreadable inputs as unknown.
- Conversions between cron and systemd preserve repeated schedules and detect conflicts before disabling jobs.
  `glus rc2systemd` follows OpenRC's choice of OpenVPN tunnel role and reads quoted DCC settings followed by comments.

## [1.0.0] - 2026-12-29

The first published version. Until now, glus was installed from its repository.

- `glus doctor` tells what a system needs, and `glus update` maintains it unattended, with logs, a summary and
  notifications.
- `glus clean`, `eclean`, `kernel`, `lostfiles` and `world` clean up packages, archives, kernels, files and selections.
- `glus security`, `audit`, `qcheck` and `binpkg-check` check advisories, accounts, permissions and files.
- `glus rc2systemd`, `cron2systemd` and `systemd2cron` convert between init systems and schedulers.
- `glus query`, `history`, `inventory`, `metrics` and `mcp` answer questions, to people and to other programs.
- Gentoo is supported with Portage, and Debian and Ubuntu with apt.
- Archives and `.deb` packages for amd64 and arm64.

[1.0.1]: https://github.com/inode64/glus/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/inode64/glus/releases/tag/v1.0.0
