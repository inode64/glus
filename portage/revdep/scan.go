package revdep

import (
	"context"
	"debug/elf"
	"fmt"
	"io"
	"path"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/inode64/glus/fsroot"
)

// object is a program or library: an ELF file.
type object struct {
	// path is its real path.
	path string
	// soname names it for the files that need it: its DT_SONAME, or its file name without one.
	soname string
	needed []string
	class  elf.Class
}

// providedBy is a library by the name that the files that need it give, in one class of ELF files.
type providedBy struct {
	soname string
	class  elf.Class
}

// scan reads the ELF files of names, real paths, at once; it leaves out the files that are not ELF.
func (s *search) scan(ctx context.Context, names []string) ([]object, error) {
	objects := make([]object, len(names))
	read := make([]bool, len(names))

	var (
		next  atomic.Int64
		group sync.WaitGroup
	)

	for range runtime.GOMAXPROCS(0) {
		group.Go(func() {
			for index := int(next.Add(1) - 1); index < len(names) && ctx.Err() == nil; index = int(next.Add(1) - 1) {
				objects[index], read[index] = readObject(s.root, names[index])
			}
		})
	}

	group.Wait()

	err := ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("find broken files: %w", err)
	}

	found := objects[:0]

	for index, object := range objects {
		if read[index] {
			found = append(found, object)
		}
	}

	return found, nil
}

// Linkage reads the soname of the ELF program or library at name of root, else the base name of its path, and the
// libraries that it needs; ok is false for a file that is not one, or cannot be read.
func Linkage(root *fsroot.Root, name string) (string, []string, bool) {
	found, ok := readObject(root, name)

	return found.soname, found.needed, ok
}

// readObject reads the class, the soname and the needed libraries of the ELF file at name; ok is false for a file
// that is not one, or cannot be read.
func readObject(root *fsroot.Root, name string) (object, bool) {
	file, err := root.Open(name)
	if err != nil {
		return object{path: "", soname: "", needed: nil, class: elf.ELFCLASSNONE}, false
	}

	found, ok := parseObject(name, file)
	if file.Close() != nil {
		return found, false
	}

	return found, ok
}

// parseObject reads the ELF file at name from reader.
func parseObject(name string, reader io.ReaderAt) (object, bool) {
	found := object{path: name, soname: path.Base(name), needed: nil, class: elf.ELFCLASSNONE}

	parsed, err := elf.NewFile(reader)
	if err != nil {
		return found, false
	}

	found.class = parsed.Class

	found.needed, err = parsed.DynString(elf.DT_NEEDED)
	if err != nil {
		return found, false
	}

	sonames, err := parsed.DynString(elf.DT_SONAME)
	if err != nil {
		return found, false
	}

	if len(sonames) > 0 && sonames[0] != "" {
		found.soname = sonames[0]
	}

	return found, found.class == elf.ELFCLASS32 || found.class == elf.ELFCLASS64
}

// brokenObjects are the libraries that each object needs and no object of its class provides, by the object's
// path, as revdep-rebuild finds them: but for the masked libraries and files, and the needed libraries named by a
// path that exists.
func (s *search) brokenObjects(objects []object) map[string][]string {
	provided := map[providedBy]struct{}{}
	for _, found := range objects {
		provided[providedBy{soname: found.soname, class: found.class}] = struct{}{}
	}

	broken := map[string][]string{}

	for _, found := range objects {
		for _, library := range found.needed {
			if _, ok := provided[providedBy{soname: library, class: found.class}]; ok || library == "" {
				continue
			}

			if s.masked(library) || s.maskedFile(found.path) || s.isFile(library) {
				continue
			}

			broken[found.path] = append(broken[found.path], library)
		}
	}

	return broken
}

// isFile tells whether library is a path to a regular file, following links.
func (s *search) isFile(library string) bool {
	if !path.IsAbs(library) {
		return false
	}

	resolved, err := s.root.Realpath(library)
	if err != nil {
		return false
	}

	info, err := s.root.Lstat(resolved)
	if err != nil {
		return false
	}

	return info.Mode().IsRegular()
}
