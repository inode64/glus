package config

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

// Kinds of Finding.
const (
	// FindingInvalid is a line whose atom does not parse, which Portage skips with a warning.
	FindingInvalid = "invalid"
	// FindingNoEbuild is an entry whose atom matches no ebuild of the repositories.
	FindingNoEbuild = "no-ebuild"
	// FindingNotNeeded is an entry that changes nothing: what it accepts or unmasks already is.
	FindingNotNeeded = "not-needed"
	// FindingUnused is an entry with values that apply to no version it matches: USE flags that none declares, or
	// licenses that none has.
	FindingUnused = "unused"
	// FindingDuplicate is a line that repeats an earlier one word for word.
	FindingDuplicate = "duplicate"
	// FindingMissingFile is a file of package.env that /etc/portage/env does not hold.
	FindingMissingFile = "missing-file"
	// FindingUninstalled is an entry whose atom matches no installed package.
	FindingUninstalled = "uninstalled"
	// FindingRedundant is a USE flag of package.use whose USE the rest of the configuration already gives.
	FindingRedundant = "redundant"
	// FindingFormat is a file that is not as a fix writes it.
	FindingFormat = "format"
)

// The package files of Portage, in a profile and in /etc/portage, and the directory of the profiles of a repository.
const (
	keywordsFile  = "package.keywords"
	keywordsGroup = "package.accept_keywords"
	maskFile      = "package.mask"
	unmaskFile    = "package.unmask"
	envFile       = "package.env"
	licenseFile   = "package.license"
	useFile       = "package.use"
	profilesDir   = "profiles"
)

// errStale is an ebuild whose only metadata were cached for another content of it.
var errStale = errors.New("the metadata cache is older than the ebuild")

// Finding is a line of a package file of /etc/portage worth a review.
type Finding struct {
	// File is the file that holds the line, and Line its number there.
	File string
	Kind string
	// Entry is the line without its comment.
	Entry  string
	Reason string
	Line   int
}

// CheckOptions select what Check tells.
type CheckOptions struct {
	// Installed are the installed packages.
	Installed []atom.Match
	// Uninstalled also tells the entries that match no installed package, which a configuration shared by several
	// systems may hold on purpose. A mask is not told: it keeps out a package that is not installed.
	Uninstalled bool
}

// Review is what Check found.
type Review struct {
	Findings []Finding
	// Problems tell the packages whose ebuilds could not be read: their entries were not judged.
	Problems []string
	// Lines counts the lines reviewed.
	Lines int
}

// userFile is a package file of /etc/portage that Check reviews.
type userFile struct {
	// judge tells the kind of finding and its reason for an entry whose atom matches these ebuilds, or an empty
	// kind for an entry that does what it says.
	judge func(c *Config, ebuilds []repo.Ebuild, values []string) (string, string)
	name  string
	// group is the file whose lines Portage joins with this one's, so that a line can repeat a line of the other.
	group string
	form  syntax
}

func userFiles() []userFile {
	whole := syntax{whole: true, noUse: false, build: true}
	noUse := syntax{whole: false, noUse: true, build: true}
	plain := syntax{whole: false, noUse: false, build: true}
	license := syntax{whole: false, noUse: false, build: false}

	return []userFile{
		{judge: keywordsNotNeeded, name: keywordsFile, group: keywordsGroup, form: noUse},
		{judge: keywordsNotNeeded, name: keywordsGroup, group: keywordsGroup, form: noUse},
		{judge: nil, name: maskFile, group: maskFile, form: whole},
		{judge: unmaskNotNeeded, name: unmaskFile, group: unmaskFile, form: whole},
		{judge: judgeLicenses, name: licenseFile, group: licenseFile, form: license},
		{judge: judgeUse, name: useFile, group: useFile, form: noUse},
		{judge: nil, name: envFile, group: envFile, form: plain},
	}
}

