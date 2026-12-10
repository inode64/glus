// Package revdeptest writes the ELF files that the tests of revdep check: the least that debug/elf reads as a
// program or library, with its soname and the libraries it needs.
package revdeptest

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

const (
	// header64 and header32 are the sizes of the ELF header, section64 and section32 those of a section header.
	header64  = 64
	header32  = 52
	section64 = 64
	section32 = 40
	// sections are the null section, .dynstr, .dynamic and .shstrtab.
	sections = 4
	dynstr   = 1
	shstrtab = 3
	// dynstrName, dynamicName and shstrtabName are where the names of the sections start in .shstrtab.
	dynstrName   = 1
	dynamicName  = 9
	shstrtabName = 18
	mode         = 0o755
	dirMode      = 0o750
)

// Object writes, at name below dir, an ELF library or program of class, 32 or 64 bits, with soname, none when
// empty, that needs the libraries of needed.
func Object(tb testing.TB, dir, name string, class elf.Class, soname string, needed ...string) {
	tb.Helper()

	file := filepath.Join(dir, name)

	err := os.MkdirAll(filepath.Dir(file), dirMode)
	if err == nil {
		err = os.WriteFile(file, Bytes(class, soname, needed...), mode) //nolint:gosec // revdep scans the executables.
	}

	if err != nil {
		tb.Fatal(err)
	}
}

// Bytes are the ELF file of Object.
func Bytes(class elf.Class, soname string, needed ...string) []byte {
	enc := encoder{wide: class == elf.ELFCLASS64}

	strings := []byte{0}
	offset := func(name string) uint32 {
		at := uint32(len(strings)) //nolint:gosec // The names of a test are short.
		strings = append(append(strings, name...), 0)

		return at
	}

	var dynamic []byte

	for _, library := range needed {
		dynamic = enc.dyn(dynamic, elf.DT_NEEDED, offset(library))
	}

	if soname != "" {
		dynamic = enc.dyn(dynamic, elf.DT_SONAME, offset(soname))
	}

	dynamic = enc.dyn(dynamic, elf.DT_NULL, 0)
	names := []byte("\x00.dynstr\x00.dynamic\x00.shstrtab\x00")

	headerSize, sectionSize := uint16(header32), uint16(section32)
	if enc.wide {
		headerSize, sectionSize = header64, section64
	}

	// The header, .dynstr, .dynamic, .shstrtab, then the section headers.
	strOff := uint32(headerSize)
	dynOff := strOff + uint32(len(strings))      //nolint:gosec // The tables of a test are small.
	namesOff := dynOff + uint32(len(dynamic))    //nolint:gosec // The tables of a test are small.
	sectionsOff := namesOff + uint32(len(names)) //nolint:gosec // The tables of a test are small.

	out := enc.header(class, sectionsOff, headerSize, sectionSize)
	out = append(append(append(out, strings...), dynamic...), names...)
	out = enc.section(out, 0, elf.SHT_NULL, 0, 0, 0)
	out = enc.section(out, dynstrName, elf.SHT_STRTAB, strOff, uint32(len(strings)), 0) //nolint:gosec // As above.
	//nolint:gosec // As above.
	out = enc.section(out, dynamicName, elf.SHT_DYNAMIC, dynOff, uint32(len(dynamic)), dynstr)

	return enc.section(out, shstrtabName, elf.SHT_STRTAB, namesOff, uint32(len(names)), 0) //nolint:gosec // As above.
}

// encoder writes the fields of an ELF file of one class, little-endian.
type encoder struct {
	wide bool
}

// word appends a field that is 8 bytes wide in a 64-bit file, 4 in a 32-bit one.
func (e encoder) word(out []byte, value uint32) []byte {
	if e.wide {
		return binary.LittleEndian.AppendUint64(out, uint64(value))
	}

	return binary.LittleEndian.AppendUint32(out, value)
}

func (e encoder) header(class elf.Class, sectionsOff uint32, headerSize, sectionSize uint16) []byte {
	machine := elf.EM_386
	if e.wide {
		machine = elf.EM_X86_64
	}

	out := []byte{0x7f, 'E', 'L', 'F', byte(class), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)}
	out = append(out, make([]byte, elf.EI_NIDENT-len(out))...)
	out = binary.LittleEndian.AppendUint16(out, uint16(elf.ET_DYN))
	out = binary.LittleEndian.AppendUint16(out, uint16(machine))
	out = binary.LittleEndian.AppendUint32(out, uint32(elf.EV_CURRENT))
	out = e.word(e.word(e.word(out, 0), 0), sectionsOff) // entry, program headers, section headers
	out = binary.LittleEndian.AppendUint32(out, 0)       // flags
	out = binary.LittleEndian.AppendUint16(out, headerSize)
	out = binary.LittleEndian.AppendUint16(out, 0) // program header size
	out = binary.LittleEndian.AppendUint16(out, 0) // program headers
	out = binary.LittleEndian.AppendUint16(out, sectionSize)
	out = binary.LittleEndian.AppendUint16(out, sections)

	return binary.LittleEndian.AppendUint16(out, shstrtab)
}

// section appends a section header: its name, an offset in .shstrtab, its type, where it is, and the section that
// holds its strings.
func (e encoder) section(out []byte, name uint32, kind elf.SectionType, offset, size, link uint32) []byte {
	out = binary.LittleEndian.AppendUint32(out, name)
	out = binary.LittleEndian.AppendUint32(out, uint32(kind))
	out = e.word(e.word(out, 0), 0) // flags, address
	out = e.word(e.word(out, offset), size)
	out = binary.LittleEndian.AppendUint32(out, link)
	out = binary.LittleEndian.AppendUint32(out, 0) // info

	entry := uint32(0)
	if kind == elf.SHT_DYNAMIC {
		entry = 8
		if e.wide {
			entry = 16
		}
	}

	return e.word(e.word(out, 1), entry) // alignment, entry size
}

// dyn appends an entry of .dynamic.
func (e encoder) dyn(out []byte, tag elf.DynTag, value uint32) []byte {
	return e.word(e.word(out, uint32(tag)), value) //nolint:gosec // The tags written are small.
}
