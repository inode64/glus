# glus perl-cleaner

`glus perl-cleaner` builds again what an update of Perl leaves behind, as
`perl-cleaner --all` of Gentoo does. Perl keeps its modules in directories
named after its version, such as `/usr/lib64/perl5/vendor_perl/5.44`: after an
update to another version, the new Perl does not find the modules that the
packages installed for the old one.

```sh
glus perl-cleaner                 # build again, and remove the known leftovers
glus perl-cleaner -p              # what emerge would do: emerge --pretend
glus perl-cleaner -- --jobs=2     # emerge gets the options after --
```

`glus update` and `glus maintain` run it after `@preserved-rebuild`, unless the
run installs binary packages only; a run that pretends runs it with `-p`.

## What it does

Glus asks `perl` for its version, `archname` and `osname`. If `perl` is missing
from `PATH`, glus reports that there is nothing to clean and exits with 0.
Otherwise it reads the installed packages' file lists to plan the work.

An unreadable, malformed or truncated `CONTENTS` record can hide a module
that needs rebuilding. In that case the scan stops with status 3 before
running emerge or removing leftovers. For example, the following message
identifies the package whose file list needs checking.

```text
glus perl-cleaner: dev-perl/XML-Parser-2.47: malformed CONTENTS line
```

After checking the record in
`/var/db/pkg/dev-perl/XML-Parser-2.47/CONTENTS`, use `glus perl-cleaner -p`
to check the plan again. A complete run proceeds in this order.

1. Glus removes the installed `perl-core` packages from the world file with `emerge
   --deselect`: only the Perl virtuals should pull them in.
2. It updates the installed Perl virtuals, `virtual/perl-*`, with `emerge
   --keep-going --update --oneshot`.
3. It rebuilds from source, with `emerge --keep-going --oneshot --backtrack=200
   --selective=n`, the slot of each package that installed a Perl module for
   another Perl, or a program or library that needs another `libperl`. A Perl
   module is a file below `/usr/share/perl5` or `/usr/lib*/perl5`; it is for
   another Perl when its path lacks the version of this one, or names its
   architecture with another `archname`. The programs and libraries are the ELF
   files below the `bin`, `sbin` and `lib*` directories, but for the debug
   information of `/usr/lib/debug`. With a `perl-core` package, it builds its
   virtual too. Perl itself, `dev-lang/perl`, and `sys-devel/libperl` are left
   out. A package without a slot is built again at its version.
4. It lists the files that remain in the directories of other Perls, two levels
   below those of the modules, such as `vendor_perl/5.42`, and removes those
   that Perl and its tools are known to leave behind, such as the headers that
   `h2ph` converts (`sys/ioctl.ph`). Names match whole path components, so
   `time.ph` matches and `runtime.ph` stays. Only files that glus removes
   are marked `(known, removed)`. Interrupting the cleanup leaves the remaining
   files in place.

Glus prints each emerge command before it runs. The following example uses
`glus perl-cleaner -- -v` to pass `-v` to all three calls.

```text
emerge --ask=n -v --deselect -- perl-core/File-Temp
emerge --ask=n --keep-going -v --update --oneshot -- virtual/perl-File-Temp
emerge --ask=n --keep-going -v --oneshot --backtrack=200 --selective=n -- dev-perl/XML-Parser:0
Files that remain of other Perls, installed by hand or edited:
  /usr/lib64/perl5/vendor_perl/5.42/Local.pm
  /usr/lib64/perl5/vendor_perl/5.42/asm/ioctl.ph (known, removed)
```

With `-p`, the header is marked `(known, would be removed)` and stays on
disk. The preview lists files before any rebuild. A successful rebuild can
remove some of them, so glus scans again before cleaning up. If the rebuild
fails, glus skips cleanup.

The builds are from source: they leave out the options of binary packages,
those of `EMERGE_DEFAULT_OPTS` and those after `--`. Those are the letters `g`,
`G`, `k` and `K` of the short options, `--getbinpkg`, `--getbinpkgonly`,
`--usepkg` and `--usepkgonly`, with the `y` or `n` given to them.
`EMERGE_DEFAULT_OPTS` is that of the environment, else that of `make.conf`.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend` | Show what emerge would do, with `emerge --pretend`, and remove nothing. |

Exit status: 0 done; 1 a file could not be removed; 2 usage errors; 3
incomplete if the system or Perl could not be read or cleanup was interrupted.
If an emerge failed first, its status takes precedence.

## Differences from perl-cleaner

* Glus supports the `--all` workflow on Portage. It does not offer
  `--allmodules`, `--reallyall`, `--force` or `--dont-delete-leftovers`.
* Glus matches the entire `perl5` directory name and the versioned library
  name, such as `libperl.so.5.44`. A file in `/usr/share/perl5-doc` or a
  dependency on `libperl.so.1-helper` alone does not trigger a rebuild.
* Without `perl`, it exits with 0, where `perl-cleaner` fails: glus does not
  need Perl, and a system without it has nothing to clean.
* When the deselection or the update of the virtuals fails, it goes on as
  `perl-cleaner` does, but exits with the status of that emerge.
* The update of the virtuals and the build go on with the other packages when
  one fails, with `--keep-going`, where `perl-cleaner` stops at the first. The
  options after `--` follow it, so `--keep-going=n` there turns it off.
* With `--pretend`, emerge shows what the deselection and the update of the
  virtuals would do, where `perl-cleaner` only prints their commands.
* The build leaves out the options of binary packages after `--` too, as
  `glus update` gave them to `perl-cleaner` in `EMERGE_DEFAULT_OPTS`.
* It reads the ELF files itself instead of through `scanelf`, and the whole
  path of each file, where `perl-cleaner` cuts it at its first space.
* A package whose `SLOT` file is empty is built again at its version, where
  `perl-cleaner` would name an empty slot.
