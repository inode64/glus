// Package config reads the configuration that decides which ebuilds emerge may install: make.conf, the profile
// stack, the masks of repositories, profiles and /etc/portage, accepted keywords and licenses, and package sets.
// It follows Portage's rules, so that its answers match emerge's.
package config

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

const (
	makeGlobals = "/usr/share/portage/config/make.globals"
	legacyConf  = "/etc/make.conf"
	// profileEnv is what env-update writes from /etc/env.d, the lowest layer of Portage's variables.
	profileEnv    = "/etc/profile.env"
	makeConf      = "/etc/portage/make.conf"
	userConfigDir = "/etc/portage"
	// newestEAPI is the newest EAPI that Portage supports, as portage.const.EAPI says.
	newestEAPI = 9
	// defaultAcceptLicense is what Portage accepts when nothing sets ACCEPT_LICENSE.
	defaultAcceptLicense = "* -@EULA"
	keyAcceptKeywords    = "ACCEPT_KEYWORDS"
	keyAcceptLicense     = "ACCEPT_LICENSE"
	keyConfigProtect     = "CONFIG_PROTECT"
	keyConfigProtectMask = "CONFIG_PROTECT_MASK"
	keyUse               = "USE"
	// anyKeyword accepts an ebuild whatever its KEYWORDS, even none.
	anyKeyword = "**"
)

// Config is the configuration of one system.
type Config struct {
	root  *fsroot.Root
	repos *repo.Set
	// use holds what Use computes the USE of a package from.
	use *useConfig
	// overrides hold, by file, what a fix would write in package files of /etc/portage and in make.conf, which the
	// configuration takes in place of what they hold.
	overrides map[string]string
	// twins are, by file of overrides, the paths that lead to it when there are several.
	twins map[string][]string
	// layers are the variables of each source, which the USE of a package is computed from.
	layers varLayers
	// nodes are the directories of the profile, from the base up.
	nodes []profileNode
	// Vars are the variables of make.globals, the profile and make.conf, in that order of precedence.
	Vars           map[string]string
	licenseGroups  map[string][]string
	masks          *depIndex
	unmasks        *depIndex
	acceptKeywords *depIndex
	// profileAcceptKeywords are the package.accept_keywords files of each profile directory, which Portage
	// orders by specificity each on its own.
	profileAcceptKeywords []*depIndex
	packageLicense        *depIndex
	// Arch is the profile's ARCH.
	Arch string
	// Warnings are lines Portage would also skip with a warning, such as invalid atoms.
	Warnings []string
	keywords []string
	// acceptLicense is the effective ACCEPT_LICENSE, with the "*/*" lines of package.license, and confLicense the one
	// without them.
	acceptLicense, confLicense []string
	systemSet                  []line
	profileSet                 []line
	profileDirs                []string
	// provided are the versions that package.provided lists as installed by hand.
	provided []atom.CPV
	// userDefaultKeywords are what a package.accept_keywords line of /etc/portage without keywords accepts.
	userDefaultKeywords []string
	configProtect       []string
	configProtectMask   []string
	// iuseImplicit, useExpandImplicit and useExpandUnprefixed are the incremental profile variables that tell the
	// USE flags every ebuild may use without declaring them, and how USE_EXPAND variables name their flags.
	iuseImplicit        []string
	useExpandImplicit   []string
	useExpandUnprefixed []string
}

// varLayers are the variables of env.d, make.globals, each directory of the profile and make.conf, each as its own
// file sets them.
type varLayers struct {
	envD, globals, conf map[string]string
	nodes               []map[string]string
}

