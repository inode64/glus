package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/conffile"
)

// FixOptions select what Fix changes.
type FixOptions struct {
	// Skip tells whether Fix leaves a file as it is, and why: a link, or a file that another tool writes. A file
	// skipped without a reason is left out of what Fix returns.
	Skip func(file string) (string, bool)
	// Ebuilds keeps the ebuilds that Fix reads for the next Fix with the same repositories, such as a review that
	// runs again after each change; nil reads them afresh.
	Ebuilds *Ebuilds
	// Installed are the installed packages.
	Installed []Version
	// KeepRedundant keeps the flags of package.use and make.conf that change no USE, but those that no version
	// declares: a configuration shared by several systems may hold them on purpose.
	KeepRedundant bool
}

// Ebuilds are the ebuilds of the repositories that Fix has read. One Fix at a time may use them.
type Ebuilds struct {
	// versions are the versions of the repositories by package, and unread the ebuilds of each package that could not
	// be read, and why: its rules are not judged.
	versions map[string][]Version
	unread   map[string][]string
	// every holds every version of the repositories once a fix of make.conf read them, and errs the ebuilds that it
	// could not read.
	every []Version
	errs  []string
	// code is the code of the ebuilds that could not be read, and of their eclasses, as written and in lower case:
	// a flag that it does not name is none of theirs. opaque tells that not all of it was found, so that one of
	// those ebuilds may declare any flag.
	code, lower []string
	whole       bool
	opaque      bool
}

// NewEbuilds keeps the ebuilds that Fix reads.
func NewEbuilds() *Ebuilds {
	return &Ebuilds{
		versions: map[string][]Version{}, unread: map[string][]string{}, every: nil, errs: nil, code: nil, lower: nil,
		whole: false, opaque: false,
	}
}

// FileFix is a package file of /etc/portage as Fix leaves it.
type FileFix struct {
	// File is the file, Before what it holds and After what Fix writes in it, which is Before when Fix leaves it.
	File, Before, After string
	// Kept tells why Fix leaves the file as it is, though it would change it.
	Kept string
	// Findings tell what Fix takes away from the file, and why.
	Findings []Finding
	// Notes tell what Fix leaves in the file without judging it, and why.
	Notes []string
	// Unread are the ebuilds of the packages that the rules of the file name whose metadata could not be read, and why:
	// Fix does not judge the flags of those rules.
	Unread []string
}

// fixFiles are the files that Fix rewrites, in /etc/portage, with the kind of file each is: the package files, then
// make.conf.
func fixFiles() [][2]string {
	files := make([][2]string, 0, len(userFiles()))
	for _, file := range userFiles() {
		files = append(files, [2]string{file.name, file.name})
	}

	return append(files, [2]string{path.Join("profile", providedFile), providedFile},
		[2]string{makeConfKind, makeConfKind})
}

// Fix rewrites the package files of /etc/portage in one format: the lines of an atom joined, the
// rules ordered by atom, the values by name, lines no longer than 130 columns, each comment above its rule. It
// takes away what changes nothing: values repeated or undone later in their rule, lines that repeat others, and from
// package.use the flags that no version of the package declares, and those whose USE the rest of the configuration
// already gives. A file whose new content would change what Portage does for a version it names, as glus computes
// it, is left as it is.
//
// Fix judges the files of a directory from the last that Portage reads to the first, each with those after it as
// Fix leaves them: a flag that two files set alike goes from the later, as a local file that repeats a shared one.
// It judges them all again while a flag goes, so that a second Fix finds nothing to take away.
func (c *Config) Fix(ctx context.Context, opts FixOptions) ([]FileFix, error) {
	cfg := *c
	cfg.twins = c.twinFiles()

	fixer := &fixer{
		cfg: &cfg, ebuilds: opts.Ebuilds, declaring: nil, baseline: nil, all: nil, uses: map[string]*fixedUse{},
		confs: map[string]*fixedConf{}, done: map[string]bool{}, changes: 0, opts: opts,
	}
	if fixer.ebuilds == nil {
		fixer.ebuilds = NewEbuilds()
	}

	// A file that cannot be read may undo a flag that seems to change nothing without it.
	if len(c.Unread()) > 0 {
		fixer.opts.KeepRedundant = true
	}

	fixes := []FileFix{}

	var groups []int

	for _, pair := range fixFiles() {
		groups = append(groups, len(fixes))

		for _, file := range slices.Backward(c.packageFiles(pair[0])) {
			err := ctx.Err()
			if err != nil {
				return fixes, fmt.Errorf("fix the configuration: %w", err)
			}

			if fix, told := fixer.fix(ctx, pair[1], file); told {
				fixes = append(fixes, fix)
			}
		}
	}

	err := fixer.again(ctx, fixes)

	// The files of a directory come in the order that Portage reads them, though judged the other way round.
	for index, first := range groups {
		last := len(fixes)
		if index+1 < len(groups) {
			last = groups[index+1]
		}

		slices.Reverse(fixes[first:last])
	}

	return fixes, err
}

