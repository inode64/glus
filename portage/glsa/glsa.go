// Package glsa reads the Gentoo Linux Security Advisories that the main repository ships in metadata/glsa, and
// tells which package versions they affect, as glsa-check of Portage does.
package glsa

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/portage/atom"
)

// Dir is the directory of a repository that holds its advisories.
const Dir = "metadata/glsa"

const (
	filePrefix = "glsa-"
	fileSuffix = ".xml"
	anyArch    = "*"
	// revisionPrefix starts the ranges that compare the revisions of one version alone.
	revisionPrefix = "r"
)

// ErrInvalid reports an advisory that does not follow the format of GLSAs.
var ErrInvalid = errors.New("invalid advisory")

var errRange = errors.New("unknown range")

// Advisory is a GLSA.
type Advisory struct {
	// ID is the number of the advisory, such as "202611-17".
	ID    string
	Title string
	// Synopsis sums up what is vulnerable and what an attacker could do, Announced is the day it was published,
	// and Bugs are the numbers of its bugs at bugs.gentoo.org.
	Synopsis  string
	Announced string
	Bugs      []string
	// Packages are the packages it affects, one entry for each set of architectures.
	Packages []Package
}

// Package is a package that an advisory affects, on some architectures.
type Package struct {
	// Name is the category and name of the package.
	Name string
	// Arches are the architectures the entry is for; "*" stands for every one.
	Arches []string
	// Vulnerable and Unaffected are the ranges of versions that the advisory affects and that it does not: a version
	// is vulnerable when it is in a vulnerable range and in no unaffected one.
	Vulnerable []Range
	Unaffected []Range
}

// Range is a range of versions of a package, such as ">= 4.2.1", optionally of one slot.
type Range struct {
	// revisionOp is the comparison of revisions of the ranges "rlt", "rle", "rgt" and "rge", which only hold the
	// revisions of the version of dep; empty for the other ranges.
	revisionOp string
	dep        atom.Dep
	revision   int
}

type xmlAdvisory struct {
	ID        string       `xml:"id,attr"`
	Title     string       `xml:"title"`
	Synopsis  string       `xml:"synopsis"`
	Announced string       `xml:"announced"`
	Bugs      []string     `xml:"bug"`
	Packages  []xmlPackage `xml:"affected>package"`
}

type xmlPackage struct {
	Name       string     `xml:"name,attr"`
	Arch       string     `xml:"arch,attr"`
	Vulnerable []xmlRange `xml:"vulnerable"`
	Unaffected []xmlRange `xml:"unaffected"`
}

type xmlRange struct {
	Range   string `xml:"range,attr"`
	Slot    string `xml:"slot,attr"`
	Version string `xml:",chardata"`
}

// Load reads the advisories of dir, a directory of a tree such as the metadata/glsa of the main repository, sorted
// by ID, with an error for each file that could not be read.
func Load(root *fsroot.Root, dir string) ([]Advisory, []error) {
	return LoadContext(context.Background(), root, dir)
}

// LoadContext is Load with cancellation. It returns no partial list on cancellation.
func LoadContext(ctx context.Context, root *fsroot.Root, dir string) ([]Advisory, []error) {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return nil, []error{fmt.Errorf("read advisories: %w", err)}
	}

	// A shared tree can take a network round trip per file. Keep errors in directory order.
	type result struct {
		err      error
		advisory Advisory
	}

	results := make([]result, len(entries))

	parallel.Each(ctx, parallel.Readers, len(entries), func(index int) {
		entry := entries[index]

		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, filePrefix) || !strings.HasSuffix(name, fileSuffix) {
			return
		}

		results[index].advisory, results[index].err = loadFile(root, path.Join(dir, name))
	})

	err = ctx.Err()
	if err != nil {
		return nil, []error{fmt.Errorf("read advisories: %w", err)}
	}

	var (
		advisories []Advisory
		errs       []error
	)

	for _, read := range results {
		if read.err != nil {
			errs = append(errs, read.err)
		} else if read.advisory.ID != "" {
			advisories = append(advisories, read.advisory)
		}
	}

	slices.SortFunc(advisories, func(a, b Advisory) int { return strings.Compare(a.ID, b.ID) })

	return advisories, errs
}

func loadFile(root *fsroot.Root, name string) (Advisory, error) {
	file, err := root.Open(name)
	if err != nil {
		return Advisory{}, fmt.Errorf("read advisory: %w", err)
	}

	advisory, err := Parse(file)
	closeErr := file.Close()

	if err != nil {
		return Advisory{}, fmt.Errorf("%s: %w", name, err)
	}

	if closeErr != nil {
		return Advisory{}, fmt.Errorf("read advisory: %w", closeErr)
	}

	return advisory, nil
}

