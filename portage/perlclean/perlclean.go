// Package perlclean finds what a Perl update leaves behind, as perl-cleaner --all of Gentoo does: the packages whose
// Perl modules were installed for another Perl, or whose programs and libraries need another libperl, and the files
// that remain in the directories of other Perls.
package perlclean

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/revdep"
	"github.com/inode64/glus/portage/vdb"
)

const (
	perlCore     = "perl-core/"
	perlVirtuals = "virtual/perl-"
	// knownLeftovers end the paths of the files that Perl and its tools leave behind, which perl-cleaner removes.
	knownLeftovers = `XML/SAX/ParserDetails.ini _h2ph_pre.ph asm-generic/bitsperlong.ph asm-generic/ioctl.ph
		asm-generic/ioctls.ph asm-generic/posix_types.ph asm-generic/socket.ph asm-generic/sockios.ph
		asm-generic/termbits.ph asm-generic/termios.ph asm/bitsperlong.ph asm/ioctl.ph asm/ioctls.ph
		asm/posix_types.ph asm/posix_types_32.ph asm/posix_types_64.ph asm/posix_types_x32.ph asm/socket.ph
		asm/sockios.ph asm/termbits.ph asm/termios.ph asm/unistd.ph asm/unistd_32.ph asm/unistd_64.ph
		asm/unistd_x32.ph bits/byteswap-16.ph bits/byteswap.ph bits/endian.ph bits/ioctl-types.ph bits/ioctls.ph
		bits/pthreadtypes.ph bits/select.ph bits/select2.ph bits/sigaction.ph bits/sigcontext.ph bits/siginfo.ph
		bits/signum.ph bits/sigset.ph bits/sigstack.ph bits/sigthread.ph bits/sockaddr.ph bits/socket.ph
		bits/socket2.ph bits/socket_type.ph bits/syscall.ph bits/syslog-ldbl.ph bits/syslog-path.ph bits/syslog.ph
		bits/time.ph bits/timex.ph bits/types.ph bits/typesizes.ph bits/uio.ph bits/waitflags.ph
		bits/waitstatus.ph bits/wordsize.ph endian.ph features.ph gnu/stubs-32.ph gnu/stubs-64.ph gnu/stubs.ph
		ioctl.ph posix_types.ph signal.ph stdarg.ph stdc-predef.ph stddef.ph sys/cdefs.ph sys/ioctl.ph
		sys/select.ph sys/socket.ph sys/syscall.ph sys/syslog.ph sys/sysmacros.ph sys/time.ph sys/ttydefaults.ph
		sys/types.ph sys/ucontext.ph sys/uio.ph sys/wait.ph syscall.ph sysexits.ph syslimits.ph syslog.ph time.ph
		wait.ph xlocale.ph PDL/Index.pod PDL/pdldoc.db`
)

var (
	// perlModule is a path where Perl modules go.
	perlModule = regexp.MustCompile(`^/usr/(?:share|lib(?:32|64|x32)?)/perl5/`)
	// linked is a path where programs and libraries go, which may link to libperl.
	linked = regexp.MustCompile(`/(?:s?bin|lib(?:32|64|x32)?)/`)
	// libperl is the name of a libperl that a program or library needs.
	libperl = regexp.MustCompile(`^libperl\.(?:so|dylib)\.\d+(?:\.\d+)*$`)
)

// Perl is the installed Perl, as perl tells of itself.
type Perl struct {
	// Version is its major and minor version, such as "5.44"; Archname and Osname are its $Config{archname} and
	// $Config{osname}, such as "x86_64-linux-thread-multi" and "linux".
	Version  string
	Archname string
	Osname   string
}

