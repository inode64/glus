package installed_test

import (
	"testing"

	"github.com/inode64/glus/debian/dpkg/dpkgtest"
	"github.com/inode64/glus/internal/installed"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestOpenChoosesTheDatabaseOfTheDistribution(t *testing.T) {
	t.Parallel()

	gentoo := t.TempDir()
	vdbtest.Install(t, gentoo, "app-shells/bash-5.3", "0", "obj /bin/bash 0123 1")

	debian := t.TempDir()
	vdbtest.File(t, debian, "/etc/os-release", "ID=debian\nVERSION_ID=\"13\"\n")
	dpkgtest.Install(t, debian, dpkgtest.New("bash", "5.2.37-2"))

	for dir, want := range map[string]string{gentoo: "app-shells/bash-5.3", debian: "bash=5.2.37-2"} {
		database, err := installed.Open(vdbtest.Root(t, dir))
		if err != nil {
			t.Fatal(err)
		}

		packages, err := database.Source.Packages(t.Context())
		if err != nil || len(packages) != 1 || packages[0].ID != want {
			t.Errorf("Open(%s).Packages() = %v, %v; want %s", dir, packages, err, want)
		}
	}

	_, err := installed.Open(vdbtest.Root(t, t.TempDir()))
	if err == nil {
		t.Error("Open() of a tree without a database succeeded")
	}
}