// Parse reads an advisory.
func Parse(reader io.Reader) (Advisory, error) {
	var parsed xmlAdvisory

	err := xml.NewDecoder(reader).Decode(&parsed)
	if err != nil {
		return Advisory{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if parsed.ID == "" {
		return Advisory{}, fmt.Errorf("%w: no id", ErrInvalid)
	}

	advisory := Advisory{
		ID: parsed.ID, Title: strings.Join(strings.Fields(parsed.Title), " "),
		Synopsis: strings.Join(strings.Fields(parsed.Synopsis), " "), Announced: strings.TrimSpace(parsed.Announced),
		Bugs: make([]string, 0, len(parsed.Bugs)), Packages: make([]Package, 0, len(parsed.Packages)),
	}

	for _, bug := range parsed.Bugs {
		if bug = strings.TrimSpace(bug); bug != "" {
			advisory.Bugs = append(advisory.Bugs, bug)
		}
	}

	for _, item := range parsed.Packages {
		pkg, err := parsePackage(item)
		if err != nil {
			return Advisory{}, fmt.Errorf("%w %s: %w", ErrInvalid, parsed.ID, err)
		}

		advisory.Packages = append(advisory.Packages, pkg)
	}

	return advisory, nil
}

func parsePackage(item xmlPackage) (Package, error) {
	_, _, err := atom.ParseCP(item.Name)
	if err != nil {
		return Package{}, fmt.Errorf("package %q: %w", item.Name, err)
	}

	pkg := Package{
		Name: item.Name, Arches: strings.Fields(item.Arch),
		Vulnerable: make([]Range, 0, len(item.Vulnerable)), Unaffected: make([]Range, 0, len(item.Unaffected)),
	}

	for _, ranges := range []struct {
		into *[]Range
		from []xmlRange
	}{{into: &pkg.Vulnerable, from: item.Vulnerable}, {into: &pkg.Unaffected, from: item.Unaffected}} {
		for _, text := range ranges.from {
			parsed, err := parseRange(item.Name, text)
			if err != nil {
				return Package{}, err
			}

			*ranges.into = append(*ranges.into, parsed)
		}
	}

	return pkg, nil
}

// parseRange turns a range of package name into an atom, as glsa-check does: ">=" for "ge", and "~" for the
// ranges on revisions, whose version holds the revision they compare.
func parseRange(name string, item xmlRange) (Range, error) {
	version := strings.TrimSpace(item.Version)
	isRevision := strings.HasPrefix(item.Range, revisionPrefix)

	operator, known := rangeOperator(item.Range)
	if !known {
		return Range{}, fmt.Errorf("%w %q of %s", errRange, item.Range, name)
	}

	parsed := Range{revisionOp: "", dep: atom.Dep{}, revision: 0}

	if isRevision {
		cpv, err := atom.ParseCPV(name + "-" + version)
		if err != nil {
			return Range{}, fmt.Errorf("range %s %s of %s: %w", item.Range, version, name, err)
		}

		parsed.revisionOp, parsed.revision = operator, revisionNumber(cpv.Revision)
		operator, version = "~", cpv.Version
	}

	text := operator + name + "-" + version
	if slot := strings.TrimSpace(item.Slot); slot != "" && slot != anyArch {
		text += ":" + slot
	}

	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return Range{}, fmt.Errorf("range %s %s of %s: %w", item.Range, version, name, err)
	}

	parsed.dep = dep

	return parsed, nil
}

// rangeOperator is the Portage atom operator for a GLSA range attribute. There is no "req".
func rangeOperator(kind string) (string, bool) {
	switch kind {
	case "lt", "rlt":
		return "<", true
	case "le", "rle":
		return "<=", true
	case "eq":
		return "=", true
	case "gt", "rgt":
		return ">", true
	case "ge", "rge":
		return ">=", true
	default:
		return "", false
	}
}

// revisionNumber is the number of a revision such as "r3", 0 for none.
func revisionNumber(revision string) int {
	number, err := strconv.Atoi(strings.TrimPrefix(revision, revisionPrefix))
	if err != nil {
		return 0
	}

	return number
}

// Matches reports whether the package version pkg is in the range.
func (r Range) Matches(pkg atom.Match) bool {
	if !r.dep.Matches(pkg) {
		return false
	}

	revision := revisionNumber(pkg.CPV.Revision)

	switch r.revisionOp {
	case "<":
		return revision < r.revision
	case "<=":
		return revision <= r.revision
	case ">":
		return revision > r.revision
	case ">=":
		return revision >= r.revision
	default:
		return true
	}
}

// For reports whether the entry concerns the architecture arch, such as "amd64".
func (p Package) For(arch string) bool {
	return slices.Contains(p.Arches, anyArch) || slices.Contains(p.Arches, arch)
}

// Affects reports whether the package version pkg is vulnerable: one of the package, in a vulnerable range and in
// no unaffected one.
func (p Package) Affects(pkg atom.Match) bool {
	if pkg.CPV.CP() != p.Name {
		return false
	}

	inRange := func(item Range) bool { return item.Matches(pkg) }

	return slices.ContainsFunc(p.Vulnerable, inRange) && !slices.ContainsFunc(p.Unaffected, inRange)
}

// Fixes reports whether the package version pkg is one that the advisory names unaffected.
func (p Package) Fixes(pkg atom.Match) bool {
	return pkg.CPV.CP() == p.Name &&
		slices.ContainsFunc(p.Unaffected, func(item Range) bool { return item.Matches(pkg) })
}
