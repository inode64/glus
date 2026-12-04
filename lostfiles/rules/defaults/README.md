# Rules shipped with glus lostfiles

The format is described in [docs/lostfiles.md](../../../docs/lostfiles.md).

* `00-base.conf` and `10-portage.conf` hold what every Gentoo system has.
* Every other file holds the paths of one package, and is named after it:
  `net-print/cups.conf` for `net-print/cups`. Each of its sections must name
  that package among its conditions, so its rules only apply where the
  package is installed; a test checks it.

A drop-in with the same path below `/etc/glus/lostfiles.d`, such as
`/etc/glus/lostfiles.d/net-print/cups.conf`, replaces the shipped file, and an
empty one turns it off. Local additions for a package go in a file of another
name, such as `/etc/glus/lostfiles.d/local/net-print/cups.conf`.

A comment says why each path exists when the path alone does not. Sections
marked "fork" come from the entries that the author of glus wrote for the
[inode64 fork of portage-lostfiles](https://github.com/inode64/portage-lostfiles),
and contributes here under the MIT license.
