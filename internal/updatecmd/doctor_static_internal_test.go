package updatecmd

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/portagetest"
)

const (
	installedGlibc = "2.43-r8"
	staticFile     = "/usr/bin/static"
	goFile         = "/usr/bin/go"
	rdependVar     = "RDEPEND"
	neededELF      = "NEEDED.ELF.2"
)

// staticProgram is an ELF file whose section name holds content.
func staticProgram(t *testing.T, name, content string) string {
	t.Helper()

	const header = 64

	names := "\x00.shstrtab\x00" + name + "\x00"

	var file bytes.Buffer

	for _, part := range []any{
		elf.Header64{
			Ident: [elf.EI_NIDENT]byte{
				0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT),
			},
			Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
			Entry: 0, Phoff: 0, Shoff: uint64(header + len(content) + len(names)), Flags: 0,
			Ehsize: header, Phentsize: 0, Phnum: 0, Shentsize: header, Shnum: 3, Shstrndx: 2,
		},
		[]byte(content),
		[]byte(names),
		elf.Section64{},
		elf.Section64{
			Name: 11, Type: uint32(elf.SHT_PROGBITS), Flags: 0, Addr: 0, Off: header, Size: uint64(len(content)),
			Link: 0, Info: 0, Addralign: 1, Entsize: 0,
		},
		elf.Section64{
			Name: 1, Type: uint32(elf.SHT_STRTAB), Flags: 0, Addr: 0,
			Off: uint64(header + len(content)), Size: uint64(len(names)), Link: 0, Info: 0, Addralign: 1, Entsize: 0,
		},
	} {
		err := binary.Write(&file, binary.LittleEndian, part)
		if err != nil {
			t.Fatal(err)
		}
	}

	return file.String()
}

// withMode writes a file of the tree with mode.
func withMode(t *testing.T, tree *portagetest.Tree, name, content string, mode fs.FileMode) {
	t.Helper()
	tree.File(name, content)

	err := os.Chmod(filepath.Join(tree.Dir, name), mode)
	if err != nil {
		t.Fatal(err)
	}
}

func TestDoctorTellsProgramsWithAnOlderGlibc(t *testing.T) {
	t.Parallel()

	fix, tree := doctorFixture(t, "")
	holder := staticProgram(t, tunablesSection, "\x00glibc.malloc.check\x00"+glibcTunable+"\x00")

	needs := func(version string) string { return "app-misc/kept >=" + glibcPackage + "-" + version }
	line := func(names ...string) string {
		lines := make([]string, 0, len(names))
		for _, name := range names {
			lines = append(lines, "x86_64;"+name+";;;;x86_64")
		}

		return strings.Join(lines, "\n")
	}

	// Portage adds to glibc itself the one before it.
	tree.Installed(glibcPackage+"-"+installedGlibc, "2.2", map[string]string{
		rdependVar: needs("2.41-r1"), neededELF: line("/sbin/ldconfig"), buildTimeVar: "2000",
	})

	for cpv, vars := range map[string]map[string]string{
		"app-misc/older-1":    {rdependVar: needs("2.9") + " >=" + glibcPackage + "-2.42-r5", neededELF: line(staticFile)},
		"app-misc/current-1":  {rdependVar: needs(installedGlibc), neededELF: line(staticFile)},
		"app-misc/prebuilt-1": {rdependVar: needs("2.42"), neededELF: line(staticFile), "QA_PREBUILT": "*"},
		"app-misc/undated-1":  {neededELF: line(staticFile)},
		"app-misc/dated-1":    {neededELF: line(staticFile), buildTimeVar: "1000"},
		"app-misc/later-1":    {neededELF: line(staticFile), buildTimeVar: "3000"},
		// A program of Go, one that is gone, a module of GRUB and a library with an older glibc hold none.
		"app-misc/others-1": {
			rdependVar: needs("2.42"), neededELF: line(goFile, "/usr/bin/gone", "/usr/lib/grub.mod") +
				"\nx86_64;/usr/lib64/libshared.so.1;libshared.so.1;;libc.so.6;x86_64",
		},
	} {
		tree.Installed(cpv, "0", vars)
	}

	for name, file := range map[string]struct {
		content string
		mode    fs.FileMode
	}{
		"/sbin/ldconfig":            {holder, 0o755},
		staticFile:                  {holder, 0o755},
		goFile:                      {staticProgram(t, ".go.buildinfo", glibcTunable), 0o755},
		"/usr/lib64/libshared.so.1": {holder, 0o755},
		"/usr/lib/grub.mod":         {"not a program", 0o644},
	} {
		withMode(t, tree, name, file.content, file.mode)
	}

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "\n  attention  static-libc: 2 packages hold a glibc older than 2.43-r8; "+
		"emerge --oneshot --usepkg=n --getbinpkg=n them again\n"+
		"               =app-misc/dated-1 (an earlier glibc): "+staticFile+"\n"+
		"               =app-misc/older-1 (glibc 2.42-r5): "+staticFile+"\n  skipped    postgresql: ")

	// What it cannot read is told beside the rest, and nobody takes it for a program without glibc.
	tree.File(goFile, "damaged, and no program")

	got = fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "static-libc: 2 packages hold a glibc older than 2.43-r8; programs of 1 package "+
		"could not be read: "+goFile+": bad magic number ")
}