// Check reviews the package files of /etc/portage, as eix-test-obsolete does: package.accept_keywords and
// package.keywords, package.mask, package.unmask, package.license, package.use and package.env. It tells the lines
// that Portage skips, those whose atoms match no ebuild, the keywords, unmasks and licenses that change nothing,
// the USE flags and licenses that apply to no version, the lines that repeat others and the files of package.env
// that are missing. Atoms with wildcards are only checked for repeats: the ebuilds they match are not listed.
func (c *Config) Check(ctx context.Context, opts CheckOptions) (Review, error) {
	check := checker{
		cfg:     c,
		opts:    opts,
		ebuilds: map[string][]repo.Ebuild{},
		unread:  map[string]bool{},
		since:   map[string]map[string]line{},
		review:  Review{Findings: nil, Problems: nil, Lines: 0},
	}

	for _, file := range userFiles() {
		for _, item := range readLines(c.root, path.Join(userConfigDir, file.name)) {
			err := ctx.Err()
			if err != nil {
				return check.review, fmt.Errorf("check the configuration: %w", err)
			}

			check.review.Lines++
			check.line(file, item)
		}
	}

	return check.review, nil
}

type checker struct {
	cfg     *Config
	ebuilds map[string][]repo.Ebuild
	unread  map[string]bool
	// since holds, by group and atom, the lines since the last one that may undo those before it, by text.
	since  map[string]map[string]line
	review Review
	opts   CheckOptions
}

func (k *checker) add(item line, kind, reason string) {
	k.review.Findings = append(k.review.Findings, Finding{
		File: item.source, Kind: kind, Entry: item.text, Reason: reason, Line: item.number,
	})
}

func (k *checker) line(file userFile, item line) {
	words := strings.Fields(item.text)
	// "-atom" takes back a mask or an unmask of the profile.
	takesBack := strings.HasPrefix(words[0], "-") && (file.name == maskFile || file.name == unmaskFile)

	// Portage joins the lines of an atom in order, and the last word wins: a line repeats an earlier one unless a
	// line between them may undo it, as one that takes values away, or any line of package.env, whose files apply
	// in order.
	key := file.group + "\x00" + strings.TrimPrefix(words[0], "-")

	lines := k.since[key]
	if first, seen := lines[item.text]; seen {
		k.add(item, FindingDuplicate, "repeats "+first.source+":"+strconv.Itoa(first.number))

		return
	}

	if lines == nil || takesBack || takesAway(words[1:]) || file.name == envFile {
		lines = map[string]line{}
		k.since[key] = lines
	}

	lines[item.text] = item

	if takesBack {
		return
	}

	dep, values, err := parseLine(item.text, true, file.form)
	if errors.Is(err, errBuild) {
		return
	}

	if err != nil {
		k.add(item, FindingInvalid, "Portage skips it: "+err.Error())

		return
	}

	if file.name == envFile {
		k.envFiles(item, values)
	}

	if !dep.Wildcard {
		k.judge(file, item, dep, values)
	}
}

// judge tells an entry whose atom matches no ebuild, or that changes nothing, or whose packages are not installed.
func (k *checker) judge(file userFile, item line, dep atom.Dep, values []string) {
	ebuilds, read := k.ebuildsOf(dep.CP())
	if !read {
		return
	}

	var matched []repo.Ebuild

	for _, ebuild := range ebuilds {
		if dep.Matches(ebuild.Match()) {
			matched = append(matched, ebuild)
		}
	}

	var installed []string

	for _, pkg := range k.opts.Installed {
		if dep.Matches(pkg) {
			installed = append(installed, pkg.CPV.String())
		}
	}

	if len(matched) == 0 {
		reason := "nothing matches it, neither an ebuild of the repositories nor an installed package"
		if len(installed) > 0 {
			reason = "no ebuild of the repositories matches it, only the installed " + strings.Join(installed, ", ")
		}

		k.add(item, FindingNoEbuild, reason)

		return
	}

	if file.judge != nil {
		if kind, reason := file.judge(k.cfg, matched, values); kind != "" {
			k.add(item, kind, reason)

			return
		}
	}

	if k.opts.Uninstalled && len(installed) == 0 && file.name != maskFile {
		k.add(item, FindingUninstalled, "no installed package matches it")
	}
}

