package kernels_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/vdb"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestExternalModulesTellTheKernelsTheyWereBuiltFor(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Built for two kernels, the one under /usr after /lib was merged into it.
	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0",
		"dir /lib/modules/6.1.0-gentoo",
		"obj /lib/modules/6.1.0-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1",
		"obj /usr/lib/modules/6.2.0-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1")
	vdbtest.File(t, dir, "/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-info linux-mod-r1\n")
	// It may build modules, and was built without them.
	vdbtest.Install(t, dir, "x11-drivers/video-1", "0", "obj /usr/bin/video 0123456789abcdef0123456789abcdef 1")
	vdbtest.File(t, dir, "/var/db/pkg/x11-drivers/video-1/INHERITED", "linux-info linux-mod-r1\n")
	// Its modules are those of the kernel itself.
	vdbtest.Install(t, dir, "sys-kernel/kernel-bin-6.2.0", "6.2.0",
		"obj /lib/modules/6.2.0-gentoo/kernel/fs/fs.ko 0123456789abcdef0123456789abcdef 1")

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	list, err := kernels.ExternalModules(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}

	want := []kernels.External{{Package: "sys-kernel/driver-1", Releases: []string{"6.2.0-gentoo", "6.1.0-gentoo"}}}
	if !slices.EqualFunc(list, want, func(got, want kernels.External) bool {
		return got.Package == want.Package && slices.Equal(got.Releases, want.Releases)
	}) {
		t.Fatalf("external modules %+v, want %+v", list, want)
	}

	if lacking := kernels.Lacking(list, "6.2.0-gentoo"); len(lacking) != 0 {
		t.Errorf("lacking for 6.2.0: %v", lacking)
	}

	lacking := kernels.Lacking(list, "6.3.0-gentoo")
	if len(lacking) != 1 || lacking[0].String() != "=sys-kernel/driver-1 (6.2.0-gentoo, 6.1.0-gentoo)" {
		t.Errorf("lacking for 6.3.0: %v", lacking)
	}
}
