package lostfiles

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
)

const (
	tmpfilesSuffix = ".conf"
	// noPackage marks a tmpfiles.d file that no installed package records.
	noPackage = pkgdb.SeveralPackages - 1
	// tmpfilesFields are the type and the path, the leading fields of a tmpfiles.d line.
	tmpfilesFields = 2
	// tmpfilesArgument is the last field, which may hold spaces, and factoryDir what a line without it copies from.
	tmpfilesArgument = 7
	factoryDir       = "/usr/share/factory"
	// parentPrefix starts the reason of a directory that is only expected above an entry.
	parentPrefix = "parent of "
)

// packageConfig is the file that systemd reads for one name, as a tmpfiles.d file or a unit, and the package that
// records a file of that name.
type packageConfig struct {
	name string
	pkg  int
}

// tmpfilesEntry is a path that a line of a tmpfiles.d file creates.
type tmpfilesEntry struct {
	name string
	// source is what a line of type C copies to name, or empty.
	source string
	line   int
	kind   byte
}

// tmpfilesDir is a directory that tmpfiles.d entries create.
type tmpfilesDir struct {
	reason string
	pkg    int
	// shared is set when entries of several packages create the directory.
	shared bool
}

// tmpfilesDirs are the configuration directories of systemd-tmpfiles by priority: a file replaces those of the same
// name in later directories. /run/tmpfiles.d is left out, since the running system generates what it holds.
func tmpfilesDirs() []string {
	return []string{"/etc/tmpfiles.d", "/usr/local/lib/tmpfiles.d", "/usr/lib/tmpfiles.d", "/lib/tmpfiles.d"}
}

// noteTmpfiles expects what the tmpfiles.d entries of installed packages create, and under systemd the directories
// that their units ask for, with the directories above them. A directory they create below StatePrefixes holds the
// program's data, as a state directory does, unless entries of another package create it too or another package
// records it.
func (s *Scanner) noteTmpfiles() {
	dirs := map[string]*tmpfilesDir{}

	for _, config := range s.packageConfigs(tmpfilesDirs(), tmpfilesSuffix) {
		owner := s.index.Packages()[config.pkg]
		if isSystemd(owner.Name) && s.info.Init != initSystemd {
			continue
		}

		entries, err := readTmpfiles(s.cfg.Root, config.name)
		s.noteUnreadable(config.name, err)

		for _, entry := range entries {
			reason := "tmpfiles.d " + config.name + ":" + strconv.Itoa(entry.line) + " of " + owner.String()
			s.noteTmpfilesEntry(entry, config.pkg, reason, dirs)
		}
	}

	if s.info.Init == initSystemd {
		s.noteUnits(dirs)
	}

	for dir, fact := range dirs {
		recorder, recorded := s.index.Lookup(dir)
		if !fact.shared && underStatePrefix(dir) && (!recorded || recorder.Package == fact.pkg) {
			s.notePrunedDir(dir, fact.reason)
		}
	}
}

// packageConfigs are the files with suffix that systemd reads from dirs, by priority, for the names that installed
// packages record, sorted by name. A file the administrator puts in /etc replaces the package's, so a link to
// /dev/null masks it.
func (s *Scanner) packageConfigs(dirs []string, suffix string) []packageConfig {
	byName := map[string]*packageConfig{}
	seenDirs := map[string]struct{}{}

	for _, dir := range dirs {
		resolved, err := s.cfg.Root.Realpath(dir)
		s.noteUnreadable(dir, err)

		if _, seen := seenDirs[resolved]; err == nil && !seen {
			seenDirs[resolved] = struct{}{}
			s.addConfigDir(resolved, suffix, byName)
		}
	}

	configs := make([]packageConfig, 0, len(byName))

	for _, config := range byName {
		if config.pkg == noPackage {
			continue
		}

		resolved, err := s.cfg.Root.Realpath(config.name)
		s.noteUnreadable(config.name, err)

		if err == nil {
			configs = append(configs, packageConfig{name: resolved, pkg: config.pkg})
		}
	}

	slices.SortFunc(configs, func(a, b packageConfig) int { return strings.Compare(a.name, b.name) })

	return configs
}

// addConfigDir adds the files with suffix of one configuration directory that no earlier directory has, and the
// packages that record files of their names.
func (s *Scanner) addConfigDir(dir, suffix string, byName map[string]*packageConfig) {
	entries, err := s.cfg.Root.ReadDir(dir)
	s.noteUnreadable(dir, err)

	for _, entry := range entries {
		base := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(base, suffix) {
			continue
		}

		config, found := byName[base]
		if !found {
			config = &packageConfig{name: path.Join(dir, base), pkg: noPackage}
			byName[base] = config
		}

		owner, recorded := s.index.Lookup(path.Join(dir, base))
		if config.pkg == noPackage && recorded && owner.Package >= 0 && owner.Flags&(pkgdb.FlagObj|pkgdb.FlagSym) != 0 {
			config.pkg = owner.Package
		}
	}
}

