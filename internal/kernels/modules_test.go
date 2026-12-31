package kernels_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/inode64/glus/fsroot"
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
	vdbtest.File(t, dir, "/lib/modules/6.1.0-gentoo/extra/driver.ko", "")
	vdbtest.File(t, dir, "/usr/lib/modules/6.2.0-gentoo/extra/driver.ko", "")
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

	list, err := kernels.ExternalModules(t.Context(), vdbtest.Root(t, dir), database)
	if err != nil {
		t.Fatal(err)
	}

	want := []kernels.External{{
		Package: "sys-kernel/driver-1", Releases: []string{"6.2.0-gentoo", "6.1.0-gentoo"}, Refused: nil,
	}}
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

// The directory of 6.2.0-gentoo was removed to install the kernel again, and with it the driver, which its package
// still records: glus told that the kernel had it, and the system booted without the driver.
func TestExternalModulesThatAreGoneLoadNoMore(t *testing.T) {
	t.Parallel()

	const older, newer = "6.1.0-gentoo", "6.2.0-gentoo"

	dir := t.TempDir()
	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0",
		"obj /lib/modules/"+older+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1",
		"obj /lib/modules/"+newer+"/extra/driver.ko 0123456789abcdef0123456789abcdef 1")
	vdbtest.File(t, dir, "/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-info linux-mod-r1\n")
	vdbtest.File(t, dir, "/lib/modules/"+older+"/extra/driver.ko", "")
	vdbtest.File(t, dir, "/lib/modules/"+newer+"/kernel/fs/fs.ko", "")

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"=sys-kernel/driver-1 (" + older + ")", "=sys-kernel/driver-1 (no kernel)"} {
		list, err := kernels.ExternalModules(t.Context(), vdbtest.Root(t, dir), database)
		if err != nil {
			t.Fatal(err)
		}

		lacking := kernels.Lacking(list, newer)
		if len(lacking) != 1 || lacking[0].String() != want {
			t.Errorf("lacking for %s: %v, want %s", newer, lacking, want)
		}

		// Then the older kernel goes too.
		err = os.RemoveAll(filepath.Join(dir, "lib", "modules", older))
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalModulesCountOnlyModuleFiles(t *testing.T) {
	t.Parallel()

	const base = "/lib/modules/"

	dir := t.TempDir()
	files := []string{
		"6.1/extra/driver.ko.gz", "6.2/extra/driver.ko.xz", "6.3/extra/driver.ko.zst",
		"6.4/extra/driver.ko", "6.5/extra/driver.ko", "6.6/extra/driver.ko",
		"6.7/extra/driver.ko.bak", "6.8/modules.dep",
	}
	contents := make([]string, 0, len(files))

	for _, file := range files {
		name := base + file
		contents = append(contents, "obj "+name+" 0123456789abcdef0123456789abcdef 1")

		switch file {
		case "6.4/extra/driver.ko":
			vdbtest.Link(t, dir, name, "/real/driver.ko")
			vdbtest.File(t, dir, "/real/driver.ko", "")
		case "6.5/extra/driver.ko":
			vdbtest.Link(t, dir, name, "missing")
		case "6.6/extra/driver.ko":
			vdbtest.Dir(t, dir, name)
		default:
			vdbtest.File(t, dir, name, "")
		}
	}

	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0", contents...)
	vdbtest.File(t, dir, "/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-mod-r1\n")
	root := vdbtest.Root(t, dir)

	database, err := vdb.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	list, err := kernels.ExternalModules(t.Context(), root, database)
	if err != nil || len(list) != 1 || list[0].String() != "=sys-kernel/driver-1 (6.4, 6.3, 6.2, 6.1)" {
		t.Fatalf("external modules %v, %v", list, err)
	}
}

func TestExternalModulesRejectIncompleteRecords(t *testing.T) {
	t.Parallel()

	const (
		pkgDir = "/var/db/pkg/sys-kernel/driver-1/"
		driver = "/lib/modules/6.1/extra/driver.ko"
		entry  = "obj " + driver + " 0123456789abcdef0123456789abcdef 1"
	)

	dir := t.TempDir()
	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0", entry)
	vdbtest.File(t, dir, pkgDir+"INHERITED", "linux-mod\n")
	vdbtest.Link(t, dir, driver, "driver.ko")
	root := vdbtest.Root(t, dir)

	database, err := vdb.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	_, err = kernels.ExternalModules(t.Context(), root, database)
	if !errors.Is(err, fsroot.ErrLoop) {
		t.Errorf("loop in the module path: %v", err)
	}

	// A truncated last line could be the only driver for the next kernel.
	vdbtest.File(t, dir, pkgDir+"CONTENTS", entry)

	_, err = kernels.ExternalModules(t.Context(), root, database)
	if !errors.Is(err, vdb.ErrMalformed) {
		t.Errorf("truncated CONTENTS: %v", err)
	}
}

func TestExternalModulesTellAKernelThatWasBuiltAgainSince(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.Install(t, dir, "sys-kernel/driver-1", "0",
		"obj /lib/modules/6.1.0-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1",
		"obj /lib/modules/6.2.0-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1",
		"obj /lib/modules/6.3.0-gentoo/extra/driver.ko 0123456789abcdef0123456789abcdef 1")
	vdbtest.File(t, dir, "/var/db/pkg/sys-kernel/driver-1/INHERITED", "linux-info linux-mod-r1\n")

	// The kernel 6.3.0 was built again with other options after the driver, which it refuses. The modules of 6.2.0
	// are as they were, and those of 6.1.0 cannot be compared: they are compressed.
	for name, content := range map[string]string{
		"/lib/modules/6.3.0-gentoo/extra/driver.ko":     module(t, 1),
		"/lib/modules/6.3.0-gentoo/kernel/fs/fs.ko":     module(t, 2),
		"/lib/modules/6.2.0-gentoo/extra/driver.ko":     module(t, 1),
		"/lib/modules/6.2.0-gentoo/kernel/fs/fs.ko":     module(t, 1),
		"/lib/modules/6.1.0-gentoo/extra/driver.ko":     module(t, 1),
		"/lib/modules/6.1.0-gentoo/kernel/fs/fs.ko.zst": "compressed",
	} {
		vdbtest.File(t, dir, name, content)
	}

	database, err := vdb.Open(vdbtest.Root(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	list, err := kernels.ExternalModules(t.Context(), vdbtest.Root(t, dir), database)
	if err != nil {
		t.Fatal(err)
	}

	if len(kernels.Lacking(list, "6.2.0-gentoo")) != 0 || len(kernels.Lacking(list, "6.1.0-gentoo")) != 0 {
		t.Errorf("the kernels that load the driver lack it: %v", list)
	}

	lacking := kernels.Lacking(list, "6.3.0-gentoo")
	if len(lacking) != 1 ||
		lacking[0].String() != "=sys-kernel/driver-1 (6.3.0-gentoo refused, 6.2.0-gentoo, 6.1.0-gentoo)" {
		t.Errorf("lacking for 6.3.0: %v", lacking)
	}
}

// module is a kernel module that records checksum as that of module_layout, after the one of another symbol.
func module(tb testing.TB, checksum uint64) string {
	tb.Helper()

	const (
		header  = 64
		version = 64
		word    = 8
	)

	versions := make([]byte, 2*version)
	binary.LittleEndian.PutUint64(versions, checksum+1)
	copy(versions[word:], "_printk")
	binary.LittleEndian.PutUint64(versions[version:], checksum)
	copy(versions[version+word:], "module_layout")

	names := "\x00__versions\x00.shstrtab\x00"

	var file bytes.Buffer

	for _, part := range []any{
		elf.Header64{
			Ident: [elf.EI_NIDENT]byte{
				0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT),
			},
			Type: uint16(elf.ET_REL), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
			Entry: 0, Phoff: 0, Shoff: uint64(header + len(versions) + len(names)), Flags: 0,
			Ehsize: header, Phentsize: 0, Phnum: 0, Shentsize: header, Shnum: 3, Shstrndx: 2,
		},
		versions,
		[]byte(names),
		elf.Section64{},
		elf.Section64{
			Name: 1, Type: uint32(elf.SHT_PROGBITS), Flags: 0, Addr: 0, Off: header, Size: uint64(len(versions)),
			Link: 0, Info: 0, Addralign: 1, Entsize: 0,
		},
		elf.Section64{
			Name: 12, Type: uint32(elf.SHT_STRTAB), Flags: 0, Addr: 0, Off: uint64(header + len(versions)),
			Size: uint64(len(names)), Link: 0, Info: 0, Addralign: 1, Entsize: 0,
		},
	} {
		err := binary.Write(&file, binary.LittleEndian, part)
		if err != nil {
			tb.Fatal(err)
		}
	}

	return file.String()
}