// Unread tells the files and directories of /etc/portage that are there and cannot be read, as a link to a file system
// that is not mounted. Load leaves them out, as Portage does with such a link: what they set is unknown.
func (c *Config) Unread() []string {
	var unread []string

	tell := func(err error) {
		if err != nil {
			unread = append(unread, "the configuration is incomplete: "+err.Error())
		}
	}

	for _, name := range []string{
		keywordsFile, keywordsGroup, maskFile, unmaskFile, licenseFile, useFile, envFile, "env", "profile", makeConfKind,
	} {
		name = path.Join(userConfigDir, name)

		_, err := c.root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		// Files leaves out a missing target, such as a broken link; other errors come from Files below.
		_, err = c.root.Stat(name)
		if fsroot.Absent(err) {
			tell(err)
		}

		for file, fileErr := range conffile.Files(c.root, name) {
			if fileErr == nil {
				_, fileErr = c.root.ReadFile(file)
			}

			tell(fileErr)
		}
	}

	return unread
}

// packageFiles are the files of the package file or directory name of /etc/portage, in the order Portage reads
// them.
func (c *Config) packageFiles(name string) []string {
	var files []string

	for file, err := range conffile.Files(c.root, path.Join(userConfigDir, name)) {
		if err == nil {
			files = append(files, file)
		}
	}

	return files
}

// twinFiles are, by file that Fix rewrites, the paths that lead to it when there are several, as those below
// package.accept_keywords when it is a link to package.keywords: Portage reads such a file once by each.
func (c *Config) twinFiles() map[string][]string {
	paths := map[string][]string{}

	for _, pair := range fixFiles() {
		for _, file := range c.packageFiles(pair[0]) {
			resolved, err := c.root.Realpath(file)
			if err == nil {
				paths[resolved] = append(paths[resolved], file)
			}
		}
	}

	twins := map[string][]string{}

	for _, files := range paths {
		if len(files) > 1 {
			for _, file := range files {
				twins[file] = files
			}
		}
	}

	return twins
}

type fixer struct {
	cfg     *Config
	ebuilds *Ebuilds
	// declaring are, by USE flag, the indexes of all of the versions that declare it: every version of the
	// repositories and the installed ones, which universe gathers once.
	declaring map[string][]int
	// baseline caches the USE of the versions of all with the configuration as it is.
	baseline map[int]string
	// uses and confs are the files of package.use and make.conf that the fix judged, for another round; changes
	// counts the files that it changed, as each round judges again those judged before the last change.
	uses  map[string]*fixedUse
	confs map[string]*fixedConf
	// done are the files that a path led to already, by each of their paths.
	done    map[string]bool
	all     []Version
	opts    FixOptions
	changes int
}

// fix fixes file, of kind, and tells whether there is something to tell of it: not of a file that is left without a
// reason, nor of one that a path before this one led to.
func (f *fixer) fix(ctx context.Context, kind, file string) (FileFix, bool) {
	reason, skip := f.opts.Skip(file)

	switch {
	case skip:
		return FileFix{
			File:     file,
			Before:   "",
			After:    "",
			Kept:     reason,
			Findings: nil,
			Notes:    nil,
			Unread:   nil,
		}, reason != ""
	case f.done[file]:
		return FileFix{File: "", Before: "", After: "", Kept: "", Findings: nil, Notes: nil, Unread: nil}, false
	}

	for _, twin := range f.cfg.twins[file] {
		f.done[twin] = true
	}

	if kind == makeConfKind {
		return f.makeConf(ctx, file), true
	}

	return f.file(kind, file), true
}

