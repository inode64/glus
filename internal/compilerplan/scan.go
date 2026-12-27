package compilerplan

import (
	"context"
	"debug/buildinfo"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

const maxDebugBytes = 16 << 20

var compilerName = regexp.MustCompile(`(?:^|-)(gcc|g\+\+|gfortran|clang\+\+|clang|flang)(?:-[0-9.]+)?$`)

func inspect(ctx context.Context, root *fsroot.Root, database *vdb.DB, pkg vdb.Package) Record {
	var record Record

	record.Atom = exact(pkg)

	compilers := []string{"CC", "CXX", "FC", "F77"}

	env, err := database.Environment(pkg, compilers...)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		record.problem(err)
	}

	for _, key := range compilers {
		family := savedCompiler(env[key])
		if family != "" {
			record.add(family, key+"="+env[key]+" (saved configuration)")
		}
	}

	configured := len(record.Compilers) > 0

	skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return fmt.Errorf("compiler inventory: %w", ctxErr)
		}

		if entry.Type == pkgdb.Obj {
			record.file(root, entry.Path, configured)
		}

		return nil
	})
	if err != nil {
		record.problem(err)
	}

	if skipped > 0 {
		record.Problems = append(record.Problems, record.Atom+": malformed CONTENTS entries")
	}

	slices.Sort(record.Compilers)

	switch len(record.Compilers) {
	case 0:
		record.Family, record.Unknown = unknown, true
	case 1:
		record.Family = record.Compilers[0]
	default:
		record.Family = "mixed"
	}

	return record
}

func commandFamily(name string) string {
	match := compilerName.FindStringSubmatch(name)
	if match == nil {
		return ""
	}

	if strings.HasPrefix(match[1], "clang") || match[1] == "flang" {
		return Clang
	}

	return GCC
}

func (r *Record) add(family, evidence string) {
	if !slices.Contains(r.Compilers, family) {
		r.Compilers = append(r.Compilers, family)
	}

	if !slices.Contains(r.Evidence, evidence) {
		r.Evidence = append(r.Evidence, evidence)
	}
}

func (r *Record) problem(err error) { r.Problems = append(r.Problems, r.Atom+": "+err.Error()) }

func (r *Record) file(root *fsroot.Root, name string, configured bool) {
	info, err := root.Lstat(name)

	switch {
	// A file that is gone gives no evidence, but it does not hide what the rest of the package tells: the sources of
	// a removed kernel or a deleted example of a configuration must not refuse the rebuild of everything else.
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		r.MissingFiles++
		r.Unknown = true

		return
	case err != nil:
		r.problem(err)

		return
	}

	if !info.Mode().IsRegular() {
		return
	}

	file, err := root.Open(name)
	if err != nil {
		r.problem(err)

		return
	}

	r.readFile(file, name, configured)

	err = file.Close()
	if err != nil {
		r.problem(err)
	}
}

func (r *Record) readFile(file io.ReaderAt, name string, configured bool) {
	var magic [8]byte

	_, err := file.ReadAt(magic[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		r.problem(err)

		return
	}

	if string(magic[:]) == "!<arch>\n" || string(magic[:4]) == "BC\xc0\xde" {
		r.NativeFiles++
		r.Unknown = true

		return
	}

	if string(magic[:4]) != elf.ELFMAG {
		return
	}

	r.NativeFiles++

	parsed, err := elf.NewFile(file)
	if err != nil {
		r.problem(fmt.Errorf("read ELF %s: %w", name, err))

		return
	}
	// Linker startup objects contribute .comment too; it cannot establish the package's compiler.
	r.comments(parsed)

	identified := false

	producers := r.producers(parsed)
	for _, producer := range producers {
		family := producerFamily(producer)
		if family != "" {
			r.add(family, "DW_AT_producer="+producer)

			identified = true
		}
	}

	if parsed.Section(".go.buildinfo") != nil {
		r.goCompiler(file, configured)

		identified = true
	}

	if !identified && !configured {
		r.Unknown = true
	}
}

func (r *Record) comments(file *elf.File) {
	section := file.Section(".comment")
	if section == nil || section.Size > maxDebugBytes {
		return
	}

	data, err := section.Data()
	if err != nil {
		r.problem(fmt.Errorf("ELF .comment: %w", err))

		return
	}

	for value := range strings.SplitSeq(string(data), "\x00") {
		if value != "" && !slices.Contains(r.Hints, value) {
			r.Hints = append(r.Hints, value)
		}
	}
}

func readableDebug(file *elf.File) bool {
	info := file.Section(".debug_info")
	if info == nil || info.Size == 0 {
		return false
	}

	var size uint64

	for _, section := range file.Sections {
		if strings.HasPrefix(section.Name, ".zdebug_") {
			return false
		}

		if strings.HasPrefix(section.Name, ".debug_") {
			if section.Size > maxDebugBytes {
				return false
			}

			size += section.Size
		}
	}

	if size == 0 || size > maxDebugBytes {
		return false
	}

	return true
}

func (r *Record) producers(file *elf.File) []string {
	if !readableDebug(file) {
		return nil
	}

	data, err := file.DWARF()
	if err != nil {
		r.problem(fmt.Errorf("ELF DWARF: %w", err))

		return nil
	}

	reader := data.Reader()

	var producers []string

	for {
		entry, readErr := reader.Next()
		if readErr != nil {
			r.problem(fmt.Errorf("ELF DWARF entry: %w", readErr))

			return producers
		}

		if entry == nil {
			return producers
		}

		if producer, ok := entry.Val(dwarf.AttrProducer).(string); ok && !slices.Contains(producers, producer) {
			producers = append(producers, producer)
		}

		reader.SkipChildren()
	}
}

func producerFamily(value string) string {
	switch {
	case strings.HasPrefix(value, "GNU "):
		return GCC
	case strings.Contains(value, "clang version"), strings.HasPrefix(value, "flang version"):
		return Clang
	case strings.HasPrefix(value, "rustc "):
		return "rust"
	case strings.HasPrefix(value, "Go cmd/compile"):
		return goFamily
	default:
		return ""
	}
}

func savedCompiler(value string) string {
	for word := range strings.FieldsSeq(value) {
		name := path.Base(word)
		if slices.Contains([]string{"ccache", "sccache", "distcc", "icecc"}, name) {
			continue
		}

		return commandFamily(name)
	}

	return ""
}

func (r *Record) goCompiler(file io.ReaderAt, configured bool) {
	info, err := buildinfo.Read(file)
	if err != nil {
		r.problem(fmt.Errorf("read Go build info: %w", err))
		r.Unknown = true

		return
	}

	r.recordGo(info, configured)
}

func (r *Record) recordGo(info *debug.BuildInfo, configured bool) {
	r.add(goFamily, "Go build info: "+info.GoVersion)

	for _, setting := range info.Settings {
		if setting.Key != "CGO_ENABLED" {
			continue
		}

		if setting.Value == "0" {
			return
		}

		if !configured {
			r.Unknown = true
		}

		r.Hints = append(r.Hints, "CGO_ENABLED="+setting.Value+"; C compiler may differ from Go")

		return
	}

	r.Unknown = true
}
