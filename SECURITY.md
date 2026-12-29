# Security policy

glus runs as root, installs and removes packages, and deletes files, so reports about it are welcome and come first.

## Reporting a vulnerability

Report it in private with [Report a vulnerability](https://github.com/inode64/glus/security/advisories/new), in the
Security tab of the repository, and not in a public issue. Include the version (`glus --version`), the distribution,
the settings that matter without their secrets, and the steps to reproduce it.

You will get an answer there, and the credit in the advisory if you want it.

## Supported versions

Fixes go into the latest release. There are no maintenance branches for older ones.

## What counts

- A user without privileges who can make glus, run by root, remove, overwrite or show a file that they could not touch,
  or run a command: with the name of a file, a link, a directory that they can write or the data of a package.
- An MCP client that gets more than its access level allows, or a request that the root helper should refuse.
- A secret that ends up where it should not: glus never prints nor passes to other programs the Slack webhook and the
  ping URLs of Healthchecks.

Whoever can write `/etc/portage` or `/etc/glus` is already root: the hooks of `glus.yml` run as root, and so do the
ebuilds of the repositories that you enable. The filter of `glus mcp` hides common credentials, and cannot promise
that a log holds no others.

## Before it deletes

- `glus lostfiles` deletes only what you choose on its interactive list, and asks first unless you turn the question
  off.
- `glus clean`, `glus kernel clean`, `glus eclean` and `glus perl-cleaner` show with `--pretend` what they would remove.
- glus removes no unused package while a service or a running program uses it, and keeps the running kernel.
- What it cannot read counts as unknown, never as absent: it stops, or removes nothing that depends on it.

A deletion that breaks one of these rules is a bug worth a report, in private if someone else can cause it.
