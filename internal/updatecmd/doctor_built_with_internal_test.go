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
	assertContains(t, got.stdout,
		"\n  attention  built-with: 1 package needs a rebuild; 3 packages built with older libraries "+
			"(glus doctor --json); "+rebuildThem+"\n"+
			"               =app-misc/later-1: sqlite 3.55.0, and 3.54.1 now, which is older\n"+
			"  skipped    postgresql: ")

	got = fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout,
		`"items":["=app-misc/later-1: sqlite 3.55.0, and 3.54.1 now, which is older",`+
			`"=app-misc/images-1: imagemagick 7.1.1, and 7.1.2.38 now",`+
			`"=app-misc/server-1: openssl 3.5.9, and 3.5.10 now",`+
			`"=app-misc/xml-1: libxml2 2.15.3, and 2.15.4 now; libxslt 1.1.43, and 1.1.45 now"]`)

	tree.File("/usr/bin/app-misc-current-1", "damaged, and no program")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "built-with: 1 package needs a rebuild; 3 packages built with older libraries "+
		"(glus doctor --json); programs of 1 package could not be read: /usr/bin/app-misc-current-1: bad magic number ")
}

func TestDoctorOnlyInformsOfNewerSharedLibraries(t *testing.T) {
	t.Parallel()

	const (
		library = "dev-libs/openssl-3.5.10"
		client  = "net-misc/ntp-4.2.8"
	)

	fix, tree := doctorFixture(t, "")
	tree.File(portagetest.MainLocation+"/profiles/categories", "app-misc\ndev-libs\nnet-misc\n")
	tree.Ebuild(portagetest.Main, library, keywordsStable)
	tree.Ebuild(portagetest.Main, client, keywordsStable)
	tree.Installed(library, "0", nil)
	tellsLibraries(t, tree, client, "libcrypto.so.3", "OpenSSL 3.5.7 1 Jul 2026")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitOK)
	assertContains(
		t,
		got.stdout,
		"\n  ok         built-with: 1 package built with older libraries (glus doctor --json)\n"+
			"  skipped    postgresql: ",
	)

	got = fix.doctor(t, "--json")
	assertStatus(t, got, cli.ExitOK)
	assertContains(t, got.stdout, `"items":["=net-misc/ntp-4.2.8: openssl 3.5.7, and 3.5.10 now"]`)

	tree.File("/usr/bin/net-misc-ntp-4.2.8", "damaged")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitIncomplete)
	assertContains(t, got.stdout, "unknown    built-with:")
}

func TestDoctorKeepsLibraryWarnings(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.Installed("dev-libs/openssl-3.5.10", "0", nil)
	tree.Installed("dev-libs/libxml2-2.15.4", "0", nil)
	tellsLibraries(t, tree, "net-misc/ntp-4.2.8", "libcrypto.so.3", "OpenSSL 3.0.12 24 Oct 2023")
	tellsLibraries(t, tree, "dev-ruby/nokogiri-1.20.0", "libxml2.so.16", "2.15.3")
	tellsLibraries(t, tree, "app-misc/client-1", "libssl.so.3", "OpenSSL 3.5.9 29 Sep 2026")

	got := fix.doctor(t)
	assertContains(t, got.stdout,
		"  attention  built-with: 2 packages need a rebuild; 1 package built with older libraries "+
			"(glus doctor --json); "+rebuildThem+"\n"+
			"               =dev-ruby/nokogiri-1.20.0: libxml2 2.15.3, and 2.15.4 now (nokogiri warns)\n"+
			"               =net-misc/ntp-4.2.8: openssl 3.0.12, and 3.5.10 now (ntp warns)\n"+
			"  skipped    postgresql: ")
}

func TestDoctorComparesOnlyTheLinkedLibrary(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.Installed("dev-libs/libxml2-2.15.4", "0", nil)
	tellsLibraries(t, tree, "app-misc/legacy-1", "libxml2.so.2", "2.12.8")

	got := fix.doctor(t, "--json")
	assertLacks(t, got.stdout, "libxml2 2.12.8, and 2.15.4 now")

	tree.Installed("dev-libs/libxml2-compat-2.12.7", "0", nil)

	got = fix.doctor(t)
	assertContains(t, got.stdout, "  attention  built-with: 1 package needs a rebuild; "+rebuildThem+"\n"+
		"               =app-misc/legacy-1: libxml2 2.12.8, and 2.12.7 now, which is older\n"+
		"  skipped    postgresql: ")
}

func TestDoctorRecognizesDatedOpenSSLVersions(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.Installed("dev-libs/openssl-3.5.9", "0", nil)
	tellsLibraries(t, tree, "app-misc/client-3.5.10", "libssl.so.3", "OpenSSL 3.5.10 1 Dec 2026")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "  attention  built-with: 1 package needs a rebuild; "+rebuildThem+"\n"+
		"               =app-misc/client-3.5.10: openssl 3.5.10, and 3.5.9 now, which is older\n"+
		"  skipped    postgresql: ")
}

func TestDoctorDistinguishesOpenSSLReleases(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	tree.Installed("dev-libs/openssl-3.5.10", "0", nil)
	tree.Installed("dev-libs/openssl-compat-1.1.1v", "0", nil)
	tellsLibraries(t, tree, "app-misc/old-1", "libssl.so.1.1", "OpenSSL 1.1.1w  11 Sep 2023")
	tellsLibraries(t, tree, "app-misc/unrelated-1", "libssl.so.30", "OpenSSL 3.6.1 1 Dec 2026")

	got := fix.doctor(t)
	assertContains(t, got.stdout, "  attention  built-with: 1 package needs a rebuild; "+rebuildThem+"\n"+
		"               =app-misc/old-1: openssl 1.1.1w, and 1.1.1v now, which is older\n"+
		"  skipped    postgresql: ")
}