// Load reads the configuration of the system mounted at root.
func Load(root *fsroot.Root) (*Config, error) {
	globals, err := readVars(root, makeGlobals, nil)
	if err != nil {
		return nil, err
	}

	early, err := readConf(root, globals)
	if err != nil {
		return nil, err
	}

	repos, err := repo.Load(root, merge(globals, early))
	if err != nil {
		return nil, fmt.Errorf("repositories: %w", err)
	}

	nodes, err := loadProfile(root, repos)
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		root: root, repos: repos, Vars: nil, licenseGroups: map[string][]string{}, masks: nil, unmasks: nil,
		acceptKeywords: nil, profileAcceptKeywords: nil, packageLicense: nil, Arch: "", Warnings: nil,
		keywords: nil, acceptLicense: nil, confLicense: nil, systemSet: nil, profileSet: nil, profileDirs: nil,
		provided:            nil,
		userDefaultKeywords: nil, configProtect: nil, configProtectMask: nil, iuseImplicit: nil, useExpandImplicit: nil,
		useExpandUnprefixed: nil, layers: varLayers{envD: nil, globals: nil, conf: nil, nodes: nil}, use: nil,
		overrides: nil, twins: nil, nodes: nodes,
	}

	err = cfg.loadVars(globals, nodes)
	if err != nil {
		return nil, err
	}

	cfg.loadLicenseGroups()
	cfg.loadMasks(nodes)
	cfg.loadPackageFiles(nodes)
	cfg.loadSets(nodes)
	cfg.loadProvided(nodes)
	cfg.loadUse(nodes)

	return cfg, nil
}

// Vars reads the variables of make.globals and make.conf within root, the latter winning. Unlike Load, it reads no
// profile, so it needs neither a profile nor a repository: it suits the variables that profiles leave to the
// system, such as DISTDIR and PKGDIR. A missing file sets nothing.
func Vars(root *fsroot.Root) (map[string]string, error) {
	globals, err := readVars(root, makeGlobals, nil)
	if err != nil {
		return nil, err
	}

	conf, err := readConf(root, globals)
	if err != nil {
		return nil, err
	}

	return merge(globals, conf), nil
}

// Repos are the configured repositories.
func (c *Config) Repos() *repo.Set {
	return c.repos
}

// AcceptKeywords is the effective ACCEPT_KEYWORDS.
func (c *Config) AcceptKeywords() []string {
	return c.keywords
}

// ConfigProtect are the protected paths, CONFIG_PROTECT: Portage installs a new version of a file below them
// next to it, as ._cfg0000_NAME, rather than over it.
func (c *Config) ConfigProtect() []string {
	return c.configProtect
}

// ConfigProtectMask are the paths of CONFIG_PROTECT_MASK, which Portage overwrites even below a protected path.
func (c *Config) ConfigProtectMask() []string {
	return c.configProtectMask
}

// Covers is the length of the longest of paths that is name or a directory above it, 0 for none. Of CONFIG_PROTECT
// and CONFIG_PROTECT_MASK, the one that covers a path more closely decides for it, as in Portage.
func Covers(paths []string, name string) int {
	longest := 0

	for _, covering := range paths {
		covering = fsroot.Clean(covering)
		if fsroot.Within(name, covering) {
			longest = max(longest, len(covering))
		}
	}

	return longest
}

// Protected tells whether Portage protects name, whose CONFIG_PROTECT and CONFIG_PROTECT_MASK are protect and mask:
// a protected path covers it, more closely than a masked one.
func Protected(name string, protect, mask []string) bool {
	protected := Covers(protect, name)

	return protected > 0 && protected > Covers(mask, name)
}

// ProfileDirs are the directories of the profile stack, from the most general.
func (c *Config) ProfileDirs() []string {
	return c.profileDirs
}

func readConf(root *fsroot.Root, expand map[string]string) (map[string]string, error) {
	return readConfAt(root, expand, "")
}

func readConfAt(root *fsroot.Root, expand map[string]string, prefix string) (map[string]string, error) {
	legacy, err := readVars(root, path.Join(prefix, legacyConf), expand)
	if err != nil {
		return nil, err
	}

	conf, err := readVars(root, path.Join(prefix, makeConf), merge(expand, legacy))
	if err != nil {
		return nil, err
	}

	return merge(legacy, conf), nil
}

// readDefaults reads the make.defaults of each directory of the profile, nodes, into c.layers.nodes, and returns their
// variables, those of the last directory that sets each winning. As Portage does, a make.defaults sees the variables
// of those before it but USE, so that a USE="${USE} ..." adds nothing of its parents.
func (c *Config) readDefaults(globals map[string]string, nodes []profileNode) (map[string]string, error) {
	defaults := map[string]string{}

	for _, node := range nodes {
		c.profileDirs = append(c.profileDirs, node.dir)

		expand := merge(globals, defaults)
		delete(expand, keyUse)

		values, err := readVars(c.root, path.Join(node.dir, "make.defaults"), expand)
		if err != nil {
			return nil, err
		}

		c.layers.nodes = append(c.layers.nodes, values)
		maps.Copy(defaults, values)
	}

	return defaults, nil
}

