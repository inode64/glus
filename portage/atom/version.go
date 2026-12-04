package atom

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

const (
	// missingPart stands for a version component or suffix number that one version lacks, as Portage's vercmp.
	missingPart = "-1"
	// suffixP is the suffix that a version without suffixes compares as, with a missing number.
	suffixP = "p"
)

var (
	// versionParts captures the parts that vercmp compares: the first number, the other numbers, the letter, the
	// suffixes and the revision number.
	versionParts = regexp.MustCompile(
		`^([0-9]+)((?:\.[0-9]+)*)([a-z]?)((?:_(?:alpha|beta|pre|rc|p)[0-9]*)*)(?:-r([0-9]+))?$`,
	)
	suffixParts = regexp.MustCompile(`^(alpha|beta|pre|rc|p)(\d*)$`)
)

// ValidVersion reports whether s is a version with an optional revision, such as "1.2.3_rc1-r2".
func ValidVersion(s string) bool {
	return versionParts.MatchString(s)
}

// VR is the version with its revision, "version[-rN]".
func (c CPV) VR() string {
	if c.Revision == "" {
		return c.Version
	}

	return c.Version + "-" + c.Revision
}

// Compare orders two versions of any packages as CompareVersions orders their VRs.
func (c CPV) Compare(other CPV) int {
	return CompareVersions(c.VR(), other.VR())
}

// CompareVersions orders two versions with optional revisions as Portage's vercmp does: negative when left is older
// than right, positive when newer, zero when equal, such as "1.0" and "1.0-r0". An invalid version sorts first.
func CompareVersions(left, right string) int {
	if left == right {
		return 0
	}

	partsA, partsB := versionParts.FindStringSubmatch(left), versionParts.FindStringSubmatch(right)

	switch {
	case partsA == nil && partsB == nil:
		return strings.Compare(left, right)
	case partsA == nil:
		return -1
	case partsB == nil:
		return 1
	}

	if order := compareNumbers(partsA, partsB); order != 0 {
		return order
	}

	if order := compareSuffixes(partsA[4], partsB[4]); order != 0 {
		return order
	}

	return compareInts(cmp.Or(partsA[5], "0"), cmp.Or(partsB[5], "0"))
}

// compareNumbers orders the numbers and the letter. As in vercmp, a missing component counts as -1, a component
// with a leading zero compares as a decimal fraction, and the letter is one more element after the numbers.
func compareNumbers(partsA, partsB []string) int {
	listA, listB := []string{partsA[1]}, []string{partsB[1]}
	componentsA := strings.Split(partsA[2], ".")[1:]
	componentsB := strings.Split(partsB[2], ".")[1:]

	for position := range max(len(componentsA), len(componentsB)) {
		switch {
		case position >= len(componentsA):
			listA, listB = append(listA, missingPart), append(listB, componentsB[position])
		case position >= len(componentsB):
			listA, listB = append(listA, componentsA[position]), append(listB, missingPart)
		case componentsA[position][0] != '0' && componentsB[position][0] != '0':
			listA, listB = append(listA, componentsA[position]), append(listB, componentsB[position])
		default:
			width := max(len(componentsA[position]), len(componentsB[position]))
			listA = append(listA, padRight(componentsA[position], width))
			listB = append(listB, padRight(componentsB[position], width))
		}
	}

	if partsA[3] != "" {
		listA = append(listA, letterValue(partsA[3]))
	}

	if partsB[3] != "" {
		listB = append(listB, letterValue(partsB[3]))
	}

	for position := range max(len(listA), len(listB)) {
		switch {
		case position >= len(listA):
			return -1
		case position >= len(listB):
			return 1
		}

		if order := compareInts(listA[position], listB[position]); order != 0 {
			return order
		}
	}

	return 0
}

// compareSuffixes orders "_alpha1_p2"-style suffix lists: a missing suffix compares as "_p" with number -1.
func compareSuffixes(a, b string) int {
	suffixesA, suffixesB := strings.Split(a, "_")[1:], strings.Split(b, "_")[1:]

	for position := range max(len(suffixesA), len(suffixesB)) {
		nameA, numberA := suffixAt(suffixesA, position)
		nameB, numberB := suffixAt(suffixesB, position)

		if order := cmp.Compare(suffixValue(nameA), suffixValue(nameB)); order != 0 {
			return order
		}

		if order := compareInts(numberA, numberB); order != 0 {
			return order
		}
	}

	return 0
}

func suffixAt(suffixes []string, position int) (string, string) {
	if position >= len(suffixes) {
		return suffixP, missingPart
	}

	parts := suffixParts.FindStringSubmatch(suffixes[position])

	return parts[1], cmp.Or(parts[2], "0")
}

func suffixValue(name string) int {
	switch name {
	case "alpha":
		return -4
	case "beta":
		return -3
	case "pre":
		return -2
	case "rc":
		return -1
	default:
		return 0
	}
}

// letterValue is the letter as vercmp counts it: its character code.
func letterValue(letter string) string {
	return strconv.Itoa(int(letter[0]))
}

func padRight(digits string, width int) string {
	return digits + strings.Repeat("0", width-len(digits))
}

// compareInts orders decimal integers of any size, such as dates in versions, and -1.
func compareInts(left, right string) int {
	negativeLeft, negativeRight := strings.HasPrefix(left, "-"), strings.HasPrefix(right, "-")
	if negativeLeft != negativeRight {
		if negativeLeft {
			return -1
		}

		return 1
	}

	left = strings.TrimLeft(strings.TrimPrefix(left, "-"), "0")
	right = strings.TrimLeft(strings.TrimPrefix(right, "-"), "0")

	order := cmp.Or(cmp.Compare(len(left), len(right)), strings.Compare(left, right))
	if negativeLeft {
		return -order
	}

	return order
}
