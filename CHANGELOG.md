# Changelog

All notable changes to glus are documented in this file. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

This will be the first published version. Until now, glus was installed from its repository.

- `glus doctor` tells what a system needs, and `glus update` maintains it unattended, with logs, a summary and
  notifications.
- `glus clean`, `eclean`, `kernel`, `lostfiles` and `world` clean up packages, archives, kernels, files and selections.
- `glus security`, `audit`, `qcheck` and `binpkg-check` check advisories, accounts, permissions and files.
- `glus rc2systemd`, `cron2systemd` and `systemd2cron` convert between init systems and schedulers.
- `glus query`, `history`, `inventory`, `metrics` and `mcp` answer questions, to people and to other programs.
- Gentoo is supported with Portage, and Debian and Ubuntu with apt.
- Archives and `.deb` packages for amd64 and arm64.

[Unreleased]: https://github.com/inode64/glus/commits/main