// confExpand are the variables that make.conf sees: those of make.globals and the profile, with the USE of the last
// make.defaults alone, if that sets it, as Portage leaves it.
func confExpand(globals, defaults map[string]string, nodes []map[string]string) map[string]string {
	expand := merge(globals, defaults)
	delete(expand, keyUse)

	if len(nodes) > 0 {
		if use, set := nodes[len(nodes)-1][keyUse]; set {
			expand[keyUse] = use
		}
	}

	return expand
}

// loadVars stacks make.globals, the make.defaults of the profile and make.conf. ACCEPT_KEYWORDS is incremental
// across all of them; ACCEPT_LICENSE is incremental between the three layers only, as in Portage. CONFIG_PROTECT
// and CONFIG_PROTECT_MASK are incremental too, from profile.env up; the environment, which Portage stacks last,
// does not count.
func (c *Config) loadVars(globals map[string]string, nodes []profileNode) error {
	var profileKeywords []string

	// Read as in Environment.
	envD, envErr := ReadVars(c.root, profileEnv, nil)
	if envErr != nil {
		return envErr
	}

	defaults, err := c.readDefaults(globals, nodes)
	if err != nil {
		return err
	}

	for _, values := range c.layers.nodes {
		profileKeywords = append(profileKeywords, strings.Fields(values[keyAcceptKeywords])...)
	}

	conf, err := readConf(c.root, confExpand(globals, defaults, c.layers.nodes))
	if err != nil {
		return err
	}

	layers := slices.Concat([]map[string]string{envD, globals}, c.layers.nodes)
	c.layers.envD, c.layers.globals, c.layers.conf = envD, globals, conf

	layers = append(layers, conf)
	c.configProtect = stackVar(keyConfigProtect, layers)
	c.configProtectMask = stackVar(keyConfigProtectMask, layers)
	c.iuseImplicit = stackVar("IUSE_IMPLICIT", layers)
	c.useExpandImplicit = stackVar("USE_EXPAND_IMPLICIT", layers)
	c.useExpandUnprefixed = stackVar("USE_EXPAND_UNPREFIXED", layers)
	c.Vars = merge(merge(globals, defaults), conf)
	c.Arch = c.Vars[keyArch]
	c.keywords = incremental(slices.Concat(strings.Fields(globals[keyAcceptKeywords]), profileKeywords,
		strings.Fields(conf[keyAcceptKeywords])))
	// As in Portage, the profile's keywords, not make.conf's, decide what the lines of /etc/portage accept.
	c.userDefaultKeywords = testingOf(profileKeywords)

	c.confLicense = slices.Concat(strings.Fields(globals[keyAcceptLicense]),
		strings.Fields(defaults[keyAcceptLicense]), strings.Fields(conf[keyAcceptLicense]))

	return nil
}

// stackVar is the value of the incremental variable key across layers, from the lowest.
func stackVar(key string, layers []map[string]string) []string {
	tokens := make([]string, 0, len(layers))

	for _, layer := range layers {
		tokens = append(tokens, strings.Fields(layer[key])...)
	}

	return incremental(tokens)
}

// testingOf are the testing keywords of the stable ones, such as ~amd64 for amd64.
func testingOf(keywords []string) []string {
	var testing []string

	for _, keyword := range keywords {
		if !strings.HasPrefix(keyword, "~") && !strings.HasPrefix(keyword, "-") {
			testing = append(testing, "~"+keyword)
		}
	}

	return testing
}

// pruneIncremental keeps what follows the last "*" or "-*", as Portage's prune_incremental.
func pruneIncremental(tokens []string) []string {
	for position, token := range slices.Backward(tokens) {
		switch token {
		case "*":
			return tokens[position:]
		case resetToken:
			if position == len(tokens)-1 {
				return []string{resetToken}
			}

			return tokens[position+1:]
		}
	}

	return tokens
}

