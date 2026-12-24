package config

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/conffile"
)

// line is a line of a list file such as package.mask, with the file it comes from and its number there.
type line struct {
	text   string
	source string
	number int
}

// entry is an atom of a package file with the values that follow it on its line, such as keywords.
type entry struct {
	source string
	values []string
	dep    atom.Dep
	// order is the position of the line, and first that of the first line with the same atom, which Portage
	// joins into one entry. group is that of the first line with the same category and package name: Portage keeps
	// the atoms of each together.
	order, first, group int
}

// depIndex finds the entries whose atoms match a package.
type depIndex struct {
	byCP map[string][]entry
	// wild are the entries whose atoms have wildcards, which any package may match.
	wild []entry
}

// readLines reads a list file, or the files of a directory, as Portage's grabfile does: words up to a comment,
// joined by single spaces, without empty lines. A missing file has no lines, nor one that cannot be read.
func readLines(root *fsroot.Root, name string) []line {
	return readLinesWith(root, name, nil)
}

// readLinesWith is readLines with the content of a file in overrides, by its name, in place of what it holds.
func readLinesWith(root *fsroot.Root, name string, overrides map[string]string) []line {
	var lines []line

	for file, err := range conffile.Files(root, name) {
		if err != nil {
			continue
		}

		content, found := overrides[file]
		if !found {
			read, readErr := root.ReadFile(file)
			if readErr != nil {
				continue
			}

			content = string(read)
		}

		lines = append(lines, contentLines(file, content)...)
	}

	return lines
}

// contentLines are the lines of content, the file source, as readLines reads them.
func contentLines(source, content string) []line {
	var lines []line

	number := 0

	for text := range strings.Lines(content) {
		number++

		if words := WithoutComment(text); words != "" {
			lines = append(lines, line{text: words, source: source, number: number})
		}
	}

	return lines
}

// WithoutComment are the words of a line up to a comment, joined by single spaces. As for Portage, a comment is a word
// that starts with #: a # within a word is part of it.
func WithoutComment(text string) string {
	var words []string

	for word := range strings.FieldsSeq(text) {
		if strings.HasPrefix(word, "#") {
			break
		}

		words = append(words, word)
	}

	return strings.Join(words, " ")
}

// stack joins incremental lists as Portage's stack_lists does: "-*" drops what came before, "-item" drops an
// item, and an item already present is not added again. With ignoreRepo, "-atom" also drops "atom::repo", but
// "-atom::repo" drops that one alone.
func stack(lists [][]line, ignoreRepo bool) []line {
	var stacked []line

	for _, list := range lists {
		for _, item := range list {
			switch {
			case item.text == resetToken:
				stacked = nil
			case strings.HasPrefix(item.text, "-"):
				removed := item.text[1:]
				stacked = slices.DeleteFunc(stacked, func(kept line) bool {
					return kept.text == removed ||
						(ignoreRepo && !strings.Contains(removed, "::") && withoutRepo(kept.text) == removed)
				})
			case !slices.ContainsFunc(stacked, func(kept line) bool { return kept.text == item.text }):
				stacked = append(stacked, item)
			}
		}
	}

	return stacked
}

// stackMasks is stack for package.mask and package.unmask, where "-*" is no atom and Portage skips it.
func stackMasks(lists [][]line, ignoreRepo bool) []line {
	atoms := slices.DeleteFunc(slices.Concat(lists...), func(item line) bool { return item.text == resetToken })

	return stack([][]line{atoms}, ignoreRepo)
}

func withoutRepo(text string) string {
	before, _, _ := strings.Cut(text, "::")

	return before
}

// syntax is how a package file of Portage holds the atom of a line, as its grabfile_package and grabdict_package
// read it.
type syntax struct {
	// whole tells that the atom is the whole line, as in package.mask and package.unmask; else it is the first word,
	// and the values follow it.
	whole bool
	// noUse tells that the atom may not hold USE dependencies, as in package.use and package.accept_keywords.
	noUse bool
	// build tells that the version of the atom may end in the build of a binary package, "=cat/pkg-1.0-3", as in
	// the files of /etc/portage but package.license.
	build bool
}

