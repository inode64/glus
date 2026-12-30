package updatecmd

import (
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

// tellsLibraries installs a package whose only program needs libraries and has constants.
func tellsLibraries(t *testing.T, tree *portagetest.Tree, cpv, libraries string, constants ...string) {
	t.Helper()

	file := "/usr/bin/" + strings.ReplaceAll(cpv, "/", "-")
	tree.Installed(cpv, "0", map[string]string{librariesVar: "x86_64;" + file + ";;;" + libraries + ";x86_64"})
	tree.File(file, staticProgram(t, constantsSection, "\x00"+strings.Join(constants, "\x00")+"\x00"))
}

func TestDoctorTellsProgramsBuiltWithAnotherLibrary(t *testing.T) {
	t.Parallel()

	const (
		tls         = "libcrypto.so.3,libc.so.6"
		xml         = "libxslt.so.1,libxml2.so.16,libc.so.6"
		earlierTLS  = "OpenSSL 3.5.9 29 Sep 2026"
		currentTLS  = "OpenSSL 3.5.10 1 Dec 2026"
		tellsEither = "built with " + earlierTLS + " (running with %s)"
	)

	fix, tree := doctorFixture(t, "")

	for _, library := range []string{
		"dev-libs/openssl-3.5.10", "dev-libs/openssl-compat-1.1.1w", "dev-libs/libxml2-2.15.4", "dev-libs/libxslt-1.1.45",
		"dev-db/sqlite-3.54.1", "media-gfx/imagemagick-7.1.2.38",
	} {
		tree.Installed(library, "0", nil)
	}

	tellsLibraries(t, tree, "app-misc/server-1", "libssl.so.3,"+tls, tellsEither)
	tellsLibraries(t, tree, "app-misc/xml-1", xml, "2.0.35", "2.15.3", "1.1.0", "1.1.43")
	tellsLibraries(t, tree, "app-misc/preserved-1", "libxml2.so.2,libc.so.6", "2.12.8")
	tellsLibraries(t, tree, "app-misc/later-1", "libsqlite3.so.0", "3.55.0")
	tellsLibraries(t, tree, "app-misc/images-1", "libMagickCore-7.Q16HDRI.so.10", "ImageMagick 7.1.1-47 Q16")
	// These are built with the installed libraries, the one for old programs among them, whatever else they hold.
	tellsLibraries(t, tree, "app-misc/current-1", tls, earlierTLS, currentTLS)
	tellsLibraries(t, tree, "app-misc/legacy-1", "libssl.so.1.1", "OpenSSL 1.1.1w  11 Sep 2023")
	tellsLibraries(t, tree, "app-misc/patched-1", "libMagickCore-7.Q16HDRI.so.10", "ImageMagick 7.1.2-36 Q16")
	// Its own version, that of a protocol, which no libxml2 of that soname had, a program that does not link the
	// library, and one that nobody built here.
	tellsLibraries(t, tree, "app-misc/own-2.14.5", xml, "2.14.5")
	tellsLibraries(t, tree, "app-misc/protocol-1", xml, "2.10.6")
	tellsLibraries(t, tree, "app-misc/static-1", "libc.so.6", earlierTLS)
	tellsLibraries(t, tree, "app-misc/vendor-1", tls, earlierTLS)
	tree.File("/var/db/pkg/app-misc/vendor-1/"+prebuiltVar, "*\n")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(
		t,
		got.stdout,
		"\n  attention  built-with: 5 packages built with other versions of their libraries; "+
			"emerge --oneshot --usepkg=n --getbinpkg=n them again\n"+
			"               =app-misc/images-1: imagemagick 7.1.1, and 7.1.2.38 now\n"+
			"               =app-misc/later-1: sqlite 3.55.0, and 3.54.1 now, which is older\n"+
			"               =app-misc/preserved-1: libxml2 2.12.8, and 2.15.4 now\n"+
			"               =app-misc/server-1: openssl 3.5.9, and 3.5.10 now\n"+
			"               =app-misc/xml-1: libxml2 2.15.3, and 2.15.4 now; libxslt 1.1.43, and 1.1.45 now\n"+
			"  skipped    postgresql: ",
	)

	tree.File("/usr/bin/app-misc-current-1", "damaged, and no program")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "built-with: 5 packages built with other versions of their libraries; programs of 1 "+
		"package could not be read: /usr/bin/app-misc-current-1: bad magic number ")
}