// envFiles tells the files of a package.env line that /etc/portage/env does not hold.
func (k *checker) envFiles(item line, names []string) {
	for _, name := range names {
		file := path.Join(userConfigDir, "env", name)

		_, err := k.cfg.root.Lstat(file)
		if err != nil {
			k.add(item, FindingMissingFile, "no file "+file)
		}
	}
}

// ebuildsOf are the ebuilds of a package, read once; not read when the metadata of one could not be read.
func (k *checker) ebuildsOf(name string) ([]repo.Ebuild, bool) {
	if ebuilds, read := k.ebuilds[name]; read || k.unread[name] {
		return ebuilds, !k.unread[name]
	}

	ebuilds, errs := readEbuilds(k.cfg.repos, name)
	for _, err := range errs {
		k.review.Problems = append(k.review.Problems, err.Error())
	}

	if len(errs) > 0 {
		k.unread[name] = true

		return nil, false
	}

	k.ebuilds[name] = ebuilds

	return ebuilds, true
}

// readEbuilds are the ebuilds of the package name in repos, and those whose metadata could not be read, as one that
// changed since its entry of the cache was written: Portage does not take that entry.
func readEbuilds(repos *repo.Set, name string) ([]repo.Ebuild, []error) {
	ebuilds, errs := repos.Ebuilds(name)
	ebuilds = slices.DeleteFunc(ebuilds, func(ebuild repo.Ebuild) bool {
		if ebuild.Stale {
			errs = append(errs, &repo.EbuildError{Repo: ebuild.Repo, Err: errStale, CPV: ebuild.CPV})
		}

		return ebuild.Stale
	})

	return ebuilds, errs
}

// keywordsNotNeeded: a line of package.accept_keywords changes nothing when the configuration accepts every version
// that it matches without any such line. A line that takes keywords away changes what the others accept.
func keywordsNotNeeded(cfg *Config, ebuilds []repo.Ebuild, _ []string) (string, string) {
	for _, ebuild := range ebuilds {
		if takenAway(cfg.acceptKeywords, ebuild) || len(cfg.missingKeywordsFrom(ebuild.Match(), ebuild.Keywords,
			false)) > 0 {
			return "", ""
		}
	}

	return FindingNotNeeded, "not needed: each version it matches is accepted without it: " + versions(ebuilds)
}

// unmaskNotNeeded: a line of package.unmask changes nothing when no version that it matches is masked.
func unmaskNotNeeded(cfg *Config, ebuilds []repo.Ebuild, _ []string) (string, string) {
	for _, ebuild := range ebuilds {
		if len(cfg.masks.matching(ebuild.Match())) > 0 {
			return "", ""
		}
	}

	return FindingNotNeeded, "not needed: no version it matches is masked: " + versions(ebuilds)
}

// judgeLicenses: a line of package.license changes nothing when ACCEPT_LICENSE accepts every license that each
// version it matches may have, whatever its USE flags; and a license that no version it matches has does nothing.
// A line that takes licenses away changes what the others accept.
func judgeLicenses(cfg *Config, ebuilds []repo.Ebuild, values []string) (string, string) {
	if takesAway(values) {
		return "", ""
	}

	used := map[string]bool{}
	acceptedAlready := true

	for _, ebuild := range ebuilds {
		tree, err := atom.ParseDepString(ebuild.License)
		if err != nil {
			return "", ""
		}

		licenses := tree.Leaves()
		accepted := cfg.acceptedLicenses(cfg.acceptLicense, licenses)
		acceptedAlready = acceptedAlready && !takenAway(cfg.packageLicense, ebuild)

		for _, name := range licenses {
			used[name] = true
			acceptedAlready = acceptedAlready && accepted[name]
		}
	}

	if acceptedAlready {
		return FindingNotNeeded, "not needed: ACCEPT_LICENSE accepts every license of each version it matches: " +
			versions(ebuilds)
	}

	var unused []string

	for _, value := range values {
		if value != "*" && !slices.ContainsFunc(cfg.expandLicenses([]string{value}), func(name string) bool {
			return used[name]
		}) {
			unused = append(unused, value)
		}
	}

	if len(unused) == 0 {
		return "", ""
	}

	return FindingUnused, "no version it matches has " + strings.Join(unused, ", ") + " in its LICENSE: " +
		versions(ebuilds)
}

