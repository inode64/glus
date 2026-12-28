package compilerplan

import (
	"bytes"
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

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

const (
	maxDebugBytes = 16 << 20
	// maxConstants bounds the constants of a program that are read for the marks of Rust.
	maxConstants = 256 << 20
	prebuiltVar  = "QA_PREBUILT"
	chostVar     = "CHOST"
	inheritedVar = "INHERITED"
	depends      = "DEPEND"
	buildDepends = "BDEPEND"
	neededVar    = "NEEDED.ELF.2"
	// clangPackage and oldClang are the package of Clang, by its name of now and by the one it had.
	clangPackage = "llvm-core/clang"
	oldClang     = "sys-devel/clang"
	// rustSource is in the constants of each program that holds Rust, stripped or not: the messages of its panics
	// name the files of its core library, wherever that was built.
	rustSource = "library/core/src/"
)

// compilerName takes the version from a variable too, as the functions of an ebuild write it.
var compilerName = regexp.MustCompile(`(?:^|-)(gcc|g\+\+|gfortran|clang\+\+|clang|flang)(?:-(?:[0-9.]+|\$\{\w+\}))?$`)

// compressedModule is a kernel module that USE=modules-compress leaves compressed: it is compiled, but holds no ELF
// header.
var compressedModule = regexp.MustCompile(`\.ko\.(?:gz|xz|zst)$`)

func inspect(ctx context.Context, root *fsroot.Root, database *vdb.DB, pkg vdb.Package) Record {
	var record Record

	record.Atom = exact(pkg)
	record.recipe = recipeLanguage(strings.Fields(database.Var(pkg, inheritedVar)))

	compilers := []string{"CC", "CXX", "FC", "F77"}

	env, err := database.Environment(pkg, append(slices.Clone(compilers), prebuiltVar, chostVar)...)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		record.problem(err)
	}

	prebuilt, err := prebuiltFiles(env[prebuiltVar])
	if err != nil {
		record.problem(err)
	}

	// A -bin recipe installs what its vendor compiled, whatever compiler make.conf or the profile name for any build.
	if !binaryRecipe(pkg) {
		record.addSaved(env, compilers)
	}

	dependencies := record.dependencies(database, pkg)
	record.addUses(pkg, dependencies, database.Var(pkg, neededVar))
	record.addLocalClang(database, pkg, dependencies[buildDepends])

	configured := len(record.Compilers) > 0

	skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return fmt.Errorf("compiler inventory: %w", ctxErr)
		}

		if entry.Type == pkgdb.Obj {
			record.file(root, entry.Path, configured, prebuilt)
		}

		return nil
	})
	if err != nil {
		record.problem(err)
	}

	if skipped > 0 {
		record.Problems = append(record.Problems, record.Atom+": malformed CONTENTS entries")
	}

	record.weigh()

	// The files of most packages keep no trace of their compiler once Portage strips them.
	if record.NativeFiles > 0 && len(record.Compilers) == 0 && !binaryRecipe(pkg) {
		record.addDefault(env, compilers)
	}

	record.classify()

	return record
}

// weigh takes away the CC of the configuration when the files tell that it built none of them: it is there for any
// build.
func (r *Record) weigh() {
	language := r.language()

	switch {
	case language != "":
		r.Compilers, r.Unknown = nil, r.MissingFiles > 0
		r.add(language, "every native file is of "+language+", which another C compiler does not change")
	// Only documents or fonts, for example.
	case r.files > 0 && r.NativeFiles+r.PrebuiltFiles+r.MissingFiles+len(r.Problems) == 0:
		r.Compilers = nil
	}
}

// recipeLanguage is Go or Rust when the eclasses of a recipe build with their tools and with no build system of C or
// C++, as git and clamav use besides Cargo: their programs hold Rust and are C all the same.
func recipeLanguage(eclasses []string) string {
	inherits := func(names ...string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return slices.Contains(eclasses, name) })
	}

	switch {
	case inherits("autotools", "cmake", "libtool", "linux-mod-r1", "meson", "qmake-utils", "scons-utils", "toolchain",
		"waf-utils"):
		return ""
	case inherits("cargo"):
		return rustFamily
	case inherits("go-env", "go-module", "golang-base", "golang-build", "golang-vcs"):
		return goFamily
	default:
		return ""
	}
}

// language is Go or Rust when only one of them built the native files of the package, or empty. The build
// information of Go is in the programs that Go links, but Rust may be a part of a program in another language: that a
// program is of Rust takes its recipe too. When the recipe declares every file prebuilt, as that of Go does to keep
// Portage from checking them, it is all there is.
func (r *Record) language() string {
	switch {
	case r.NativeFiles == 0 && r.PrebuiltFiles > 0:
		return r.recipe
	case r.NativeFiles > 0 && r.goFiles == r.NativeFiles:
		return goFamily
	case r.NativeFiles > 0 && r.rustFiles == r.NativeFiles:
		return rustFamily
	default:
		return ""
	}
}

// classify names the family of the package once all its evidence is in.
func (r *Record) classify() {
	slices.Sort(r.Compilers)

	switch len(r.Compilers) {
	case 0:
		r.Family, r.Unknown = unknown, true
	case 1:
		r.Family = r.Compilers[0]
	default:
		r.Family = "mixed"
	}
}

