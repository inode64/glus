package atom

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Operator is the version operator of a dependency atom.
type Operator uint8

// strongBlocker is the length of "!!", the longest blocker prefix.
const strongBlocker = 2

// Version operators.
const (
	OpNone Operator = iota
	OpLess
	OpLessEqual
	OpEqual
	// OpGlob is "=" with a trailing "*": the version is a prefix of the package's.
	OpGlob
	// OpTilde is "~": the version, with any revision.
	OpTilde
	OpGreaterEqual
	OpGreater
	// OpContains is the "=*" of a wildcard atom with a version, "=CATEGORY/NAME-*WORD*", as portage(5) writes
	// =*/*-*9999*: the package's version, with its revision, holds WORD, which Version is.
	OpContains
)

// containsPattern is the category, the name and the word of a wildcard atom with a version, after its "=", as
// Portage's extended syntax takes it.
var containsPattern = regexp.MustCompile(`^([\w+*][\w+.*-]*)/([\w+*][\w+*-]*?)-\*(\w+)\*$`)

// wildcardPattern is the category and the name of any other wildcard atom, repoPattern the name of a repository and
// useDepPattern a USE dependency, as Portage's Atom takes them.
var (
	wildcardPattern = regexp.MustCompile(`^[\w+*][\w+.*-]*/[\w+*][\w+*-]*$`)
	repoPattern     = regexp.MustCompile(`^\w[\w-]*$`)
	useDepPattern   = regexp.MustCompile(`^(?:-?` + useFlag + `|!?` + useFlag + `[?=])$`)
)

// useFlag is the flag of a USE dependency with its default.
const useFlag = `[A-Za-z0-9][\w+@-]*(?:\(\+\)|\(-\))?`

// Dep is a package dependency specification, such as ">=dev-lang/python-3.12:3.12::gentoo", as the Package Manager
// Specification and Portage's configuration files write it. USE dependencies are accepted and ignored.
type Dep struct {
	Category string
	Name     string
	// Version is the version with its revision, such as "1.2-r1", when Op is not OpNone.
	Version string
	Slot    string
	SubSlot string
	Repo    string
	// Text is the atom as written.
	Text string
	Op   Operator
	// Blocker is set for "!atom" and "!!atom".
	Blocker bool
	// Wildcard is set when Category or Name holds "*", which only Portage's user configuration allows.
	Wildcard bool
}

// DepOptions select the extensions a dependency atom may use.
type DepOptions struct {
	// Wildcards allows "*" in the category and the name, as in "dev-lang/*".
	Wildcards bool
	// Blockers allows "!" and "!!".
	Blockers bool
}

// Match is what a dependency atom is matched against: a package version with its slot and repository.
type Match struct {
	Slot Slot
	Repo string
	CPV  CPV
}

// Match describes a version with no slot or repository, such as one that the merge log names, to match against.
func (c CPV) Match() Match {
	return Match{CPV: c, Slot: Slot{Main: "", Sub: ""}, Repo: ""}
}