// again judges the flags of the files of fixes once more, as long as one goes: a flag that a file needed while
// another set it apart may change nothing once a fix took that other away, wherever Portage reads it.
func (f *fixer) again(ctx context.Context, fixes []FileFix) error {
	for more := true; more; {
		more = false

		for index := range fixes {
			err := ctx.Err()
			if err != nil {
				return fmt.Errorf("fix the configuration: %w", err)
			}

			fix := &fixes[index]
			if use := f.uses[fix.File]; use != nil && use.judged < f.changes {
				more = f.useAgain(fix, use) || more
			} else if conf := f.confs[fix.File]; conf != nil && conf.judged < f.changes {
				more = f.makeConfAgain(ctx, fix, conf) || more
			}
		}
	}

	return nil
}

// useAgain judges once more the flags of a file of package.use that a fix changed, and tells whether one went.
func (f *fixer) useAgain(fix *FileFix, use *fixedUse) bool {
	found := len(use.doc.findings)

	f.simplify(use.doc)

	use.judged = f.changes
	if len(use.doc.findings) == found {
		return false
	}

	after, change := f.render(use.doc, fix.File, fix.After, use.named)
	if change != "" {
		// What the first fix wrote stays, and no other round judges the file.
		delete(f.uses, fix.File)

		return false
	}

	fix.After, fix.Findings = after, use.doc.findings
	f.apply(f.cfg.with(fix.File, after))
	use.judged = f.changes

	return true
}

// apply takes cfg for the configuration as the fix leaves it.
func (f *fixer) apply(cfg *Config) {
	f.cfg = cfg
	f.changes++
}

// read reads file into a fix that changes nothing yet, and tells whether it could: the fix tells why not.
func (f *fixer) read(file string) (FileFix, bool) {
	fix := FileFix{File: file, Before: "", After: "", Kept: "", Findings: nil, Notes: nil, Unread: nil}

	content, err := f.cfg.root.ReadFile(file)
	if err != nil {
		fix.Kept = "it cannot be read: " + err.Error()

		return fix, false
	}

	fix.Before, fix.After = string(content), string(content)

	return fix, true
}

// file fixes file, a package file of kind.
func (f *fixer) file(kind, file string) FileFix {
	fix, read := f.read(file)
	if !read {
		return fix
	}

	named, unread := f.named(parseDocument(file, kind, fix.Before))
	fix.Unread = unread

	doc := parseDocument(file, kind, fix.Before)
	if kind == useFile {
		f.simplify(doc)
	}

	after, change := f.render(doc, file, fix.Before, named)
	if change != "" {
		fix.Kept = "a fix would change " + change

		return fix
	}

	if after != fix.Before {
		fix.After, fix.Findings = after, doc.findings
		f.apply(f.cfg.with(file, after))
	}

	if kind == useFile && !f.opts.KeepRedundant {
		f.uses[file] = &fixedUse{doc: doc, named: named, judged: f.changes}
	}

	return fix
}

// render writes doc in place of before, and tells what it would change for the versions named: sorted by atom, or
// else with the rules of a package and those with wildcards in their order, when it may decide.
func (f *fixer) render(doc *document, file, before string, named []Version) (string, string) {
	after := doc.render(doc.orderMatters())
	if after == before {
		return after, ""
	}

	return after, f.change(doc.kind, file, after, named)
}

// fixedUse is a file of package.use as a fix leaves it, with the versions that it names, and the files that the
// fix had changed when it last judged it.
type fixedUse struct {
	doc    *document
	named  []Version
	judged int
}

// fixedConf is a file of make.conf as a fix leaves it, and the files that the fix had changed when it last judged
// it.
type fixedConf struct {
	conf   *makeConfFile
	judged int
}

// named are the versions that the rules of doc may apply to: those of the packages it names, and with a rule with
// wildcards every installed package. It returns too the ebuilds of those packages that could not be read.
func (f *fixer) named(doc *document) ([]Version, []string) {
	var (
		versions []Version
		unread   []string
	)

	seen := map[string]bool{}
	wild := false

	for _, item := range doc.rules {
		switch {
		case item.verbatim != "" || item.dep.Name == "":
		case item.dep.Wildcard:
			wild = true
		case !seen[item.dep.CP()]:
			seen[item.dep.CP()] = true
			ebuilds, _ := f.versionsOf(item.dep.CP())
			versions = append(versions, ebuilds...)
			unread = append(unread, f.ebuilds.unread[item.dep.CP()]...)
		}
	}

	for _, installed := range f.opts.Installed {
		if wild || seen[installed.Match.CPV.CP()] {
			versions = append(versions, installed)
		}
	}

	return versions, unread
}

