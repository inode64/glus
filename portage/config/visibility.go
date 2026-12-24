package config

import (
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

// Mask kinds, as emerge names them.
const (
	MaskPackage  = "package.mask"
	MaskKeywords = "keyword"
	MaskLicense  = "license"
	MaskEAPI     = "EAPI"
)

// Mask tells why emerge would not install a package version.
type Mask struct {
	Kind string
	// Detail is the mask atom and its file, the missing keywords or licenses, or the EAPI.
	Detail string
}

// String is the mask as emerge words it, such as "package.mask (=a/b-1 in /etc/portage/package.mask)".
func (m Mask) String() string {
	return m.Kind + " " + m.Detail
}

// EbuildMasks are the reasons emerge would not install the ebuild, none when it is visible.
func (c *Config) EbuildMasks(ebuild repo.Ebuild) []Mask {
	var masks []Mask

	if !SupportedEAPI(ebuild.EAPI) {
		masks = append(masks, Mask{Kind: MaskEAPI, Detail: ebuild.EAPI + " is not supported"})
	}

	match := ebuild.Match()

	if missing := c.missingKeywords(match, ebuild.Keywords); len(missing) > 0 {
		masks = append(masks, Mask{Kind: MaskKeywords, Detail: strings.Join(missing, " ")})
	}

	if mask, masked := c.maskAtom(match); masked {
		masks = append(masks, mask)
	}

	// The USE flags of an ebuild that is not installed are unknown: conditional licenses count as disabled.
	if missing := c.missingLicenses(match, ebuild.License, nil); len(missing) > 0 {
		masks = append(masks, Mask{Kind: MaskLicense, Detail: strings.Join(missing, " ")})
	}

	return masks
}

// InstalledMasks are the reasons emerge would replace an installed package version: as in Portage, keywords do
// not apply to installed packages, but package.mask, licenses and the EAPI do.
func (c *Config) InstalledMasks(match atom.Match, eapi, license string, use []string) []Mask {
	var masks []Mask

	if !SupportedEAPI(eapi) {
		masks = append(masks, Mask{Kind: MaskEAPI, Detail: eapi + " is not supported"})
	}

	if mask, masked := c.maskAtom(match); masked {
		masks = append(masks, mask)
	}

	if missing := c.missingLicenses(match, license, use); len(missing) > 0 {
		masks = append(masks, Mask{Kind: MaskLicense, Detail: strings.Join(missing, " ")})
	}

	return masks
}

// maskAtom finds the package.mask entry that masks the package, unless a package.unmask entry cancels it.
func (c *Config) maskAtom(match atom.Match) (Mask, bool) {
	masks := c.masks.matching(match)
	if len(masks) == 0 || len(c.unmasks.matching(match)) > 0 {
		return Mask{Kind: "", Detail: ""}, false
	}

	return Mask{Kind: MaskPackage, Detail: "(" + masks[0].dep.String() + " in " + masks[0].source + ")"}, true
}

// missingKeywords are the KEYWORDS the user would need to accept, or "**" for an ebuild without any, as in
// Portage's KeywordsManager.
func (c *Config) missingKeywords(match atom.Match, keywords []string) []string {
	return c.missingKeywordsFrom(match, keywords, true)
}

// missingKeywordsFrom is missingKeywords with or without the package.accept_keywords of /etc/portage.
func (c *Config) missingKeywordsFrom(match atom.Match, keywords []string, user bool) []string {
	own := deleteString(slices.Clone(keywords), resetToken)
	accepted := slices.Clone(c.keywords)

	var extra []string

	// An atom without keywords in any of its lines accepts the testing keywords of the stable ones: those of
	// ACCEPT_KEYWORDS for the profile's lines, those of the profile for the user's, as in Portage.
	defaults := map[*depIndex][]string{c.acceptKeywords: c.userDefaultKeywords}
	for _, index := range c.profileAcceptKeywords {
		defaults[index] = testingOf(c.keywords)
	}

	indexes := slices.Clone(c.profileAcceptKeywords)
	if user {
		indexes = append(indexes, c.acceptKeywords)
	}

	for _, index := range indexes {
		entries := index.bySpecificity(match)
		for _, found := range entries {
			extra = append(extra, found.values...)

			if !slices.ContainsFunc(entries, func(other entry) bool {
				return other.first == found.first && len(other.values) > 0
			}) {
				extra = append(extra, defaults[index]...)
			}
		}
	}

	if len(extra) > 0 {
		accepted = incremental(append(accepted, extra...))
	}

	if keywordsAccepted(own, accepted) {
		return nil
	}

	if len(own) == 0 {
		return []string{anyKeyword}
	}

	return own
}

func keywordsAccepted(own, accepted []string) bool {
	hasStable, hasTesting := false, false

	for _, keyword := range own {
		switch {
		case keyword == "*" || slices.Contains(accepted, keyword):
			return true
		case keyword == "~*":
			hasTesting = true

			if slices.ContainsFunc(accepted, func(token string) bool { return strings.HasPrefix(token, "~") }) {
				return true
			}
		case strings.HasPrefix(keyword, "~"):
			hasTesting = true
		case !strings.HasPrefix(keyword, "-"):
			hasStable = true
		}
	}

	return (hasTesting && slices.Contains(accepted, "~*")) || (hasStable && slices.Contains(accepted, "*")) ||
		slices.Contains(accepted, anyKeyword)
}

// missingLicenses are the licenses of a LICENSE string that the user does not accept, as in Portage's
// LicenseManager. use are the enabled USE flags that decide conditional licenses.
func (c *Config) missingLicenses(match atom.Match, license string, use []string) []string {
	tree, err := atom.ParseDepString(license)
	if err != nil {
		return []string{"invalid LICENSE " + license}
	}

	tree = tree.Reduce(func(flag string) bool { return slices.Contains(use, flag) })

	tokens := slices.Clone(c.acceptLicense)
	for _, found := range c.packageLicense.bySpecificity(match) {
		tokens = append(tokens, found.values...)
	}

	return maskedLicenses(tree, c.acceptedLicenses(tokens, tree.Leaves()))
}

// acceptedLicenses are the licenses of all that the tokens of ACCEPT_LICENSE and package.license accept, in order.
func (c *Config) acceptedLicenses(tokens, all []string) map[string]bool {
	accepted := map[string]bool{}

	for _, token := range c.expandLicenses(tokens) {
		switch {
		case token == "*":
			for _, name := range all {
				accepted[name] = true
			}
		case token == resetToken:
			clear(accepted)
		case strings.HasPrefix(token, "-"):
			delete(accepted, token[1:])
		default:
			accepted[token] = true
		}
	}

	return accepted
}

func maskedLicenses(node atom.Node, accepted map[string]bool) []string {
	if node.Leaf != "" {
		if accepted[node.Leaf] {
			return nil
		}

		return []string{node.Leaf}
	}

	var missing []string

	for _, child := range node.Children {
		childMissing := maskedLicenses(child, accepted)
		if node.AnyOf && len(childMissing) == 0 {
			return nil
		}

		missing = append(missing, childMissing...)
	}

	return missing
}

// expandLicenses replaces "@group" and "-@group" by the licenses of the group, nested groups included.
func (c *Config) expandLicenses(tokens []string) []string {
	expanded := make([]string, 0, len(tokens))

	for _, token := range tokens {
		expanded = append(expanded, c.expandLicense(token, map[string]bool{})...)
	}

	return expanded
}

func (c *Config) expandLicense(token string, seen map[string]bool) []string {
	negation, name := "", token
	if strings.HasPrefix(token, "-") {
		negation, name = "-", token[1:]
	}

	group, isGroup := strings.CutPrefix(name, "@")
	members, known := c.licenseGroups[group]

	if !isGroup || !known || seen[group] {
		return []string{token}
	}

	seen[group] = true

	var expanded []string
	for _, member := range members {
		expanded = append(expanded, c.expandLicense(negation+member, seen)...)
	}

	return expanded
}