func (c *Config) loadLicenseGroups() {
	files := make([]string, 0, len(c.repos.Repos())+1)
	for _, item := range c.repos.Repos() {
		files = append(files, path.Join(item.Location, profilesDir, "license_groups"))
	}

	// Portage's LicenseManager reads the groups of /etc/portage after those of the repositories, and adds to them.
	for _, file := range append(files, path.Join(userConfigDir, "license_groups")) {
		for _, group := range readLines(c.root, file) {
			words := strings.Fields(group.text)
			c.licenseGroups[words[0]] = append(c.licenseGroups[words[0]], words[1:]...)
		}
	}
}

// loadMasks stacks the masks as Portage's MaskManager: each repository's profiles/package.mask, joined with its
// masters' and restricted to its own packages, then the profile's, then /etc/portage/package.mask. Its unmasks are
// those of each repository, of the profile and of /etc/portage.
func (c *Config) loadMasks(nodes []profileNode) {
	repos := c.repos.Repos()
	repoMasks, repoUnmasks := make([]line, 0, len(repos)), make([]line, 0, len(repos))

	for _, item := range repos {
		repoMasks = append(repoMasks, c.repoMasks(item)...)
		repoUnmasks = append(repoUnmasks, c.repoUnmasks(item)...)
	}

	profileMasks := make([][]line, 0, len(nodes))
	profileUnmasks := make([][]line, 0, len(nodes))

	for _, node := range nodes {
		profileMasks = append(profileMasks, readLines(c.root, path.Join(node.dir, maskFile)))
		profileUnmasks = append(profileUnmasks, readLines(c.root, path.Join(node.dir, unmaskFile)))
	}

	userMasks := c.userLines(maskFile)
	userUnmasks := c.userLines(unmaskFile)

	masks := stackMasks([][]line{repoMasks, stackMasks(profileMasks, false), userMasks}, true)
	unmasks := stackMasks([][]line{repoUnmasks, stackMasks(profileUnmasks, false), userUnmasks}, true)

	// Portage takes the build of a binary package in the masks of a profile only when the layout.conf of its
	// repository says so; a profile hardly names a build, and these are read as /etc/portage/package.mask is.
	c.masks = newIndex(masks, true, syntax{whole: true, noUse: false, build: true}, c.warn)
	c.unmasks = newIndex(unmasks, true, syntax{whole: true, noUse: false, build: true}, c.warn)
}

// repoMasks are the masks of a repository, joined with its masters' and restricted to its own packages. A
// repository without a profiles directory has none of its own but takes its masters', as in Portage.
func (c *Config) repoMasks(item *repo.Repo) []line {
	own := readLines(c.root, path.Join(item.Location, profilesDir, maskFile))

	var lists [][]line

	for _, masterName := range item.Masters {
		if master := c.repos.Get(masterName); master != nil {
			masterLines := readLines(c.root, path.Join(master.Location, profilesDir, maskFile))
			lists = append(lists, stackMasks([][]line{masterLines, own}, false))
		}
	}

	if len(lists) == 0 {
		lists = [][]line{stackMasks([][]line{own}, false)}
	}

	return ofRepo(stack(lists, false), item.Name)
}

// repoUnmasks are the lines of the profiles/package.unmask of a repository, restricted to its own packages. The PMS
// has no such file: Portage reads it when the repository has a format of Portage's, or names none, or its EAPI lets
// its files be directories.
func (c *Config) repoUnmasks(item *repo.Repo) []line {
	dir := path.Join(item.Location, profilesDir)
	if len(item.ProfileFormats) > 0 && !eapiAtLeast(firstWord(c.root, path.Join(dir, "eapi")), minEAPIProfileDirs) &&
		!slices.ContainsFunc(
			item.ProfileFormats,
			func(name string) bool { return strings.HasPrefix(name, "portage-") },
		) {
		return nil
	}

	return ofRepo(stackMasks([][]line{readLines(c.root, path.Join(dir, unmaskFile))}, false), item.Name)
}

// ofRepo restricts the atoms of lines, which it changes, to the packages of the repository name.
func ofRepo(lines []line, name string) []line {
	for position, item := range lines {
		if !strings.HasPrefix(item.text, "-") && !strings.Contains(item.text, "::") {
			lines[position].text += "::" + name
		}
	}

	return lines
}