func errorTexts(errs []error) []string {
	texts := make([]string, 0, len(errs))
	for _, err := range errs {
		texts = append(texts, err.Error())
	}

	return texts
}

// versionsOf are the versions of the package name, "category/name", in the repositories, and whether all of them
// could be read.
func (f *fixer) versionsOf(name string) ([]Version, bool) {
	versions, read := f.ebuilds.versions[name]
	if !read {
		ebuilds, errs := readEbuilds(f.cfg.repos, name)
		for _, ebuild := range ebuilds {
			versions = append(versions, EbuildVersion(ebuild))
		}

		f.ebuilds.versions[name] = versions
		f.ebuilds.unread[name] = errorTexts(errs)
	}

	return versions, len(f.ebuilds.unread[name]) == 0
}

// matching are the versions, of the repositories and installed, that dep matches, and whether all of them could be
// read.
func (f *fixer) matching(dep atom.Dep) ([]Version, bool) {
	ebuilds, read := f.versionsOf(dep.CP())

	var versions []Version

	for _, version := range slices.Concat(ebuilds, f.opts.Installed) {
		if version.Match.CPV.CP() == dep.CP() && dep.Matches(version.Match) {
			versions = append(versions, version)
		}
	}

	return versions, read
}

// change tells what the content after of file, of kind, changes for the versions named, or nothing.
func (f *fixer) change(kind, file, after string, named []Version) string {
	fixed := f.cfg.with(file, after)

	for _, version := range named {
		before, now := effect(f.cfg, kind, version), effect(fixed, kind, version)
		if before != now {
			return fmt.Sprintf("%s of %s from %q to %q", kind, version.Match.CPV, before, now)
		}
	}

	return ""
}

// effect is what the package files of kind of cfg do to version: its USE, the keywords or licenses it misses,
// whether a mask holds, or the files of package.env that apply to it.
func effect(cfg *Config, kind string, version Version) string {
	switch kind {
	case useFile:
		use, _ := cfg.Use(version)

		return strings.Join(use, " ")
	case keywordsFile, keywordsGroup:
		return strings.Join(cfg.missingKeywords(version.Match, version.Keywords), " ")
	case licenseFile:
		use, _ := cfg.Use(version)

		return strings.Join(cfg.missingLicenses(version.Match, version.License, use), " ")
	case maskFile, unmaskFile:
		_, masked := cfg.maskAtom(version.Match)

		return strconv.FormatBool(masked)
	case envFile:
		names := slices.Clone(cfg.use.envGlobal)
		for _, found := range cfg.use.env.bySpecificity(version.Match) {
			names = append(names, found.values...)
		}

		return strings.Join(names, " ")
	default:
		return ""
	}
}

// simplify takes away from doc, a file of package.use, the flags that no version its rule matches declares, and
// unless kept, those that leave the USE of every such version as it is: one at a time, each judged with those
// taken away before it, so that of two flags that only repeat each other one stays. Rules with wildcards are not
// judged, nor the flags of a NAME: that a fix keeps whole.
func (f *fixer) simplify(doc *document) {
	file := f.packageUse(doc)

	for index := range doc.rules {
		item := &doc.rules[index]
		if item.verbatim != "" || item.dep.Name == "" || item.dep.Wildcard {
			continue
		}

		versions, read := f.matching(item.dep)
		if !read || len(versions) == 0 {
			continue
		}

		f.dropUnused(doc, item, versions)
		file.rendered[index] = file.render(*item)

		if !f.opts.KeepRedundant {
			f.dropRedundant(file, index, versions)
		}
	}

	doc.dropEmpty()
}

// judged tells whether simplify judges the flag tok: not "-*", a "name_*", or one of a NAME: kept whole, nor test,
// which RESTRICT of the ebuild turns off too, and Use leaves that aside.
func judged(tok token) bool {
	name := tok.name()
	if tok.reset() || strings.HasSuffix(name, "*") || name == testFlag {
		return false
	}

	for _, kept := range []string{"cpu_flags_x86_", "qemu_softmmu_targets_", "ruby_targets_"} {
		if strings.HasPrefix(name, kept) {
			return false
		}
	}

	return true
}

