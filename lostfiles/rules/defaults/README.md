# Rules shipped with glus lostfiles

The format is described in [docs/lostfiles.md](../../../docs/lostfiles.md).

* `00-base.conf` and `10-portage.conf` hold what every Gentoo system has.
* Every other file holds the paths of one package, and is named after it:
  `net-print/cups.conf` for `net-print/cups`. Each of its sections must name
  that package among its conditions, so its rules only apply where the
  package is installed; a test checks it.

A system adds its own rules in `/etc/portage/lostfiles.rules`, in files laid out
the same way: `/etc/portage/lostfiles.rules/net-print/cups.conf` adds to the
rules of `net-print/cups`, and the shipped ones still apply.

A file that a tool makes from the files around it, such as a font index, the
bytecode of Python or an icon cache, takes a `generated` line: it serves nothing
once its directory is lost, so it must not keep that directory from deletion.
Configuration and state, written by a program or its administrator, take a
plain line, which does.

A comment says why each path exists when the path alone does not. Sections
marked "fork" come from the entries that the author of glus wrote for the
[inode64 fork of portage-lostfiles](https://github.com/inode64/portage-lostfiles),
and contributes here under the MIT license.