// ParseDep parses a dependency atom.
func ParseDep(text string, opts DepOptions) (Dep, error) {
	dep := Dep{
		Category: "", Name: "", Version: "", Slot: "", SubSlot: "", Repo: "", Text: text, Op: OpNone,
		Blocker: false, Wildcard: false,
	}
	rest := text

	if trimmed := strings.TrimLeft(rest, "!"); trimmed != rest {
		if !opts.Blockers || len(rest)-len(trimmed) > strongBlocker {
			return Dep{}, fmt.Errorf("%w: blocker in atom %q", ErrInvalid, text)
		}

		dep.Blocker, rest = true, trimmed
	}

	// USE dependencies close the atom and do not change which packages match.
	rest, use, hasUse := strings.Cut(rest, "[")
	if hasUse && !validUseDeps(use) {
		return Dep{}, fmt.Errorf("%w: USE dependencies in atom %q", ErrInvalid, text)
	}

	if before, repo, found := strings.Cut(rest, "::"); found {
		if !repoPattern.MatchString(repo) {
			return Dep{}, fmt.Errorf("%w: repository in atom %q", ErrInvalid, text)
		}

		rest, dep.Repo = before, repo
	}

	if before, slot, found := strings.CutLast(rest, ":"); found {
		var err error

		dep.Slot, dep.SubSlot, err = parseSlotDep(slot)
		if err != nil {
			return Dep{}, fmt.Errorf("%w: atom %q", err, text)
		}

		rest = before
	}

	dep.Op, rest = cutOperator(rest)

	dep, err := parsePackage(dep, rest, opts.Wildcards)
	if err != nil {
		return Dep{}, fmt.Errorf("%w: atom %q", err, text)
	}

	// Portage takes no USE dependencies in an atom with wildcards.
	if hasUse && dep.Wildcard {
		return Dep{}, fmt.Errorf("%w: USE dependencies in atom %q", ErrInvalid, text)
	}

	return dep, nil
}

// validUseDeps tells whether text, what follows the "[" of an atom, is a list of USE dependencies.
func validUseDeps(text string) bool {
	flags, closed := strings.CutSuffix(text, "]")

	return closed && !slices.ContainsFunc(strings.Split(flags, ","), func(flag string) bool {
		return !useDepPattern.MatchString(flag)
	})
}

// parseSlotDep reads a slot dependency: "slot", "slot/sub", "slot=", "slot/sub=", "=" or "*". Only the slot and the
// sub-slot restrict which packages match; an empty slot or sub-slot is not one, as Portage rejects "foo:".
func parseSlotDep(text string) (string, string, error) {
	if text == "*" || text == "=" {
		return "", "", nil
	}

	slot, sub, hasSub := strings.Cut(strings.TrimSuffix(text, "="), "/")
	if !slotPattern.MatchString(slot) || hasSub && !slotPattern.MatchString(sub) {
		return "", "", fmt.Errorf("%w: slot %q", ErrInvalid, text)
	}

	return slot, sub, nil
}

func cutOperator(text string) (Operator, string) {
	for _, candidate := range []struct {
		prefix string
		op     Operator
	}{
		{prefix: ">=", op: OpGreaterEqual},
		{prefix: "<=", op: OpLessEqual},
		{prefix: ">", op: OpGreater},
		{prefix: "<", op: OpLess},
		{prefix: "=", op: OpEqual},
		{prefix: "~", op: OpTilde},
	} {
		if rest, found := strings.CutPrefix(text, candidate.prefix); found {
			return candidate.op, rest
		}
	}

	return OpNone, text
}

// parsePackage reads "category/name", or with an operator "category/name-version", into dep.
func parsePackage(dep Dep, text string, wildcards bool) (Dep, error) {
	if dep.Op == OpNone {
		category, name, found := strings.Cut(text, "/")
		if !found {
			return dep, ErrInvalid
		}

		dep.Category, dep.Name = category, name

		return checkNames(dep, wildcards)
	}

	if dep.Op == OpEqual {
		if parts := containsPattern.FindStringSubmatch(text); wildcards && parts != nil &&
			!strings.Contains(text, "**") {
			dep.Category, dep.Name, dep.Version, dep.Op, dep.Wildcard = parts[1], parts[2], parts[3], OpContains, true

			return dep, nil
		}

		if trimmed, glob := strings.CutSuffix(text, "*"); glob {
			dep.Op, text = OpGlob, trimmed
		}
	}

	cpv, err := ParseCPV(text)
	if err != nil {
		return dep, err
	}

	dep.Category, dep.Name, dep.Version = cpv.Category, cpv.Name, cpv.VR()

	return dep, nil
}