// Plan is what perl-cleaner --all does on a system.
type Plan struct {
	// PerlCore are the installed perl-core packages, category/name, which come out of the world file: only the
	// Perl virtuals should pull them in.
	PerlCore []string
	// Virtuals are the installed Perl virtuals, category/name, which are updated first.
	Virtuals []string
	// Rebuild are the packages to build again, as category/name:slot, or =category/name-version without a slot.
	Rebuild []string
	// Leftovers are the files that remain in the directories of other Perls, sorted by path.
	Leftovers []Leftover
}

// Leftover is a file that remains in a directory of another Perl: installed by hand, or edited.
type Leftover struct {
	Path string
	// Known tells a file that Perl or its tools leave behind, which perl-cleaner removes.
	Known bool
}

// Find finds what perl-cleaner --all would do on the system of root, where perl is installed.
func Find(ctx context.Context, root *fsroot.Root, perl Perl) (*Plan, error) {
	database, err := vdb.Open(root)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	installed, err := database.Packages(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the installed packages: %w", err)
	}

	plan := &Plan{PerlCore: nil, Virtuals: nil, Rebuild: nil, Leftovers: perl.Leftovers(root)}
	names := plan.indexInstalled(installed)
	finder := rebuildFinder{root: root, database: database, perl: perl, sonames: libperlSonames(root), names: names}
	scheduled := map[string]bool{}

	for _, pkg := range installed {
		err = ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("find what Perl left behind: %w", err)
		}

		targets, err := finder.rebuilds(pkg)
		if err != nil {
			return nil, err
		}

		for _, found := range targets {
			if !scheduled[found] {
				scheduled[found] = true
				plan.Rebuild = append(plan.Rebuild, found)
			}
		}
	}

	return plan, nil
}

// The deselection and update use package names, even when several slots need rebuilding.
func (p *Plan) indexInstalled(installed []vdb.Package) map[string]bool {
	names := make(map[string]bool, len(installed))

	for _, pkg := range installed {
		name := pkg.CPV.CP()
		if names[name] {
			continue
		}

		names[name] = true

		switch {
		case strings.HasPrefix(name, perlCore):
			p.PerlCore = append(p.PerlCore, name)
		case strings.HasPrefix(name, perlVirtuals):
			p.Virtuals = append(p.Virtuals, name)
		}
	}

	return names
}

// Leftovers are the files below the directories of other Perls, two levels below those of the Perl modules. Until
// the packages of Rebuild are built again, they include the files that those packages installed there.
func (p Perl) Leftovers(root *fsroot.Root) []Leftover {
	var bases []string

	for _, dir := range []string{
		"/usr/share/perl5", "/usr/lib/perl5", "/usr/lib32/perl5", "/usr/lib64/perl5",
		"/usr/libx32/perl5",
	} {
		resolved, err := root.Realpath(dir)
		if err == nil && !slices.Contains(bases, resolved) {
			bases = append(bases, resolved)
		}
	}

	var found []Leftover

	for _, base := range bases {
		for _, dir := range subdirs(root, subdirs(root, []string{base})) {
			if p.outdated(dir + "/") {
				found = append(found, filesBelow(root, dir)...)
			}
		}
	}

	slices.SortFunc(found, func(a, b Leftover) int { return strings.Compare(a.Path, b.Path) })

	return found
}

// outdated tells whether the path name is one of another Perl: of another version, or of another archname.
func (p Perl) outdated(name string) bool {
	if !strings.Contains(name, p.Version) {
		return true
	}

	arch, _, _ := strings.Cut(p.Archname, "-")

	return strings.Contains(name, p.Version+"/"+arch+"-"+p.Osname) && !strings.Contains(name, p.Archname+"/")
}

// subdirs are the directories of dirs, without following links.
func subdirs(root *fsroot.Root, dirs []string) []string {
	var found []string

	for _, dir := range dirs {
		entries, err := root.ReadDir(dir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			if entry.IsDir() {
				found = append(found, path.Join(dir, entry.Name()))
			}
		}
	}

	return found
}