var (
	errAtoms   = errors.New("it holds more than one atom")
	errUseDeps = errors.New("its atom holds USE dependencies, which this file does not take")
	errBuilds  = errors.New("its atom names a build of a binary package, which this file does not take")
	// errBuild is a line whose atom takes one build of a binary package with "=": no ebuild nor installed package
	// is one, so it applies to none of them, and Portage takes it.
	errBuild = errors.New("its atom takes a build of a binary package alone")
)

// parseLine parses the atom of the line text of a file of form, and returns it with the values that follow it.
func parseLine(text string, wildcards bool, form syntax) (atom.Dep, []string, error) {
	words := strings.Fields(text)

	switch {
	case form.whole && len(words) > 1:
		return atom.Dep{}, nil, errAtoms
	case form.noUse && strings.Contains(words[0], "["):
		return atom.Dep{}, nil, errUseDeps
	}

	opts := atom.DepOptions{Wildcards: wildcards, Blockers: false}

	dep, err := atom.ParseDep(words[0], opts)
	if err != nil {
		dep, err = parseBuild(words[0], opts, form.build, err)
		if err != nil {
			return atom.Dep{}, nil, err
		}
	}

	return dep, words[1:], nil
}

// parseBuild parses word as an atom whose version ends in the build of a binary package, as Portage's Atom does:
// "=cat/pkg-1.0-3" takes the third build of cat/pkg-1.0 alone, and the other operators leave the build aside. It
// returns failed, the error of word as a plain atom, when word is not such an atom.
func parseBuild(word string, opts atom.DepOptions, allowed bool, failed error) (atom.Dep, error) {
	end := len(word)
	if suffix := strings.IndexAny(word, ":["); suffix >= 0 {
		end = suffix
	}

	version, build, found := strings.CutLast(word[:end], "-")
	if !found || build == "" || strings.Trim(build, "0123456789") != "" || len(build) > 1 && build[0] == '0' {
		return atom.Dep{}, failed
	}

	dep, err := atom.ParseDep(version+word[end:], opts)

	switch {
	case err != nil || dep.Op == atom.OpNone:
		return atom.Dep{}, failed
	case !allowed:
		return atom.Dep{}, errBuilds
	case dep.Op == atom.OpEqual:
		return atom.Dep{}, errBuild
	}

	dep.Text = word

	return dep, nil
}

// newIndex parses the atom of each line of a file of form; the rest of the line are its values. Lines whose atom
// does not parse are reported through bad and skipped, as Portage warns and goes on.
func newIndex(lines []line, wildcards bool, form syntax, bad func(line, error)) *depIndex {
	index := &depIndex{byCP: map[string][]entry{}, wild: nil}
	firsts, groups := map[string]int{}, map[string]int{}

	for order, item := range lines {
		dep, values, err := parseLine(item.text, wildcards, form)
		if errors.Is(err, errBuild) {
			continue
		}

		if err != nil {
			bad(item, err)

			continue
		}

		parsed := entry{
			source: item.source, values: values, dep: dep, order: order,
			first: firstOf(firsts, strings.Fields(item.text)[0], order), group: firstOf(groups, dep.CP(), order),
		}
		if dep.Wildcard {
			index.wild = append(index.wild, parsed)
		} else {
			index.byCP[dep.CP()] = append(index.byCP[dep.CP()], parsed)
		}
	}

	return index
}

// firstOf is the order kept in firsts for key, which is order when key has none.
func firstOf(firsts map[string]int, key string, order int) int {
	if _, seen := firsts[key]; !seen {
		firsts[key] = order
	}

	return firsts[key]
}

// matching are the entries whose atoms match pkg, those without wildcards first, each group in file order.
func (x *depIndex) matching(pkg atom.Match) []entry {
	var found []entry

	for _, candidate := range x.byCP[pkg.CPV.CP()] {
		if candidate.dep.Matches(pkg) {
			found = append(found, candidate)
		}
	}

	for _, candidate := range x.wild {
		if candidate.dep.Matches(pkg) {
			found = append(found, candidate)
		}
	}

	return found
}

