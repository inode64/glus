package config

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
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
	// joins into one entry.
	order, first int
}

// depIndex finds the entries whose atoms match a package.
type depIndex struct {
	byCP map[string][]entry
	// wild are the entries whose atoms have wildcards, which any package may match.
	wild []entry
}

// listDir lists the files of a configuration directory, below it too, in name order, without hidden files and
// editor backups, as Portage does.
func listDir(root *fsroot.Root, dir string) []string {
	entries, err := root.ReadDir(dir)
	if err != nil {
		return nil
	}

	var files []string

	for _, item := range entries {
		name := item.Name()
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
			continue
		}

		if item.IsDir() {
			files = append(files, listDir(root, path.Join(dir, name))...)
		} else {
			files = append(files, path.Join(dir, name))
		}
	}

	return files
}

// readLines reads a list file, or the files of a directory, as Portage's grabfile does: words up to a comment,
// joined by single spaces, without empty lines. A missing file has no lines.
func readLines(root *fsroot.Root, name string) []line {
	info, err := root.Lstat(name)
	if err != nil {
		return nil
	}

	files := []string{name}
	if info.IsDir() {
		files = listDir(root, name)
	}

	var lines []line

	for _, file := range files {
		content, readErr := root.ReadFile(file)
		if readErr != nil {
			continue
		}

		number := 0

		for text := range strings.Lines(string(content)) {
			number++

			if words := withoutComment(text); words != "" {
				lines = append(lines, line{text: words, source: file, number: number})
			}
		}
	}

	return lines
}

// withoutComment are the words of a line up to a comment, joined by single spaces.
func withoutComment(text string) string {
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
			case item.text == "-*":
				stacked = nil
			case strings.HasPrefix(item.text, "-"):
				removed := item.text[1:]
				stacked = deleteLines(stacked, func(kept line) bool {
					return kept.text == removed ||
						(ignoreRepo && !strings.Contains(removed, "::") && withoutRepo(kept.text) == removed)
				})
			case !containsLine(stacked, item.text):
				stacked = append(stacked, item)
			}
		}
	}

	return stacked
}

func deleteLines(lines []line, drop func(line) bool) []line {
	kept := lines[:0]

	for _, item := range lines {
		if !drop(item) {
			kept = append(kept, item)
		}
	}

	return kept
}

func containsLine(lines []line, text string) bool {
	for _, item := range lines {
		if item.text == text {
			return true
		}
	}

	return false
}

func withoutRepo(text string) string {
	before, _, _ := strings.Cut(text, "::")

	return before
}

// newIndex parses the atom at the start of each line; the rest of the line are its values. Lines whose atom does
// not parse are reported through bad and skipped, as Portage warns and goes on.
func newIndex(lines []line, wildcards bool, bad func(line, error)) *depIndex {
	index := &depIndex{byCP: map[string][]entry{}, wild: nil}
	firsts := map[string]int{}

	for order, item := range lines {
		words := strings.Fields(item.text)

		dep, err := atom.ParseDep(words[0], atom.DepOptions{Wildcards: wildcards, Blockers: false})
		if err != nil {
			bad(item, err)

			continue
		}

		first, seen := firsts[words[0]]
		if !seen {
			first = order
			firsts[words[0]] = order
		}

		parsed := entry{source: item.source, values: words[1:], dep: dep, order: order, first: first}
		if dep.Wildcard {
			index.wild = append(index.wild, parsed)
		} else {
			index.byCP[dep.CP()] = append(index.byCP[dep.CP()], parsed)
		}
	}

	return index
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
		return cmp.Compare(later.first, earlier.first)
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
		case dep.Op == atom.OpGlob:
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
	case atom.OpNone:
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

// incremental applies tokens as an incremental variable: "-*" clears, "-token" removes, "token" adds.
func incremental(tokens []string) []string {
	var result []string

	for _, token := range tokens {
		switch {
		case token == "-*":
			result = nil
		case strings.HasPrefix(token, "-"):
			result = deleteString(result, token[1:])
		default:
			result = append(deleteString(result, token), token)
		}
	}

	return result
}

func deleteString(list []string, value string) []string {
	kept := list[:0]

	for _, item := range list {
		if item != value {
			kept = append(kept, item)
		}
	}

	return kept
}