// prebuiltFiles matches the files that patterns, the QA_PREBUILT of an ebuild, declares prebuilt: whoever compiled
// them, it was not this system. Portage takes the patterns as regular expressions after it turns each "*" into ".*",
// so a "." is any character. The rest stays literal, for names such as "libstdc++.so".
func prebuiltFiles(patterns string) (*regexp.Regexp, error) {
	words := strings.Fields(patterns)
	for index, word := range words {
		words[index] = strings.NewReplacer(`\*`, ".*", `\.`, ".").
			Replace(regexp.QuoteMeta(strings.TrimPrefix(word, "/")))
	}

	// Without patterns the expression matches only the root directory, which is not a file.
	files, err := regexp.Compile("^/(?:" + strings.Join(words, "|") + ")$")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", prebuiltVar, err)
	}

	return files, nil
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

// addDefault adds the compiler of a package whose saved environment, env, sets none of the variables compilers: the
// ${CHOST}-gcc that toolchain-funcs.eclass and configure take then. A compiler set in make.conf, by the profile or
// by the ebuild would be in env. The evidence stays incomplete, because an ebuild may choose another compiler inside a
// phase, as those of the LLVM runtimes do: files that name Clang, and not GCC, in their .comment are not of the
// default. One that names both tells nothing, because the startup objects of the C library add GCC to any program.
func (r *Record) addDefault(env map[string]string, compilers []string) {
	saved := slices.ContainsFunc(compilers, func(key string) bool { return env[key] != "" })
	byClang := slices.ContainsFunc(r.Hints, func(hint string) bool { return producerFamily(hint) == Clang }) &&
		!slices.ContainsFunc(r.Hints, func(hint string) bool { return strings.HasPrefix(hint, "GCC: ") })

	if saved || byClang || env[chostVar] == "" {
		return
	}

	r.add(GCC, env[chostVar]+"-gcc (default, as the saved configuration sets no compiler)")
}

// addSaved adds the compilers that the saved environment, env, sets in the variables compilers.
func (r *Record) addSaved(env map[string]string, compilers []string) {
	for _, key := range compilers {
		family := savedCompiler(env[key])
		if family != "" {
			r.add(family, key+"="+env[key]+" (saved configuration)")
		}
	}
}

// addLocalClang adds Clang to a package whose phases take it in a local CC or CXX, as those of the LLVM runtimes do:
// the saved environment sets no compiler then, and the package would count as one of the default. The line may be
// within a condition that did not hold, so the package must also have needed Clang to build.
func (r *Record) addLocalClang(database *vdb.DB, pkg vdb.Package, needed atom.Node) {
	if len(r.Compilers) > 0 || !slices.ContainsFunc(needed.Leaves(), isClang) {
		return
	}

	values, err := database.Locals(pkg, "CC", "CXX")
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.problem(err)
		}

		return
	}

	for _, value := range values {
		if savedCompiler(value) == Clang {
			r.add(Clang, value+" (local to a phase of the ebuild, which needs Clang to build)")
		}
	}
}

// isClang tells whether text is a dependency on the package of Clang.
func isClang(text string) bool {
	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: false})

	return err == nil && slices.Contains([]string{clangPackage, oldClang}, dep.CP())
}

func (r *Record) problem(err error) { r.Problems = append(r.Problems, r.Atom+": "+err.Error()) }

func (r *Record) file(root *fsroot.Root, name string, configured bool, prebuilt *regexp.Regexp) {
	info, err := root.Lstat(name)

	switch {
	// A file that is gone gives no evidence, but it does not hide what the rest of the package tells: the sources of
	// a removed kernel or a deleted example of a configuration must not refuse the rebuild of everything else.
	case fsroot.Absent(err):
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

	r.files++

	if prebuilt.MatchString(name) {
		r.PrebuiltFiles++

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

	if string(magic[:]) == "!<arch>\n" || string(magic[:4]) == "BC\xc0\xde" || compressedModule.MatchString(name) {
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

	identified := r.addProducers(parsed)

	// FEATURES=splitdebug takes the debug information of a program to a file that repeats the headers of its sections
	// without their content. It tells the compiler, and it is not one more program.
	if text := parsed.Section(".text"); text != nil && text.Type == elf.SHT_NOBITS {
		r.NativeFiles--

		return
	}

	if parsed.Section(".go.buildinfo") != nil {
		r.goCompiler(file, configured)

		r.goFiles++

		identified = true
	}

	if r.recipe == rustFamily && r.holdsRust(parsed) {
		r.rustFiles++
	}

	if !identified && !configured {
		r.Unknown = true
	}
}

// addProducers adds the compilers that the debug information of file names, and tells whether there is one.
func (r *Record) addProducers(file *elf.File) bool {
	found := false

	for _, producer := range r.producers(file) {
		family := producerFamily(producer)
		if family != "" {
			r.add(family, "DW_AT_producer="+producer)

			found = true
		}
	}

	return found
}

// holdsRust tells whether the constants of file name the sources of the core library of Rust. A file of debug
// information names their section and does not hold it.
func (r *Record) holdsRust(file *elf.File) bool {
	section := file.Section(".rodata")
	if section == nil || section.Type == elf.SHT_NOBITS || section.Size > maxConstants {
		return false
	}

	data, err := section.Data()
	if err != nil {
		r.problem(fmt.Errorf("ELF .rodata: %w", err))

		return false
	}

	return bytes.Contains(data, []byte(rustSource))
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
			// The .debug_gdb_scripts of Rust has no content in a file of split debug information.
			if section.Size > maxDebugBytes || section.Type == elf.SHT_NOBITS {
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
		return rustFamily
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