func (c *Config) loadPackageFiles(nodes []profileNode) {
	c.profileAcceptKeywords = make([]*depIndex, 0, len(nodes))
	for _, node := range nodes {
		lines := readLines(c.root, path.Join(node.dir, keywordsGroup))
		c.profileAcceptKeywords = append(c.profileAcceptKeywords,
			newIndex(lines, false, syntax{whole: false, noUse: true, build: false}, c.warn))
	}

	userKeywords := slices.Concat(c.userLines(keywordsFile), c.userLines(keywordsGroup))

	c.acceptKeywords = newIndex(userKeywords, true, syntax{whole: false, noUse: true, build: true}, c.warn)

	licenses, global := splitGlobal(c.userLines(licenseFile))
	c.packageLicense = newIndex(licenses, true, syntax{whole: false, noUse: false, build: false}, c.warn)

	c.acceptLicense = pruneIncremental(slices.Concat(c.confLicense, slices.Concat(global...)))
	if len(c.acceptLicense) == 0 {
		c.acceptLicense = strings.Fields(defaultAcceptLicense)
	}
}

// userLines are the lines of the package file or directory name of /etc/portage.
func (c *Config) userLines(name string) []line {
	return readLinesWith(c.root, path.Join(userConfigDir, name), c.overrides)
}

// with is the configuration with content in file, a package file of /etc/portage, as a fix would leave it.
func (c *Config) with(file, content string) *Config {
	clone := c.overridden(file, content)
	clone.loadMasks(c.nodes)
	clone.loadPackageFiles(c.nodes)
	clone.loadUse(c.nodes)

	return &clone
}

// withMakeConf is the configuration with content in file, a file of make.conf, as a fix would leave it: one that
// changes only the lists of USE flags there, which nothing but USE reads.
func (c *Config) withMakeConf(file, content string) (*Config, error) {
	clone := c.overridden(file, content)

	conf, _, err := clone.makeConf()
	if err != nil {
		return nil, err
	}

	use := *c.use
	use.setConf(c, conf)
	clone.layers.conf, clone.use, clone.Vars = conf, &use, merge(c.Vars, conf)

	return &clone, nil
}

// makeConf reads make.conf, with the overrides of c, as loadVars does: its variables, and where each file of it
// assigns them.
func (c *Config) makeConf() (map[string]string, []varSpan, error) {
	defaults := map[string]string{}
	for _, values := range c.layers.nodes {
		maps.Copy(defaults, values)
	}

	legacy, err := readVars(c.root, legacyConf, confExpand(c.layers.globals, defaults, c.layers.nodes))
	if err != nil {
		return nil, nil, err
	}

	parser := &varParser{
		root: c.root, expand: merge(confExpand(c.layers.globals, defaults, c.layers.nodes), legacy),
		values: map[string]string{}, overrides: c.overrides, spans: nil, refs: nil, depth: 0, shell: false,
	}

	err = parser.readPath(makeConf)
	if err != nil {
		return nil, nil, err
	}

	return merge(legacy, parser.values), parser.spans, nil
}

// overridden is a copy of c with content in file.
func (c *Config) overridden(file, content string) Config {
	clone := *c
	clone.overrides = maps.Clone(c.overrides)

	if clone.overrides == nil {
		clone.overrides = map[string]string{}
	}

	clone.overrides[file] = content
	for _, twin := range c.twins[file] {
		clone.overrides[twin] = content
	}

	clone.Warnings = slices.Clone(c.Warnings)

	return clone
}

// warn records a skipped line once, however many times the sets that hold it are resolved.
func (c *Config) warn(item line, err error) {
	warning := item.source + ": " + err.Error()
	if !slices.Contains(c.Warnings, warning) {
		c.Warnings = append(c.Warnings, warning)
	}
}

func merge(base, over map[string]string) map[string]string {
	merged := maps.Clone(base)
	if merged == nil {
		merged = map[string]string{}
	}

	maps.Copy(merged, over)

	return merged
}

// SupportedEAPI reports whether Portage can install an ebuild of this EAPI.
func SupportedEAPI(eapi string) bool {
	number, err := strconv.Atoi(cmp.Or(eapi, "0"))

	return err == nil && number >= 0 && number <= newestEAPI && strconv.Itoa(number) == cmp.Or(eapi, "0")
}