// bySpecificity are the entries that match pkg from the least specific atom to the most, as Portage's
// ordered_by_atom_specificity applies package.accept_keywords and package.license, so that a specific line
// overrides a general one wherever each is written.
func (x *depIndex) bySpecificity(pkg atom.Match) []entry {
	found := x.matching(pkg)

	slices.SortStableFunc(found, func(earlier, later entry) int {
		rank, laterRank := specificity(earlier.dep), specificity(later.dep)

		switch {
		case rank != laterRank:
			return cmp.Compare(rank, laterRank)
		case earlier.first == later.first:
			return cmp.Compare(earlier.order, later.order)
		case rank == rangeRank:
			if closer := closerVersion(pkg, earlier.dep, later.dep); closer != 0 {
				return closer
			}
		}

		// Portage takes the first written of equal atoms as the most specific, so it comes last.
		return cmp.Or(cmp.Compare(later.group, earlier.group), cmp.Compare(later.first, earlier.first))
	})

	return found
}

// The specificity of atoms, as Portage's best_match_to_list ranks them: those with wildcards below the others.
const (
	wildRank = iota - 2
	wildSlotRank
	wildGlobRank
	nameRank
	rangeRank
	slotRank
	globRank
	tildeRank
	equalRank
)

// specificity ranks an atom: "=", "~", "=*", a slot, "<", "<=", ">=" or ">", a bare name, and with wildcards "=*",
// a slot or neither.
func specificity(dep atom.Dep) int {
	if dep.Wildcard {
		switch {
		case dep.Op == atom.OpGlob || dep.Op == atom.OpContains:
			return wildGlobRank
		case dep.Slot != "":
			return wildSlotRank
		default:
			return wildRank
		}
	}

	rank := nameRank

	switch dep.Op {
	case atom.OpEqual:
		rank = equalRank
	case atom.OpTilde:
		rank = tildeRank
	case atom.OpGlob:
		rank = globRank
	case atom.OpLess, atom.OpLessEqual, atom.OpGreaterEqual, atom.OpGreater:
		rank = rangeRank
	// Only a wildcard atom, ranked above, has OpContains.
	case atom.OpNone, atom.OpContains:
	}

	if dep.Slot != "" {
		rank = max(rank, slotRank)
	}

	return rank
}

// closerVersion orders two range atoms by how close their versions are to the package's, the closer last, when
// the package's version is not between them; Portage leaves that case, and equal versions, to the order written.
func closerVersion(pkg atom.Match, first, second atom.Dep) int {
	order := atom.CompareVersions(first.Version, second.Version)
	version := pkg.CPV.VR()

	switch {
	case order == 0:
		return 0
	case atom.CompareVersions(version, first.Version) >= 0 && atom.CompareVersions(version, second.Version) >= 0:
		return order
	case atom.CompareVersions(version, first.Version) <= 0 && atom.CompareVersions(version, second.Version) <= 0:
		return -order
	default:
		return 0
	}
}

// incremental applies tokens as an incremental variable: "-*" clears, "-token" removes, "token" adds. What it keeps
// is in the order it was last added.
func incremental(tokens []string) []string {
	start := 0

	for index, token := range slices.Backward(tokens) {
		if token == resetToken {
			start = index + 1

			break
		}
	}

	added := map[string]int{}

	for index, token := range tokens {
		if index < start {
			continue
		}

		if name, minus := strings.CutPrefix(token, "-"); minus {
			delete(added, name)
		} else {
			added[token] = index
		}
	}

	if len(added) == 0 {
		return nil
	}

	result := make([]string, 0, len(added))

	for index, token := range tokens {
		if at, kept := added[token]; kept && at == index {
			result = append(result, token)
		}
	}

	return result
}

func deleteString(list []string, value string) []string {
	return slices.DeleteFunc(list, func(item string) bool { return item == value })
}