func checkNames(dep Dep, wildcards bool) (Dep, error) {
	if dep.Category == "" || dep.Name == "" || strings.Contains(dep.Name, "/") {
		return dep, ErrInvalid
	}

	if wildcards && strings.Contains(dep.Category+dep.Name, "*") {
		dep.Wildcard = true

		if !wildcardPattern.MatchString(dep.CP()) || strings.Contains(dep.CP(), "**") {
			return dep, ErrInvalid
		}

		return dep, nil
	}

	if !ValidCategory(dep.Category) || !ValidName(dep.Name) {
		return dep, ErrInvalid
	}

	return dep, nil
}

// CP is "category/name"; it may hold wildcards.
func (d Dep) CP() string {
	return d.Category + "/" + d.Name
}

// String is the atom as written.
func (d Dep) String() string {
	return d.Text
}

// Matches reports whether the package version pkg satisfies the atom, blockers aside.
func (d Dep) Matches(pkg Match) bool {
	if !d.matchesName(pkg.CPV) {
		return false
	}

	if d.Slot != "" && (pkg.Slot.Main != d.Slot || (d.SubSlot != "" && pkg.Slot.subOrMain() != d.SubSlot)) {
		return false
	}

	if d.Repo != "" && pkg.Repo != d.Repo {
		return false
	}

	return d.matchesVersion(pkg.CPV)
}

func (d Dep) matchesName(cpv CPV) bool {
	if !d.Wildcard {
		return cpv.Category == d.Category && cpv.Name == d.Name
	}

	// wildcardPattern leaves in them no "?" nor "[", which Portage does not take.
	categoryMatch, categoryErr := path.Match(d.Category, cpv.Category)
	nameMatch, nameErr := path.Match(d.Name, cpv.Name)

	return categoryErr == nil && nameErr == nil && categoryMatch && nameMatch
}

func (d Dep) matchesVersion(cpv CPV) bool {
	switch d.Op {
	case OpNone:
		return true
	case OpGlob:
		return globMatch(d.Version, cpv.VR())
	case OpContains:
		return strings.Contains(cpv.VR(), d.Version)
	case OpTilde:
		version, _, _ := strings.Cut(d.Version, "-r")

		// As the text, as Portage's match_from_list does: ~foo-1.0 does not take foo-1.00.
		return cpv.Version == version
	case OpLess:
		return CompareVersions(cpv.VR(), d.Version) < 0
	case OpLessEqual:
		return CompareVersions(cpv.VR(), d.Version) <= 0
	case OpEqual:
		return CompareVersions(cpv.VR(), d.Version) == 0
	case OpGreaterEqual:
		return CompareVersions(cpv.VR(), d.Version) >= 0
	case OpGreater:
		return CompareVersions(cpv.VR(), d.Version) > 0
	default:
		return false
	}
}

// globMatch reports whether pattern is a prefix of version that ends at a boundary between version parts, as
// Portage's "=*" does: leading zeros aside, "1*" matches "1.2" and "1-r1" but not "10". A ".", "_" or "-" starts
// a part, so "1.0_rc*" matches "1.0_rc-r1" too.
func globMatch(pattern, version string) bool {
	pattern, version = trimLeadingZeros(pattern), trimLeadingZeros(version)
	if !strings.HasPrefix(version, pattern) {
		return false
	}

	if len(version) == len(pattern) || pattern == "" {
		return true
	}

	next := rune(version[len(pattern)])
	last := rune(pattern[len(pattern)-1])

	return strings.ContainsRune("._-", next) || unicode.IsDigit(last) != unicode.IsDigit(next)
}

func trimLeadingZeros(version string) string {
	trimmed := strings.TrimLeft(version, "0")
	if trimmed == "" || !unicode.IsDigit(rune(trimmed[0])) {
		return "0" + trimmed
	}

	return trimmed
}

// subOrMain is the sub-slot, which is the slot itself when none is set.
func (s Slot) subOrMain() string {
	if s.Sub == "" {
		return s.Main
	}

	return s.Sub
}