// dropUnused takes away the flags of item that no version of versions declares, but those that every ebuild may
// use without declaring them.
func (f *fixer) dropUnused(doc *document, item *rule, versions []Version) {
	declared := map[string]bool{}

	for _, version := range versions {
		for _, flag := range version.IUSE {
			declared[flag] = true
		}
	}

	item.tokens = slices.DeleteFunc(item.tokens, func(tok token) bool {
		name := tok.name()
		if !judged(tok) || declared[name] || f.cfg.implicitFlag(name) {
			return false
		}

		doc.drop(item.atom+" "+tok.String(), tok.number, FindingUnused, "no version it matches has the USE flag "+
			name+": "+versionList(versions))

		return true
	})
}

// dropRedundant takes away the flags of the rule at index whose USE the rest of the configuration gives.
func (f *fixer) dropRedundant(file *packageUse, index int, versions []Version) {
	item := &file.doc.rules[index]
	user, _ := splitPackageUse(file.lines(index, nil))

	want := make([]string, 0, len(versions))

	for _, version := range versions {
		use, computed := f.cfg.useWith(version, user)
		if !computed {
			return
		}

		want = append(want, strings.Join(use, " "))
	}

	for position := 0; position < len(item.tokens); {
		tok := item.tokens[position]
		candidate := *item
		candidate.tokens = slices.Delete(slices.Clone(item.tokens), position, position+1)

		if !judged(tok) || !f.sameUse(file.lines(index, file.render(candidate)), versions, want) {
			position++

			continue
		}

		item.tokens = candidate.tokens
		file.rendered[index] = file.render(*item)
		file.doc.drop(item.atom+" "+tok.String(), tok.number, FindingRedundant,
			"the rest of the configuration already gives the USE of "+versionList(versions))
	}
}

// sameUse tells whether the lines of package.use leave the USE of versions as want.
func (f *fixer) sameUse(lines []line, versions []Version, want []string) bool {
	user, _ := splitPackageUse(lines)

	for position, version := range versions {
		use, _ := f.cfg.useWith(version, user)
		if strings.Join(use, " ") != want[position] {
			return false
		}
	}

	return true
}

// packageUse is package.use of /etc/portage with the rules of a file of it as a fix leaves them.
type packageUse struct {
	doc *document
	// before and after are the lines of the files that Portage reads before and after doc.
	before, after []line
	// rendered are the lines of each rule of doc.
	rendered [][]line
}

func (f *fixer) packageUse(doc *document) *packageUse {
	file := &packageUse{doc: doc, before: nil, after: nil, rendered: make([][]line, 0, len(doc.rules))}
	seen := false

	for _, item := range f.cfg.userLines(useFile) {
		switch {
		case item.source == doc.source:
			seen = true
		case seen:
			file.after = append(file.after, item)
		default:
			file.before = append(file.before, item)
		}
	}

	for _, item := range doc.rules {
		file.rendered = append(file.rendered, file.render(item))
	}

	return file
}

// render are the lines of item.
func (p *packageUse) render(item rule) []line {
	texts := p.doc.lines(item)
	lines := make([]line, 0, len(texts))

	for _, text := range texts {
		lines = append(lines, line{text: text, source: p.doc.source, number: item.number})
	}

	return lines
}

// lines are the lines of package.use in the order Portage reads them, with those of the rule at index replaced
// by replaced, unless nil.
func (p *packageUse) lines(index int, replaced []line) []line {
	parts := slices.Clone(p.rendered)
	if replaced != nil {
		parts[index] = replaced
	}

	return slices.Concat(p.before, slices.Concat(parts...), p.after)
}

// versionList names versions, as Check does.
func versionList(versions []Version) string {
	names := make([]string, 0, len(versions))

	for _, version := range versions {
		name := version.Match.CPV.String()
		if version.Match.Repo != "" {
			name += "::" + version.Match.Repo
		}

		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return shortList(names, ", ")
}

// shortList joins the first names with separator, and tells how many more there are.
func shortList(names []string, separator string) string {
	if len(names) <= namesShown {
		return strings.Join(names, separator)
	}

	return strings.Join(names[:namesShown], separator) + " and " + strconv.Itoa(len(names)-namesShown) + " more"
}
