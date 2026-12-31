package updatecmd

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

const (
	sslLibrary = "openssl"
	xmlLibrary = "libxml2"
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
	// A soname may have further version components. ImageMagick also names the build options.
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

	openssl, oldSSL := splitReleases(versions("dev-libs/openssl", "dev-libs/openssl-compat"), "3")
	libxml2, oldXML := splitReleases(versions("dev-libs/libxml2", "dev-libs/libxml2-compat"), "2.14")

	return slices.DeleteFunc([]toldLibrary{
		{
			name: sslLibrary, sonames: []string{"libssl.so.3", "libcrypto.so.3"}, version: opensslVersion,
			installed: openssl,
		},
		{
			name: sslLibrary, sonames: []string{"libssl.so.1", "libcrypto.so.1"}, version: opensslVersion,
			installed: oldSSL,
		},
		{name: xmlLibrary, sonames: []string{"libxml2.so.16"}, version: libxml2Version, installed: libxml2},
		{name: xmlLibrary, sonames: []string{"libxml2.so.2"}, version: oldLibxml2Version, installed: oldXML},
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

// Portage may keep the previous soname after an upgrade. Only the versions of the same soname can be compared.
func splitReleases(versions []string, first string) ([]string, []string) {
	var current, older []string

	for _, version := range versions {
		if atom.CompareVersions(version, first) < 0 {
			older = append(older, version)
		} else {
			current = append(current, version)
		}
	}

	return current, older
}

// builtWith lists the packages that need a rebuild first. A newer shared library normally needs no action.
func (d *doctor) builtWith(ctx context.Context, details bool) finding {
	const name = "built-with"

	database, installed, err := d.installedPackages(ctx)
	if err != nil {
		return unknown(name, err)
	}

	libraries := toldLibraries(vdb.ByCP(installed))

	var rebuild, older, unread []string

	for _, pkg := range installed {
		if ctx.Err() != nil {
			return unknown(name, ctx.Err())
		}

		if database.Var(pkg, prebuiltVar) != "" {
			continue
		}

		differences, err := d.packageVersions(database.Var(pkg, librariesVar), pkg.CPV, libraries)
		if err != nil {
			unread = append(unread, err.Error())
		}

		if len(differences.items) == 0 {
			continue
		}

		item := "=" + pkg.CPV.String() + ": " + strings.Join(differences.items, "; ")
		if differences.rebuild {
			rebuild = append(rebuild, item)
		} else {
			older = append(older, item)
		}
	}

	return unreadPrograms(libraryReport(name, rebuild, older, details), unread)
}

func libraryReport(name string, rebuild, older []string, details bool) finding {
	result := tally(name, "no program tells that it was built with another version of a library",
		"package needs a rebuild", "packages need a rebuild", rebuildThem, rebuild)
	if len(older) == 0 {
		return result
	}

	summary := cli.Plural(len(older), "package", "packages") + " built with older libraries"
	if !details {
		summary += " (glus doctor --json)"
	} else {
		result.Items = append(result.Items, older...)
		if len(rebuild) > 0 {
			result.Hint = "rebuild from source only where the library is older or the program warns"
		}
	}

	if len(rebuild) == 0 {
		result.Summary = summary
	} else {
		result.Summary += "; " + summary
	}

	return result
}

type libraryDifferences struct {
	items   []string
	rebuild bool
}

// packageVersions compares the libraries of each file in NEEDED.ELF.2 and keeps the first read error.
func (d *doctor) packageVersions(linked string, pkg atom.CPV, libraries []toldLibrary) (libraryDifferences, error) {
	var (
		differences libraryDifferences
		problem     error
	)

	for file := range linkedFiles(linked) {
		err := d.otherVersions(file, pkg, libraries, &differences)
		if err != nil && problem == nil {
			problem = err
		}
	}

	slices.Sort(differences.items)
	differences.items = slices.Compact(differences.items)

	return differences, problem
}

func (d *doctor) otherVersions(
	file linkedFile,
	pkg atom.CPV,
	libraries []toldLibrary,
	differences *libraryDifferences,
) error {
	needed := slices.DeleteFunc(slices.Clone(libraries), func(library toldLibrary) bool {
		return !library.isIn(file.needed)
	})
	if len(needed) == 0 {
		return nil
	}

	constants, err := d.section(file.name, constantsSection, maxConstants)
	if err != nil {
		return err
	}

	for _, library := range needed {
		built := library.other(constants, pkg.Version)
		if built == "" {
			continue
		}

		installed := library.installed[0]
		words := library.name + " " + built + ", and " + installed + " now"

		switch {
		case atom.CompareVersions(built, installed) > 0:
			words += ", which is older"
			differences.rebuild = true
		case library.warns(pkg.CP(), built):
			words += " (" + pkg.Name + " warns)"
			differences.rebuild = true
		}

		differences.items = append(differences.items, words)
	}

	return nil
}

// Nokogiri compares both XML libraries on load. NTP ignores the patch number of OpenSSL.
func (l toldLibrary) warns(pkg, built string) bool {
	switch pkg {
	case "dev-ruby/nokogiri":
		return l.name == xmlLibrary || l.name == "libxslt"
	case "net-misc/ntp":
		return l.name == sslLibrary && !strings.HasPrefix(l.installed[0], built[:strings.LastIndexByte(built, '.')+1])
	default:
		return false
	}
}

// isIn tells whether needed, the libraries of a program, has the library.
func (l toldLibrary) isIn(needed string) bool {
	return slices.ContainsFunc(strings.Split(needed, ","), func(file string) bool {
		return slices.ContainsFunc(l.sonames, func(soname string) bool {
			suffix, match := strings.CutPrefix(file, soname)

			return match && (suffix == "" || suffix[0] == '.' || soname == "libMagick")
		})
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

		// A bare number can be the program's version. OpenSSL and ImageMagick name the library too.
		named := l.version == opensslVersion || l.version == magickVersion
		if (named || version != own) && (newest == "" || atom.CompareVersions(version, newest) > 0) {
			newest = version
		}

		// The NUL that ends a constant may start the next one.
		constants = constants[match[3]:]
	}

	return newest
}
