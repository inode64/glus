package revdep

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
)

const (
	ldSoConf   = "/etc/ld.so.conf"
	profileEnv = "/etc/profile.env"
	// allDirs ends a list of directories of the settings: what follows it is not read.
	allDirs = "-*"
)

var (
	// setting is a line of ConfDir, read as revdep-rebuild reads it: a value between double quotes, at its start.
	setting = regexp.MustCompile(`^(LD_LIBRARY_MASK|SEARCH_DIRS_MASK|SEARCH_DIRS)="([^"]+)"`)
	// searchPath is a line of /etc/profile.env with the directories of the programs.
	searchPath = regexp.MustCompile(`^export (?:ROOT)?PATH='([^']+)'`)
)

// search is where Find looks, and what it leaves out.
type search struct {
	root *fsroot.Root
	// masks are the directories and files left out, by path or by name, and the libraries that need not be found.
	masks map[string]struct{}
	// binDirs hold programs, libDirs programs and libraries.
	binDirs []string
	libDirs []string
	// maskedDirs are the directories left out, with their links resolved.
	maskedDirs []string
}

// newSearch reads the directories and the masks of the system, as revdep-rebuild does: /bin, /usr/bin and the PATH
// of /etc/profile.env for programs, the directories of /etc/ld.so.conf for libraries, and those of SEARCH_DIRS for
// both.
func newSearch(root *fsroot.Root, opts Options) *search {
	searchDirs, maskedDirs, libraryMask := []string{opts.SearchDirs}, []string{opts.SearchDirsMask}, []string{
		opts.LibraryMask,
	}

	for _, line := range settings(root) {
		match := setting.FindStringSubmatch(line)
		switch {
		case match == nil:
		case match[1] == "LD_LIBRARY_MASK":
			libraryMask = append(libraryMask, match[2])
		case match[1] == "SEARCH_DIRS_MASK":
			maskedDirs = append(maskedDirs, match[2])
		default:
			searchDirs = append(searchDirs, match[2])
		}
	}

	found := &search{
		root:       root,
		masks:      map[string]struct{}{},
		binDirs:    append([]string{"/bin", "/usr/bin"}, programDirs(root)...),
		libDirs:    libraryDirs(root),
		maskedDirs: nil,
	}

	extra := globList(root, strings.Join(searchDirs, " "))
	found.binDirs = append(found.binDirs, extra...)
	found.libDirs = append(found.libDirs, extra...)

	// The kernel modules load no libraries.
	modules := []string{"/lib/modules", "/lib32/modules", "/lib64/modules"}
	for _, dir := range append(globList(root, strings.Join(maskedDirs, " ")), modules...) {
		found.masks[dir] = struct{}{}
		found.maskedDirs = append(found.maskedDirs, root.RealDir(dir))
	}

	for name := range strings.FieldsSeq(strings.Join(libraryMask, " ")) {
		found.masks[name] = struct{}{}
	}

	return found
}

// masked tells whether name, a path, a file name or a library, is left out.
func (s *search) masked(name string) bool {
	_, masked := s.masks[name]

	return masked
}

// maskedFile tells whether the real path of a file is left out, by its own path or by a directory above it.
func (s *search) maskedFile(resolved string) bool {
	return s.masked(resolved) ||
		slices.ContainsFunc(s.maskedDirs, func(dir string) bool { return fsroot.Within(resolved, dir) })
}

// settings are the lines of the files of ConfDir that are not comments.
func settings(root *fsroot.Root) []string {
	entries, err := root.ReadDir(ConfDir)
	if err != nil {
		return nil
	}

	var lines []string

	for _, entry := range entries {
		data, err := root.ReadFile(path.Join(ConfDir, entry.Name()))
		if err != nil {
			continue
		}

		for line := range strings.Lines(string(data)) {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "#") {
				lines = append(lines, line)
			}
		}
	}

	return lines
}

// programDirs are the directories of PATH and ROOTPATH in /etc/profile.env.
func programDirs(root *fsroot.Root) []string {
	data, err := root.ReadFile(profileEnv)
	if err != nil {
		return nil
	}

	var dirs []string

	for line := range strings.Lines(string(data)) {
		match := searchPath.FindStringSubmatch(strings.TrimSpace(line))
		if match != nil {
			dirs = append(dirs, strings.FieldsFunc(match[1], func(r rune) bool { return r == ':' })...)
		}
	}

	return dirs
}

// libraryDirs are the directories of /etc/ld.so.conf and of the files that it includes, which may be patterns.
func libraryDirs(root *fsroot.Root) []string {
	var dirs []string

	read := map[string]bool{}

	pending := []string{ldSoConf}
	for index := 0; index < len(pending); index++ {
		conf := pending[index]
		if !read[conf] {
			read[conf] = true
			named, included := readLdSoConf(root, conf)
			dirs, pending = append(dirs, named...), append(pending, included...)
		}
	}

	return dirs
}

// readLdSoConf reads the directories that the file conf of ld.so.conf names, and the files that it includes.
func readLdSoConf(root *fsroot.Root, conf string) ([]string, []string) {
	data, err := root.ReadFile(conf)
	if err != nil {
		return nil, nil
	}

	var dirs, included []string

	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)

		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "include"):
			for _, pattern := range strings.Fields(line)[1:] {
				if !path.IsAbs(pattern) {
					pattern = path.Join(path.Dir(conf), pattern)
				}

				included = append(included, glob(root, pattern)...)
			}
		default:
			dirs = append(dirs, line)
		}
	}

	return dirs, included
}

// globList are the paths that the patterns of list, separated by blanks, name, up to "-*".
func globList(root *fsroot.Root, list string) []string {
	var found []string

	for pattern := range strings.FieldsSeq(list) {
		if pattern == allDirs {
			break
		}

		found = append(found, glob(root, pattern)...)
	}

	return found
}

// glob are the paths of the tree that pattern names, as the shell finds them: a wildcard matches no name that
// starts with a dot unless the pattern does too.
func glob(root *fsroot.Root, pattern string) []string {
	found := []string{"/"}

	for name := range strings.SplitSeq(strings.Trim(path.Clean(pattern), "/"), "/") {
		if name == "" {
			break
		}

		var next []string

		for _, dir := range found {
			if !strings.ContainsAny(name, `*?[\`) {
				next = append(next, path.Join(dir, name))

				continue
			}

			next = append(next, matching(root, dir, name)...)
		}

		found = next
	}

	return slices.DeleteFunc(found, func(name string) bool {
		_, err := root.Lstat(name)

		return err != nil
	})
}

// matching are the paths of the entries of dir whose names match pattern.
func matching(root *fsroot.Root, dir, pattern string) []string {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var found []string

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") {
			continue
		}

		matched, err := path.Match(pattern, name)
		if err == nil && matched {
			found = append(found, path.Join(dir, name))
		}
	}

	return found
}

// follow is what name, an entry of a directory, is, following a link: nil for a link that leads nowhere.
func (s *search) follow(name string, entry fs.DirEntry) (fs.FileInfo, bool) {
	link := entry.Type()&fs.ModeSymlink != 0
	if !link {
		info, err := entry.Info()
		if err != nil {
			return nil, false
		}

		return info, false
	}

	resolved, err := s.root.Realpath(name)
	if err != nil {
		return nil, true
	}

	info, err := s.root.Lstat(resolved)
	if err != nil {
		return nil, true
	}

	return info, true
}