// readTmpfiles returns what the lines of a tmpfiles.d file create.
func readTmpfiles(root *fsroot.Root, name string) ([]tmpfilesEntry, error) {
	var entries []tmpfilesEntry

	err := eachLine(root, name, func(number int, text string) {
		kind, created, creates := parseTmpfilesLine(text)
		if creates {
			entries = append(entries, tmpfilesEntry{
				name: created, source: copiedFrom(kind, text, created), line: number, kind: kind,
			})
		}
	})
	if err != nil {
		return nil, err
	}

	return entries, nil
}

// noteTmpfilesEntry expects what an entry of the package pkg creates, and collects the directories it creates.
func (s *Scanner) noteTmpfilesEntry(entry tmpfilesEntry, pkg int, reason string, dirs map[string]*tmpfilesDir) {
	if !isTmpfilesDir(entry.kind) {
		created := pkgdb.Canonical(s.cfg.Root, entry.name)
		s.noteExpected(created, reason)

		if entry.source != "" {
			s.noteCopied(entry.source, created, reason)
		}

		return
	}

	dir := s.cfg.Root.RealDir(entry.name)
	s.noteExpected(dir, reason)

	fact, found := dirs[dir]
	if !found {
		dirs[dir] = &tmpfilesDir{reason: reason, pkg: pkg, shared: false}
	} else if fact.pkg != pkg {
		fact.shared = true
	}
}

// noteCopied expects below created what the directory source holds, which a line of type C copies whole.
func (s *Scanner) noteCopied(source, created, reason string) {
	entries, err := readDirPresent(s.cfg.Root, source)
	s.noteUnreadable(source, err)

	for _, entry := range entries {
		name := path.Join(created, entry.Name())
		s.noteExpected(name, reason)

		if entry.IsDir() {
			s.noteCopied(path.Join(source, entry.Name()), name, reason)
		}
	}
}

// noteExpected makes a scan take name and the directories above it as recorded. An entry for a path explains it
// better than one below it, whatever the order of the files.
func (s *Scanner) noteExpected(name, reason string) {
	if previous, noted := s.known[name]; !noted || strings.HasPrefix(previous, parentPrefix) {
		s.known[name] = reason
	}

	for dir := path.Dir(name); dir != "/"; dir = path.Dir(dir) {
		if _, noted := s.known[dir]; !noted {
			s.known[dir] = parentPrefix + name + ", " + reason
		}
	}
}

// parseTmpfilesLine returns the type and the path of a tmpfiles.d line whose type creates that path. Lines that only
// change, clean or remove existing paths, quoted or escaped paths and specifiers that depend on the running machine
// yield nothing.
func parseTmpfilesLine(line string) (byte, string, bool) {
	fields := strings.Fields(line)
	if len(fields) < tmpfilesFields || strings.HasPrefix(fields[0], "#") {
		return 0, "", false
	}

	// The type is a letter; the characters after it are modifiers, such as "!" for boot only.
	kind := fields[0][0]
	if !strings.ContainsRune("dDvqQfFLpcbC", rune(kind)) || strings.ContainsAny(fields[1], `"'\`) {
		return 0, "", false
	}

	name, expanded := expandSpecifiers(fields[1])
	if !expanded || !strings.HasPrefix(name, "/") {
		return 0, "", false
	}

	return kind, path.Clean(name), true
}

// copiedFrom is what a line of type C copies to name: its argument, or else the factory settings for name. It is empty
// for the other types and for an argument that is quoted or that has specifiers of the running machine.
func copiedFrom(kind byte, line, name string) string {
	if kind != 'C' {
		return ""
	}

	fields := strings.Fields(line)
	if len(fields) < tmpfilesArgument || fields[tmpfilesArgument-1] == "-" {
		return factoryDir + name
	}

	source, expanded := expandSpecifiers(strings.Join(fields[tmpfilesArgument-1:], " "))
	if !expanded || !strings.HasPrefix(source, "/") {
		return ""
	}

	return source
}

func isTmpfilesDir(kind byte) bool {
	return strings.ContainsRune("dDvqQ", rune(kind))
}

// expandSpecifiers expands the specifiers of the system directories, as systemd-tmpfiles --system does.
func expandSpecifiers(name string) (string, bool) {
	if !strings.Contains(name, "%") {
		return name, true
	}

	expanded := make([]byte, 0, len(name))

	for position := 0; position < len(name); position++ {
		if name[position] != '%' {
			expanded = append(expanded, name[position])

			continue
		}

		position++
		if position == len(name) {
			return "", false
		}

		value := specifier(name[position])
		if value == "" {
			return "", false
		}

		expanded = append(expanded, value...)
	}

	return string(expanded), true
}

// specifier is the value of a specifier of a system directory, or empty for one that depends on the machine, such
// as %m, the machine id.
func specifier(letter byte) string {
	switch letter {
	case '%':
		return "%"
	case 'C':
		return cacheDir
	case 'E':
		return etcDir
	case 'L':
		return logDir
	case 'S':
		return stateDir
	case 'T':
		return "/tmp"
	case 'V':
		return "/var/tmp"
	case 't':
		return "/run"
	default:
		return ""
	}
}
