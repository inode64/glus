package updatecmd

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

const (
	// constantsSection holds the constants of a program, and maxConstants bounds how much of them is read: a browser
	// has some tens of MiB.
	constantsSection = ".rodata"
	maxConstants     = 256 << 20
)

// These are the versions that the headers of a library leave in the programs that tell them. The ones that are only a
// number start at releases of 2012 or later, as programs hold other numbers too, such as those of their formats.
var (
	opensslVersion = regexp.MustCompile(`OpenSSL (\d+\.\d+\.\d+[a-z]*) +\d+ [A-Z][a-z]{2} \d{4}`)
	magickVersion  = regexp.MustCompile(`ImageMagick (\d+\.\d+\.\d+)`)
	// libxml2 2.14 changed its soname, so what a program links tells which releases it may be built with: Asterisk
	// holds the 2.10.6 of its own protocol.
	libxml2Version    = regexp.MustCompile(`\x00(2\.(?:1[4-9]|[2-9]\d)\.\d{1,2})\x00`)
	oldLibxml2Version = regexp.MustCompile(`\x00(2\.(?:9|1[0-3])\.\d{1,2})\x00`)
	libxsltVersion    = regexp.MustCompile(`\x00(1\.1\.[2-9]\d)\x00`)
	sqliteVersion     = regexp.MustCompile(`\x00(3\.[3-9]\d\.\d{1,2})\x00`)
)

// toldLibrary is a library whose version some programs keep from their build, to tell it or to compare it with the
// one that they load.
type toldLibrary struct {
	version *regexp.Regexp
	name    string
	// sonames are what the names of its files start with.
	sonames []string
	// installed are its versions, that of its own package first, and then those kept for old programs.
	installed []string
}

// toldLibraries are the libraries that packages, by category and name, have installed.
func toldLibraries(packages map[string][]vdb.Package) []toldLibrary {
	versions := func(names ...string) []string {
		var found []string

		for _, name := range names {
			for _, pkg := range slices.Backward(packages[name]) {
				found = append(found, pkg.CPV.Version)
			}
		}

		return found
	}

	libxml2 := versions("dev-libs/libxml2", "dev-libs/libxml2-compat")

	return slices.DeleteFunc([]toldLibrary{
		{
			name: "openssl", sonames: []string{"libssl.so", "libcrypto.so"}, version: opensslVersion,
			installed: versions("dev-libs/openssl", "dev-libs/openssl-compat"),
		},
		{name: "libxml2", sonames: []string{"libxml2.so.16"}, version: libxml2Version, installed: libxml2},
		{name: "libxml2", sonames: []string{"libxml2.so.2"}, version: oldLibxml2Version, installed: libxml2},
		{
			name: "libxslt", sonames: []string{"libxslt.so"}, version: libxsltVersion,
			installed: versions("dev-libs/libxslt"),
		},
		{
			name: "sqlite", sonames: []string{"libsqlite3.so"}, version: sqliteVersion,
			installed: versions("dev-db/sqlite"),
		},
		{
			name: "imagemagick", sonames: []string{"libMagick"}, version: magickVersion,
			installed: versions("media-gfx/imagemagick"),
		},
	}, func(library toldLibrary) bool { return len(library.installed) == 0 })
}

// builtWith tells the packages with programs that hold the version of a library that they were built with, and it is
// not the installed one. They tell both at each start, as named does, or warn, as nokogiri does of any difference and
// proftpd and Apache of an older library. Nothing builds them again, as the library stays compatible.
func (d *doctor) builtWith(ctx context.Context) finding {
	const name = "built-with"

	database, installed, err := d.installedPackages(ctx)
	if err != nil {
		return unknown(name, err)
	}

	libraries := toldLibraries(vdb.ByCP(installed))

	var items, unread []string

	for _, pkg := range installed {
		if ctx.Err() != nil {
			return unknown(name, ctx.Err())
		}

		if database.Var(pkg, prebuiltVar) != "" {
			continue
		}

		others, err := d.packageVersions(database.Var(pkg, librariesVar), pkg.CPV.Version, libraries)
		if err != nil {
			unread = append(unread, err.Error())
		}

		if len(others) > 0 {
			items = append(items, "="+pkg.CPV.String()+": "+strings.Join(others, "; "))
		}
	}

	return unreadPrograms(tally(name, "no program tells that it was built with another version of a library",
		"package built with another version of its libraries", "packages built with other versions of their libraries",
		rebuildThem, items), unread)
}

// packageVersions words the libraries that the files of linked, the NEEDED.ELF.2 of a package of version own, tell in a
// version that is not installed. The error is that of the first one that could not be read.
func (d *doctor) packageVersions(linked, own string, libraries []toldLibrary) ([]string, error) {
	var (
		others  []string
		problem error
	)

	for file := range linkedFiles(linked) {
		told, err := d.otherVersions(file, own, libraries)
		if err != nil && problem == nil {
			problem = err
		}

		others = append(others, told...)
	}

	slices.Sort(others)

	return slices.Compact(others), problem
}

// otherVersions words the libraries that file, of a package of version own, tells in a version that is not installed.
func (d *doctor) otherVersions(file linkedFile, own string, libraries []toldLibrary) ([]string, error) {
	needed := slices.DeleteFunc(slices.Clone(libraries), func(library toldLibrary) bool {
		return !library.isIn(file.needed)
	})
	if len(needed) == 0 {
		return nil, nil
	}

	constants, err := d.section(file.name, constantsSection, maxConstants)
	if err != nil {
		return nil, err
	}

	var others []string

	for _, library := range needed {
		built := library.other(constants, own)
		if built == "" {
			continue
		}

		words := library.name + " " + built + ", and " + library.installed[0] + " now"
		if atom.CompareVersions(built, library.installed[0]) > 0 {
			words += ", which is older"
		}

		others = append(others, words)
	}

	return others, nil
}

// isIn tells whether needed, the libraries of a program, has the library.
func (l toldLibrary) isIn(needed string) bool {
	return slices.ContainsFunc(strings.Split(needed, ","), func(file string) bool {
		return slices.ContainsFunc(l.sonames, func(soname string) bool { return strings.HasPrefix(file, soname) })
	})
}

// other is the version of the library in constants, those of a program of version own, or nothing when it is an
// installed one or there is none. The version of the program itself may look like one of the library.
func (l toldLibrary) other(constants []byte, own string) string {
	newest := ""

	for len(constants) > 0 {
		match := l.version.FindSubmatchIndex(constants)
		if match == nil {
			break
		}

		version := string(constants[match[2]:match[3]])

		// The package may add the number of a patch to the release.
		if slices.ContainsFunc(l.installed, func(installed string) bool {
			return installed == version || strings.HasPrefix(installed, version+".")
		}) {
			return ""
		}

		if version != own && (newest == "" || atom.CompareVersions(version, newest) > 0) {
			newest = version
		}

		// The NUL that ends a constant may start the next one.
		constants = constants[match[3]:]
	}

	return newest
}