// judgeUse: a USE flag of a package.use line does nothing when no version it matches declares it, and the profile
// does not let every ebuild use it, as it does the architecture.
func judgeUse(cfg *Config, ebuilds []repo.Ebuild, values []string) (string, string) {
	declared := map[string]bool{}

	for _, ebuild := range ebuilds {
		for _, flag := range ebuild.IUSE {
			declared[flag] = true
		}
	}

	var unused []string

	for _, flag := range useFlags(values) {
		if !declared[flag] && !cfg.implicitFlag(flag) && !slices.Contains(unused, flag) {
			unused = append(unused, flag)
		}
	}

	if len(unused) == 0 {
		return "", ""
	}

	return FindingUnused, "no version it matches has the USE flags " + strings.Join(unused, ", ") + ": " +
		versions(ebuilds)
}

// takesAway reports whether the values of a line take something away, as "-~amd64" or "-GPL-2" do.
func takesAway(values []string) bool {
	return slices.ContainsFunc(values, func(value string) bool { return strings.HasPrefix(value, "-") })
}

// takenAway reports whether a line of index that matches ebuild takes values away. Whether the other lines that
// match it are needed depends then on their order, as Portage applies them in order: none is told as not needed.
func takenAway(index *depIndex, ebuild repo.Ebuild) bool {
	return slices.ContainsFunc(index.matching(ebuild.Match()), func(found entry) bool {
		return takesAway(found.values)
	})
}

// useFlags are the flags that the values of a package.use line set or unset, without their sign. "NAME:" names
// the USE_EXPAND variable of the values that follow, as "PYTHON_TARGETS: python3_13" sets python_targets_python3_13.
// As in Portage's UseManager, the prefix is that of any variable, even one of USE_EXPAND_UNPREFIXED: "ARCH: amd64"
// sets arch_amd64, not amd64.
func useFlags(values []string) []string {
	prefix := ""
	flags := make([]string, 0, len(values))

	for _, value := range values {
		if name, found := strings.CutSuffix(value, ":"); found {
			prefix = strings.ToLower(name) + "_"

			continue
		}

		if flag := strings.TrimPrefix(value, "-"); flag != "" && !strings.Contains(flag, "*") {
			flags = append(flags, prefix+flag)
		}
	}

	return flags
}

// implicitFlag reports whether every ebuild may use flag without declaring it: a flag of the profile's
// IUSE_IMPLICIT, or a value of one of its USE_EXPAND_IMPLICIT variables, such as amd64, elibc_glibc or kernel_linux.
func (c *Config) implicitFlag(flag string) bool {
	if slices.Contains(c.iuseImplicit, flag) {
		return true
	}

	for _, name := range c.useExpandImplicit {
		value, found := flag, true
		if !slices.Contains(c.useExpandUnprefixed, name) {
			value, found = strings.CutPrefix(flag, strings.ToLower(name)+"_")
		}

		if found && slices.Contains(strings.Fields(c.Vars["USE_EXPAND_VALUES_"+name]), value) {
			return true
		}
	}

	return false
}

// versions are the versions of ebuilds, each once, from the lowest.
func versions(ebuilds []repo.Ebuild) string {
	list := make([]string, 0, len(ebuilds))
	for _, ebuild := range ebuilds {
		list = append(list, ebuild.CPV.VR())
	}

	slices.SortFunc(list, atom.CompareVersions)

	return strings.Join(slices.Compact(list), ", ")
}