// filesBelow are the regular files below dir, without following links.
func filesBelow(root *fsroot.Root, dir string) []Leftover {
	var found []Leftover

	known := strings.Fields(knownLeftovers)
	// Match whole path components so that time.ph never matches runtime.ph.
	for i := range known {
		known[i] = "/" + known[i]
	}

	for name := range root.Files(dir) {
		name = path.Join(dir, name)
		found = append(found, Leftover{Path: name, Known: slices.ContainsFunc(known, func(end string) bool {
			return strings.HasSuffix(name, end)
		})})
	}

	return found
}

// libperlSonames are the sonames of the libperl that the system has.
func libperlSonames(root *fsroot.Root) map[string]bool {
	sonames := map[string]bool{}

	for _, dir := range []string{"/usr/lib", "/usr/lib32", "/usr/lib64", "/usr/lib64/lp64", "/usr/lib64/lp64d"} {
		soname, _, ok := revdep.Linkage(root, path.Join(dir, "libperl.so"))
		if ok {
			sonames[soname] = true
		}
	}

	return sonames
}

// rebuildFinder tells which installed packages to build again for the installed Perl.
type rebuildFinder struct {
	root     *fsroot.Root
	database *vdb.DB
	sonames  map[string]bool
	// names are the installed packages, category/name.
	names map[string]bool
	perl  Perl
}

// rebuilds are what to build again of pkg: the package, with its Perl virtual for a perl-core package, when it has
// a Perl module of another Perl, or a program or library that needs another libperl.
func (f rebuildFinder) rebuilds(pkg vdb.Package) ([]string, error) {
	name := pkg.CPV.CP()
	if name == "dev-lang/perl" || name == "sys-devel/libperl" || name == "app-emulation/emul-linux-x86-baselibs" {
		return nil, nil
	}

	module, files, err := f.scan(pkg)
	if err != nil {
		return nil, err
	}

	target := name + ":" + pkg.Slot.Main
	if pkg.Slot.Main == "" {
		target = "=" + pkg.CPV.String()
	}

	switch {
	case module && strings.HasPrefix(name, perlCore) && f.names[perlVirtuals+strings.TrimPrefix(name, perlCore)]:
		return []string{target, strings.Replace(target, perlCore, perlVirtuals, 1)}, nil
	case module || f.needsOtherLibperl(files):
		return []string{target}, nil
	default:
		return nil, nil
	}
}

// scan reads the files of pkg: whether one is a Perl module of another Perl, and which may be programs and
// libraries.
func (f rebuildFinder) scan(pkg vdb.Package) (bool, []string, error) {
	var (
		module bool
		files  []string
	)

	skipped, err := f.database.Contents(pkg, func(entry pkgdb.Entry) error {
		if entry.Type != pkgdb.Obj && entry.Type != pkgdb.Sym {
			return nil
		}

		module = module || perlModule.MatchString(entry.Path) && f.perl.outdated(entry.Path)

		// As perl-cleaner, it leaves out the files of debug information, which are not run.
		if linked.MatchString(entry.Path) &&
			(entry.Type == pkgdb.Sym || !strings.Contains(entry.Path, "/usr/lib/debug/")) {
			files = append(files, entry.Path)
		}

		return nil
	})
	if err != nil {
		return false, nil, err
	}

	// A missing record can hide the package that must replace a file before cleanup.
	if skipped > 0 {
		return false, nil, fmt.Errorf("%s: %w", pkg.CPV.String(), vdb.ErrMalformed)
	}

	return module, files, nil
}

// needsOtherLibperl tells whether one of the programs and libraries files needs a libperl that the system does not
// have.
func (f rebuildFinder) needsOtherLibperl(files []string) bool {
	for _, name := range files {
		_, needed, ok := revdep.Linkage(f.root, name)
		if !ok {
			continue
		}

		for _, library := range needed {
			soname := path.Base(library)
			if libperl.MatchString(soname) && !f.sonames[soname] {
				return true
			}
		}
	}

	return false
}
