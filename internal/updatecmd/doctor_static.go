package updatecmd

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

const (
	glibcPackage = "sys-libs/glibc"
	buildTimeVar = "BUILD_TIME"
	// glibcTunable is the name of a setting of glibc. Its table is part of the start code of every static program,
	// in the section tunablesSection.
	glibcTunable    = "glibc.malloc.arena_max"
	tunablesSection = ".data.rel.ro"
	// maxTunables bounds the section that is read: glibc and a small program take some KiB of it.
	maxTunables = 16 << 20
)

// staticLibc tells the packages with programs that hold a glibc of their own, linked statically, older than the
// installed one: its fixes reach the other programs with the library, but these only when they are built again.
func (d *doctor) staticLibc(ctx context.Context) finding {
	const name = "static-libc"

	database, installed, err := d.installedPackages(ctx)
	if err != nil {
		return unknown(name, err)
	}

	glibcs := vdb.ByCP(installed)[glibcPackage]
	if len(glibcs) == 0 {
		return found(name, stateSkipped, "no "+glibcPackage+" installed", "", nil)
	}

	var items, unread []string

	for _, pkg := range installed {
		if ctx.Err() != nil {
			return unknown(name, ctx.Err())
		}

		version, older := olderGlibc(database, pkg, glibcs[0])
		// Whoever built a prebuilt program linked it: building the package again changes nothing.
		if !older || database.Var(pkg, "QA_PREBUILT") != "" {
			continue
		}

		programs, err := d.staticPrograms(database.Var(pkg, "NEEDED.ELF.2"))
		if err != nil {
			unread = append(unread, err.Error())
		}

		if len(programs) > 0 {
			items = append(items, "="+pkg.CPV.String()+" ("+version+"): "+strings.Join(programs, " "))
		}
	}

	result := tally(name, "no program holds a glibc older than "+glibcs[0].CPV.VR(),
		"package holds a glibc older than "+glibcs[0].CPV.VR(), "packages hold a glibc older than "+glibcs[0].CPV.VR(),
		"emerge --oneshot --usepkg=n --getbinpkg=n them again", items)

	if len(unread) > 0 {
		return incomplete(result, "programs of "+cli.Plural(len(unread), "package", "packages")+
			" could not be read: "+unread[0])
	}

	return result
}

// olderGlibc tells whether pkg was built with an older glibc than the installed one, and words which. Portage adds to
// the RDEPEND of a package the glibc that it was built with, as ">=sys-libs/glibc-2.43-r8": of the atoms of glibc
// there, it is the newest. A package without any is of a Portage that did not, and only its date tells. glibc itself
// names the one before it, and its programs hold its own.
func olderGlibc(database *vdb.DB, pkg, glibc vdb.Package) (string, bool) {
	if pkg.CPV.CP() == glibcPackage {
		return "", false
	}

	built := ""

	for word := range strings.FieldsSeq(database.Var(pkg, "RDEPEND")) {
		if !strings.HasPrefix(word, ">="+glibcPackage+"-") {
			continue
		}

		dep, err := atom.ParseDep(word, atom.DepOptions{Wildcards: false, Blockers: false})
		if err == nil && (built == "" || atom.CompareVersions(dep.Version, built) > 0) {
			built = dep.Version
		}
	}

	if built != "" {
		return "glibc " + built, atom.CompareVersions(built, glibc.CPV.VR()) < 0
	}

	pkgTime, dated := database.Number(pkg, buildTimeVar)
	glibcTime, glibcDated := database.Number(glibc, buildTimeVar)

	return "an earlier glibc", dated && glibcDated && pkgTime < glibcTime
}

// staticPrograms are the programs of libraries, the NEEDED.ELF.2 of a package, that hold glibc. The error is that of
// the first one that could not be read.
func (d *doctor) staticPrograms(libraries string) ([]string, error) {
	// Each line is "machine;file;soname;runpath;needed,needed;ABI".
	const (
		fileField   = 1
		sonameField = 2
		neededField = 4
	)

	var (
		programs []string
		problem  error
	)

	for line := range strings.Lines(libraries) {
		fields := strings.Split(line, ";")
		if len(fields) <= neededField || fields[sonameField] != "" || fields[neededField] != "" {
			continue
		}

		name := path.Clean("/" + fields[fileField])

		holds, err := d.holdsGlibc(name)
		if err != nil && problem == nil {
			problem = fmt.Errorf("%s: %w", cli.Quote(name), err)
		}

		if holds {
			programs = append(programs, cli.Quote(name))
		}
	}

	return programs, problem
}

// holdsGlibc tells whether name is a program with glibc in it. Most of the files without libraries are something
// else, such as the modules of GRUB or firmware, which nobody can execute.
func (d *doctor) holdsGlibc(name string) (bool, error) {
	info, err := d.root.Stat(name)
	if fsroot.Absent(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("%w", err)
	}

	const executable = 0o111
	if !info.Mode().IsRegular() || info.Mode()&executable == 0 {
		return false, nil
	}

	file, err := d.root.Open(name)
	if err != nil {
		return false, fmt.Errorf("%w", err)
	}

	holds, err := hasTunables(file)

	return holds, errors.Join(err, file.Close())
}

// hasTunables tells whether the program in file holds the table of the tunables of glibc.
func hasTunables(file io.ReaderAt) (bool, error) {
	program, err := elf.NewFile(file)
	if err != nil {
		return false, fmt.Errorf("%w", err)
	}

	section := program.Section(tunablesSection)
	if section == nil || section.Type != elf.SHT_PROGBITS || section.Size > maxTunables {
		return false, nil
	}

	content, err := section.Data()
	if err != nil {
		return false, fmt.Errorf("%w", err)
	}

	return bytes.Contains(content, []byte(glibcTunable)), nil
}
