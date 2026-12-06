package config

import (
	"context"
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
	// FindingDuplicate is a line that repeats an earlier one word for word.
	FindingDuplicate = "duplicate"
	// FindingMissingFile is a file of package.env that /etc/portage/env does not hold.
	FindingMissingFile = "missing-file"
	// FindingUninstalled is an entry whose atom matches no installed package.
	FindingUninstalled = "uninstalled"
)

const (
	keywordsGroup = "package.accept_keywords"
	maskFile      = "package.mask"
	unmaskFile    = "package.unmask"
	envFile       = "package.env"
)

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
	// notNeeded tells why an entry whose atom matches these ebuilds changes nothing, when it does not.
	notNeeded func(c *Config, ebuilds []repo.Ebuild, values []string) (string, bool)
	name      string
	// group is the file whose lines Portage joins with this one's, so that a line can repeat a line of the other.
	group string
}

func userFiles() []userFile {
	return []userFile{
		{notNeeded: keywordsNotNeeded, name: "package.keywords", group: keywordsGroup},
		{notNeeded: keywordsNotNeeded, name: keywordsGroup, group: keywordsGroup},
		{notNeeded: nil, name: maskFile, group: maskFile},
		{notNeeded: unmaskNotNeeded, name: unmaskFile, group: unmaskFile},
		{notNeeded: nil, name: "package.license", group: "package.license"},
		{notNeeded: nil, name: "package.use", group: "package.use"},
		{notNeeded: nil, name: envFile, group: envFile},
	}
}

// Check reviews the package files of /etc/portage, as eix-test-obsolete does: package.accept_keywords and
// package.keywords, package.mask, package.unmask, package.license, package.use and package.env. It tells the lines
// that Portage skips, those whose atoms match no ebuild, the keywords and unmasks that change nothing, the lines
// that repeat others and the files of package.env that are missing. Atoms with wildcards are only checked for
// repeats: the ebuilds they match are not listed.
func (c *Config) Check(ctx context.Context, opts CheckOptions) (Review, error) {
	check := checker{
		cfg: c, opts: opts, ebuilds: map[string][]repo.Ebuild{}, unread: map[string]bool{}, seen: map[string]line{},
		review: Review{Findings: nil, Problems: nil, Lines: 0},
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
	// seen holds the first line of each text, by group.
	seen   map[string]line
	review Review
	opts   CheckOptions
}

func (k *checker) add(item line, kind, reason string) {
	k.review.Findings = append(k.review.Findings, Finding{
		File: item.source, Kind: kind, Entry: item.text, Reason: reason, Line: item.number,
	})
}

func (k *checker) line(file userFile, item line) {
	key := file.group + "\x00" + item.text
	if first, seen := k.seen[key]; seen {
		k.add(item, FindingDuplicate, "repeats "+first.source+":"+strconv.Itoa(first.number))

		return
	}

	k.seen[key] = item
	words := strings.Fields(item.text)

	// "-atom" takes back a mask or an unmask of the profile.
	if strings.HasPrefix(words[0], "-") && (file.name == maskFile || file.name == unmaskFile) {
		return
	}

	dep, err := atom.ParseDep(words[0], atom.DepOptions{Wildcards: true, Blockers: false})
	if err != nil {
		k.add(item, FindingInvalid, "Portage skips it: "+err.Error())

		return
	}

	if file.name == envFile {
		k.envFiles(item, words[1:])
	}

	if !dep.Wildcard {
		k.judge(file, item, dep, words[1:])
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

	if file.notNeeded != nil {
		if reason, notNeeded := file.notNeeded(k.cfg, matched, values); notNeeded {
			k.add(item, FindingNotNeeded, reason)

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

	ebuilds, errs := k.cfg.repos.Ebuilds(name)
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

// keywordsNotNeeded: a line of package.accept_keywords changes nothing when the configuration accepts every version
// that it matches without any such line. A line that takes keywords away changes what the others accept.
func keywordsNotNeeded(cfg *Config, ebuilds []repo.Ebuild, values []string) (string, bool) {
	if slices.ContainsFunc(values, func(value string) bool { return strings.HasPrefix(value, "-") }) {
		return "", false
	}

	for _, ebuild := range ebuilds {
		if len(cfg.missingKeywordsFrom(ebuild.Match(), ebuild.Keywords, false)) > 0 {
			return "", false
		}
	}

	return "not needed: each version it matches is accepted without it: " + versions(ebuilds), true
}

// unmaskNotNeeded: a line of package.unmask changes nothing when no version that it matches is masked.
func unmaskNotNeeded(cfg *Config, ebuilds []repo.Ebuild, _ []string) (string, bool) {
	for _, ebuild := range ebuilds {
		if len(cfg.masks.matching(ebuild.Match())) > 0 {
			return "", false
		}
	}

	return "not needed: no version it matches is masked: " + versions(ebuilds), true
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
