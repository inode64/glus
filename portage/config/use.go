package config

import (
	"cmp"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

// The files of a profile directory, and of the profiles directory of a repository, that force, mask and set the USE
// flags of packages, and the variables that Portage computes USE from.
const (
	useMaskFile                 = "use.mask"
	useForceFile                = "use.force"
	useStableMaskFile           = "use.stable.mask"
	useStableForceFile          = "use.stable.force"
	useStableFile               = "use.stable"
	packageUseMaskFile          = "package.use.mask"
	packageUseForceFile         = "package.use.force"
	packageUseStableMaskFile    = "package.use.stable.mask"
	packageUseStableForceFile   = "package.use.stable.force"
	packageUseStableFile        = "package.use.stable"
	keyUseExpand                = "USE_EXPAND"
	keyUseExpandValues          = "USE_EXPAND_VALUES_"
	keyProfileOnly              = "PROFILE_ONLY_VARIABLES"
	keyArch                     = "ARCH"
	keyFeatures                 = "FEATURES"
	testFlag                    = "test"
	defaultUseOrder             = "env:pkg:conf:defaults:pkginternal:features:repo:env.d"
	globalAtom                  = "*/*"
	wildcardSuffix              = "_*"
	minEAPIStableMasks          = 5
	minEAPIUseStable            = 9
	minEAPIProfileDirs          = 7
	minEAPINoProvided           = 7
	minEAPIIUSEEffective        = 5
	layerEnvD, layerRepo        = "env.d", "repo"
	layerFeatures, layerDefault = "features", "defaults"
	layerInternal, layerConf    = "pkginternal", "conf"
	layerPkg                    = "pkg"
)

// useFlagPattern is a valid USE flag, as Portage's _get_useflag_re has it.
var useFlagPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_@-]*$`)

// Version is a version of a package that the configuration applies to: an ebuild of a repository, or an installed
// package.
type Version struct {
	Match atom.Match
	// EAPI is the EAPI of the version: before EAPI 5 Portage takes as implicit flags that Use does not know.
	EAPI string
	// License is the LICENSE of the version.
	License string
	// IUSE are the flags that the version declares, without their sign, and IUSEDefaults those that carry a
	// default, with its sign, as repo.Ebuild holds them.
	IUSE, IUSEDefaults []string
	// Keywords are the KEYWORDS of the version, which tell whether the stable masks and forces apply to it.
	Keywords []string
}

// EbuildVersion is the version that an ebuild is.
func EbuildVersion(ebuild repo.Ebuild) Version {
	return Version{
		Match: ebuild.Match(), EAPI: ebuild.EAPI, License: ebuild.License, IUSE: ebuild.IUSE,
		IUSEDefaults: ebuild.IUSEDefaults, Keywords: ebuild.Keywords,
	}
}

// usePolicy holds the use.* and package.use.* files of a profile directory, or of the profiles directory of a
// repository.
type usePolicy struct {
	packageMask, packageForce, packageStableMask  *depIndex
	packageStableForce, packageUse, packageStable *depIndex
	mask, force, stableMask, stableForce, stable  []string
}

// useNode is a directory of the profile: its policy, and the USE of its make.defaults with the values of its
// USE_EXPAND variables as flags, as Portage folds them in.
type useNode struct {
	policy usePolicy
	use    []string
	// extended is the syntax of /etc/portage: "NAME:" prefixes the flags that follow it in its package.use files.
	extended bool
}

// useConfig is what Use computes the USE of a package from.
type useConfig struct {
	repos map[string]usePolicy
	// repoDefaults are the make.defaults of the profiles directory of each repository.
	repoDefaults map[string]map[string]string
	// user is package.use of /etc/portage but the "*/*" lines, which Portage moves into the USE of make.conf as
	// global; env is package.env but the "*/*" lines, whose files it folds into make.conf, and envGlobal those files.
	user, env *depIndex
	envGlobal []string
	// envSets caches the variables that files of /etc/portage/env set together, by their names, under envLock: a fix
	// computes USE from several goroutines. envExpand are the variables that the first of them expands.
	envSets   map[string]map[string]string
	envLock   *sync.Mutex
	envExpand map[string]string
	// envD and conf are the variables of env.d and make.conf, without those that only a profile may set, profileOnly;
	// defaults are those of the profile, stacked.
	envD, conf, defaults map[string]string
	profileOnly          []string
	nodes                []useNode
	// order are the layers of USE_ORDER, from the lowest to the highest.
	order []string
	// expand and unprefixed are USE_EXPAND and USE_EXPAND_UNPREFIXED, and effective is IUSE_EFFECTIVE without the
	// flags of each package.
	expand, unprefixed, effective []string
	// global are the flags of the "*/*" lines of package.use, and envUse those of the files of envGlobal, which come
	// after them.
	global, envUse []string
	// features are FEATURES but for package.env, whose test adds the flag test, and envFeatures those of envGlobal.
	features, envFeatures []string
}

// useLayer is one of the layers of USE_ORDER for a package: its USE and its variables.
type useLayer struct {
	vars map[string]string
	use  []string
}

// Use is the effective USE of target, as Portage's config.setcpv computes it in PORTAGE_USE, sorted: the layers of
// USE_ORDER, the USE_EXPAND variables, use.force and use.mask with their package and stable variants, and IUSE. It
// leaves out FEATURES=test with RESTRICT=test, which only changes the flag test, and the environment. It reports false
// for a version of an EAPI before 5, whose implicit flags glus does not know, or one whose EAPI it cannot read.
func (c *Config) Use(target Version) ([]string, bool) {
	return c.useWith(target, c.use.user)
}

// useWith is Use with user in place of package.use of /etc/portage.
func (c *Config) useWith(target Version, user *depIndex) ([]string, bool) {
	eapi, err := strconv.Atoi(target.EAPI)
	if err != nil || eapi < minEAPIIUSEEffective {
		return nil, false
	}

	return c.use.compute(c, target, user), true
}

// PackageVar is the value of name, a variable that is not incremental, such as MAKEOPTS, in a build of target: that of
// the files that package.env names for it, or else that of the configuration. The environment does not count.
func (c *Config) PackageVar(target Version, name string) string {
	value, found := c.use.pkgLayer(c, target, c.use.user).vars[name]
	if found {
		return value
	}

	return c.use.envExpand[name]
}

func (c *Config) loadUse(nodes []profileNode) {
	profileLayers := c.layers.nodes
	all := slices.Concat([]map[string]string{c.layers.envD, c.layers.globals}, profileLayers,
		[]map[string]string{c.layers.conf})

	profileOnly := stackVar(keyProfileOnly, profileLayers)

	use := &useConfig{
		repos: map[string]usePolicy{}, repoDefaults: map[string]map[string]string{}, user: nil, env: nil,
		envGlobal: nil, envSets: nil, envLock: nil, envExpand: nil, envD: without(c.layers.envD, profileOnly),
		conf: nil, defaults: map[string]string{}, profileOnly: profileOnly, nodes: nil,
		order: useOrder(c.Vars["USE_ORDER"]), expand: stackVar(keyUseExpand, all),
		unprefixed: c.useExpandUnprefixed, effective: nil, global: nil, envUse: nil,
		features: stackVar(keyFeatures, all), envFeatures: nil,
	}

	for _, layer := range profileLayers {
		maps.Copy(use.defaults, layer)
	}

	use.effective = c.iuseEffective(use.expand)
	defined := definedExpand(use.expand, all)

	for position, node := range nodes {
		extended := node.user && node.eapi == ""
		use.nodes = append(use.nodes, useNode{
			policy: c.readUsePolicy(node.dir, node.eapi, extended),
			use:    defaultsUse(profileLayers[position], use.unprefixed, defined), extended: extended,
		})
	}

	for _, item := range c.repos.Repos() {
		dir := path.Join(item.Location, profilesDir)
		use.repos[item.Name] = c.readUsePolicy(dir, cmp.Or(firstWord(c.root, path.Join(dir, "eapi")), "0"), false)

		values, err := readVars(c.root, path.Join(dir, "make.defaults"), c.layers.globals)
		if err == nil {
			use.repoDefaults[item.Name] = without(values, profileOnly)
		}
	}

	use.user, use.global = c.userPackageUse()

	env, global := splitGlobal(c.userLines(envFile))
	use.env = newIndex(env, true, syntax{whole: false, noUse: true, build: true}, ignoreLine)
	use.envGlobal = slices.Concat(global...)
	use.setConf(c, c.layers.conf)
	c.use = use
}

// setConf takes conf as the variables of make.conf, and folds into them those of the files of the "*/*" lines of
// package.env, as Portage does. The files of the other lines expand both.
func (u *useConfig) setConf(cfg *Config, conf map[string]string) {
	u.conf = without(conf, u.profileOnly)
	u.envSets, u.envLock = map[string]map[string]string{}, &sync.Mutex{}
	u.envExpand = merge(confExpand(cfg.layers.globals, u.defaults, cfg.layers.nodes), conf)

	global := u.envVars(cfg, u.envGlobal)
	u.envExpand = merge(u.envExpand, global)
	u.envUse, u.envFeatures = strings.Fields(global[keyUse]), strings.Fields(global[keyFeatures])

	for name, value := range global {
		if !incrementalEnv(name) {
			u.conf[name] = value
		}
	}
}

// userPackageUse indexes package.use of /etc/portage, and returns apart the flags of its "*/*" lines, which Portage
// adds to the USE of make.conf.
func (c *Config) userPackageUse() (*depIndex, []string) {
	return splitPackageUse(c.userLines(useFile))
}

// splitPackageUse indexes lines of package.use of /etc/portage, and returns apart the flags of its "*/*" lines.
func splitPackageUse(lines []line) (*depIndex, []string) {
	kept, values := splitGlobal(lines)

	global := make([]string, 0, len(values))
	for _, flags := range values {
		global = append(global, expandUse(flags, true, false)...)
	}

	return newIndex(kept, true, syntax{whole: false, noUse: true, build: true}, ignoreLine), global
}

// splitGlobal parts lines of a file of /etc/portage into those of an atom and the values of each "*/*" line, which
// Portage takes as those of a variable of make.conf.
func splitGlobal(lines []line) ([]line, [][]string) {
	var (
		kept   []line
		global [][]string
	)

	for _, item := range lines {
		words := strings.Fields(item.text)
		if words[0] == globalAtom {
			global = append(global, words[1:])
		} else {
			kept = append(kept, item)
		}
	}

	return kept, global
}

// readUsePolicy reads the use.* and package.use.* files of dir, a profile directory of eapi. extended is the syntax
// of /etc/portage, which the profile of the user without an eapi file has.
func (c *Config) readUsePolicy(dir, eapi string, extended bool) usePolicy {
	stableMasks := extended || eapiAtLeast(eapi, minEAPIStableMasks)
	useStable := extended || eapiAtLeast(eapi, minEAPIUseStable)

	flags := func(name string, allowed bool) []string {
		if !allowed {
			return nil
		}

		var list []string

		for _, item := range readLines(c.root, path.Join(dir, name)) {
			if flag := strings.TrimPrefix(item.text, "-"); useFlagPattern.MatchString(flag) {
				list = append(list, item.text)
			}
		}

		return list
	}

	index := func(name string, allowed bool) *depIndex {
		var lines []line
		if allowed {
			lines = readLines(c.root, path.Join(dir, name))
		}

		return newIndex(lines, extended, syntax{whole: false, noUse: true, build: false}, ignoreLine)
	}

	return usePolicy{
		packageMask: index(packageUseMaskFile, true), packageForce: index(packageUseForceFile, true),
		packageStableMask:  index(packageUseStableMaskFile, stableMasks),
		packageStableForce: index(packageUseStableForceFile, stableMasks), packageUse: index(useFile, true),
		packageStable: index(packageUseStableFile, useStable), mask: flags(useMaskFile, true),
		force: flags(useForceFile, true), stableMask: flags(useStableMaskFile, stableMasks),
		stableForce: flags(useStableForceFile, stableMasks), stable: flags(useStableFile, useStable),
	}
}

// compute is the effective USE of target with user as package.use of /etc/portage.
func (u *useConfig) compute(cfg *Config, target Version, user *depIndex) []string {
	stable := cfg.isStable(target)

	layers := map[string]useLayer{
		layerEnvD:     {vars: u.envD, use: strings.Fields(u.envD[keyUse])},
		layerRepo:     u.repoLayer(cfg, target, stable),
		layerFeatures: {vars: nil, use: nil},
		layerInternal: {vars: nil, use: internalUse(target.IUSEDefaults)},
		layerDefault:  u.defaultsLayer(target, stable),
		layerConf:     {vars: u.conf, use: slices.Concat(strings.Fields(u.conf[keyUse]), u.global, u.envUse)},
		layerPkg:      u.pkgLayer(cfg, target, user),
	}

	features := slices.Concat(u.features, u.envFeatures, strings.Fields(layers[layerPkg].vars[keyFeatures]))
	if slices.Contains(incremental(features), testFlag) {
		layers[layerFeatures] = useLayer{vars: nil, use: []string{testFlag}}
	}

	flags := u.regenerate(layers, target.IUSE)

	for _, flag := range u.policyFlags(cfg, target, stable, forcePolicy) {
		flags[flag] = true
	}

	if arch := u.defaults[keyArch]; arch != "" {
		flags[arch] = true
	}

	masked := u.policyFlags(cfg, target, stable, maskPolicy)
	for _, flag := range masked {
		delete(flags, flag)
	}

	return u.filter(flags, target.IUSE, masked)
}

// forcePolicy and maskPolicy pick of a policy the files that force flags and those that mask them: use.*,
// use.stable.*, package.use.* and package.use.stable.*.
func forcePolicy(policy usePolicy) ([]string, []string, *depIndex, *depIndex) {
	return policy.force, policy.stableForce, policy.packageForce, policy.packageStableForce
}

func maskPolicy(policy usePolicy) ([]string, []string, *depIndex, *depIndex) {
	return policy.mask, policy.stableMask, policy.packageMask, policy.packageStableMask
}

// regenerate stacks the layers from the lowest of USE_ORDER to the highest, as Portage's config.regenerate does:
// "-*" clears, "-flag" unsets, "NAME_*" stands for the flags of IUSE that start with NAME_, and a USE_EXPAND
// variable of a layer replaces the flags of its prefix that the layers below set. Those of make.defaults are already
// in the USE of the layer of the profile.
func (u *useConfig) regenerate(layers map[string]useLayer, iuse []string) map[string]bool {
	flags := map[string]bool{}

	for _, name := range u.order {
		if layer, found := layers[name]; found {
			u.applyLayer(flags, layer, iuse, name != layerDefault)
		}
	}

	return flags
}

// applyLayer applies one layer to flags: its USE_EXPAND_UNPREFIXED variables, its USE, and with expand its
// USE_EXPAND variables.
func (u *useConfig) applyLayer(flags map[string]bool, layer useLayer, iuse []string, expand bool) {
	for _, variable := range u.unprefixed {
		value, set := layer.vars[variable]
		if !set {
			continue
		}

		for token := range strings.FieldsSeq(value) {
			if flag, minus := strings.CutPrefix(token, "-"); minus {
				delete(flags, flag)
			} else {
				flags[token] = true
			}
		}
	}

	for _, token := range layer.use {
		applyUseToken(flags, token, iuse)
	}

	if !expand {
		return
	}

	replaceExpand(flags, u.expand, layer.vars)
}

// applyUseToken applies one token of USE to flags.
func applyUseToken(flags map[string]bool, token string, iuse []string) {
	token = strings.TrimPrefix(token, "+")

	switch flag, minus := strings.CutPrefix(token, "-"); {
	case token == resetToken:
		clear(flags)
	case token == "":
	case minus:
		if prefix, wild := strings.CutSuffix(flag, "*"); wild && strings.HasSuffix(prefix, "_") {
			maps.DeleteFunc(flags, func(name string, _ bool) bool { return strings.HasPrefix(name, prefix) })
		}

		delete(flags, flag)
	case strings.HasSuffix(token, wildcardSuffix):
		prefix := strings.TrimSuffix(token, "*")
		matched := false

		for _, name := range iuse {
			if strings.HasPrefix(name, prefix) {
				flags[name], matched = true, true
			}
		}

		if !matched {
			flags[token] = true
		}
	default:
		flags[token] = true
	}
}

// replaceExpand sets the flags of the USE_EXPAND variables expand that vars, those of a layer, set: those of each
// replace the flags of its prefix that the layers below set, and those of the variables before it, as Portage takes
// them one after another. A value with a sign is not valid in such a variable, and Portage skips it.
func replaceExpand(flags map[string]bool, expand []string, vars map[string]string) {
	replaced := map[string]bool{}

	for _, variable := range expand {
		if _, set := vars[variable]; set {
			replaced[strings.ToLower(variable)+"_"] = true
		}
	}

	if len(replaced) == 0 {
		return
	}

	// One pass over the flags instead of one for each variable: a layer sets many, and USE holds hundreds of flags.
	maps.DeleteFunc(flags, func(name string, _ bool) bool { return hasPrefixIn(name, replaced) })

	var added []string

	for _, variable := range expand {
		if value, set := vars[variable]; set {
			added = addExpand(flags, added, strings.ToLower(variable)+"_", value)
		}
	}
}

// addExpand sets in flags those of value, the value of a USE_EXPAND variable of prefix, in place of those of the
// prefix that the variables before it in the layer, added, set. It returns what the layer has added.
func addExpand(flags map[string]bool, added []string, prefix, value string) []string {
	added = slices.DeleteFunc(added, func(flag string) bool {
		if strings.HasPrefix(flag, prefix) {
			delete(flags, flag)

			return true
		}

		return false
	})

	for token := range strings.FieldsSeq(value) {
		if !strings.HasPrefix(token, "+") && !strings.HasPrefix(token, "-") {
			flags[prefix+token] = true
			added = append(added, prefix+token)
		}
	}

	return added
}

// hasPrefixIn tells whether name starts with one of prefixes, each of which ends with "_".
func hasPrefixIn(name string, prefixes map[string]bool) bool {
	for index, char := range name {
		if char == '_' && prefixes[name[:index+1]] {
			return true
		}
	}

	return false
}

// filter keeps the flags that the package declares or IUSE_EFFECTIVE lets every package use, adds those of IUSE
// that a "NAME_*" of a USE_EXPAND variable stands for, and sorts them, as setcpv does.
func (u *useConfig) filter(flags map[string]bool, iuse, masked []string) []string {
	known := map[string]bool{}
	for _, flag := range slices.Concat(u.effective, iuse) {
		known[flag] = true
	}

	maps.DeleteFunc(flags, func(name string, _ bool) bool {
		return !known[name] && !strings.HasSuffix(name, wildcardSuffix)
	})

	for _, variable := range u.expand {
		prefix := strings.ToLower(variable) + "_"
		if !flags[prefix+"*"] {
			continue
		}

		for flag := range known {
			if expandOf(flag, u.expand) == variable && !slices.Contains(masked, flag) {
				flags[flag] = true
			}
		}
	}

	var use []string

	for flag := range flags {
		if !strings.HasSuffix(flag, wildcardSuffix) {
			use = append(use, flag)
		}
	}

	slices.Sort(use)

	return use
}

// expandOf is the USE_EXPAND variable whose prefix flag has, the shortest, as setcpv tells it, or "".
func expandOf(flag string, expand []string) string {
	parts := strings.Split(flag, "_")

	for end := 1; end < len(parts); end++ {
		prefix := strings.Join(parts[:end], "_")
		for _, variable := range expand {
			if strings.EqualFold(variable, prefix) {
				return variable
			}
		}
	}

	return ""
}

// repoLayer is the layer "repo" of target: the make.defaults of the profiles directories of its repository and
// its masters, with their use.stable, package.use and package.use.stable.
func (u *useConfig) repoLayer(c *Config, target Version, stable bool) useLayer {
	layer := useLayer{vars: map[string]string{}, use: nil}

	for _, name := range c.repoChain(target.Match.Repo) {
		maps.Copy(layer.vars, u.repoDefaults[name])
		layer.use = append(layer.use, strings.Fields(u.repoDefaults[name][keyUse])...)
		policy := u.repos[name]

		if stable {
			layer.use = append(layer.use, policy.stable...)
		}

		layer.use = append(layer.use, matched(policy.packageUse, target.Match, false)...)

		if stable {
			layer.use = append(layer.use, matched(policy.packageStable, target.Match, false)...)
		}
	}

	delete(layer.vars, keyUse)

	return layer
}

// defaultsLayer is the layer "defaults" of target: for each directory of the profile, the USE of its
// make.defaults, its use.stable, and its package.use and package.use.stable.
func (u *useConfig) defaultsLayer(target Version, stable bool) useLayer {
	layer := useLayer{vars: u.defaults, use: nil}

	for _, node := range u.nodes {
		layer.use = append(layer.use, node.use...)

		if stable {
			layer.use = append(layer.use, node.policy.stable...)
		}

		layer.use = append(layer.use, matched(node.policy.packageUse, target.Match, node.extended)...)

		if stable {
			layer.use = append(layer.use, matched(node.policy.packageStable, target.Match, node.extended)...)
		}
	}

	return layer
}

// pkgLayer is the layer "pkg" of target: the variables of the files that package.env names for it, and after their
// USE the flags of package.use, as setcpv puts them.
func (u *useConfig) pkgLayer(cfg *Config, target Version, user *depIndex) useLayer {
	var names []string
	for _, found := range u.env.bySpecificity(target.Match) {
		names = append(names, found.values...)
	}

	vars := u.envVars(cfg, names)
	use := strings.Fields(vars[keyUse])

	for _, found := range user.bySpecificity(target.Match) {
		use = append(use, expandUse(found.values, true, false)...)
	}

	return useLayer{vars: vars, use: use}
}

// envVars are the variables that the files names of /etc/portage/env set together, as Portage's _grab_pkg_env reads
// them: each expands those that the files before it set, USE and FEATURES add to theirs, and one that only a profile
// may set is left out. It reads the same names once.
func (u *useConfig) envVars(cfg *Config, names []string) map[string]string {
	if len(names) == 0 {
		return nil
	}

	u.envLock.Lock()
	defer u.envLock.Unlock()

	key := strings.Join(names, "\x00")
	if values, found := u.envSets[key]; found {
		return values
	}

	values, expand := map[string]string{}, u.envExpand

	for _, name := range names {
		read, err := readVars(cfg.root, path.Join(userConfigDir, "env", name), expand)
		if err != nil {
			continue
		}

		expand = merge(expand, read)

		for variable, value := range without(read, u.profileOnly) {
			if incrementalEnv(variable) {
				value = values[variable] + " " + value
			}

			values[variable] = value
		}
	}

	u.envSets[key] = values

	return values
}

// incrementalEnv tells whether the files of package.env add to the variable name, of those that USE comes from.
func incrementalEnv(name string) bool {
	return name == keyUse || name == keyFeatures
}

// policyFlags stacks the flags that pick takes of each policy that applies to target: those of the profiles
// directories of its repository and its masters, then those of each directory of the profile, as getUseForce and
// getUseMask do.
func (u *useConfig) policyFlags(cfg *Config, target Version, stable bool,
	pick func(usePolicy) ([]string, []string, *depIndex, *depIndex),
) []string {
	var tokens []string

	add := func(policy usePolicy, extended bool) {
		plain, plainStable, byPackage, byPackageStable := pick(policy)
		tokens = append(tokens, plain...)

		if stable {
			tokens = append(tokens, plainStable...)
		}

		tokens = append(tokens, matched(byPackage, target.Match, extended)...)

		if stable {
			tokens = append(tokens, matched(byPackageStable, target.Match, extended)...)
		}
	}

	for _, name := range cfg.repoChain(target.Match.Repo) {
		add(u.repos[name], false)
	}

	for _, node := range u.nodes {
		add(node.policy, node.extended)
	}

	return incremental(tokens)
}

// matched are the flags of the entries of index that match pkg, from the least specific to the most. extended
// tells that "NAME:" may prefix the flags that follow it; a flag that is not valid is left out.
func matched(index *depIndex, pkg atom.Match, extended bool) []string {
	entries := index.bySpecificity(pkg)
	flags := make([]string, 0, len(entries))

	for _, found := range entries {
		flags = append(flags, expandUse(found.values, extended, true)...)
	}

	return flags
}

// expandUse turns the values of a line of a package.use file into flags with their sign: "NAME:" prefixes those
// that follow it with name_ when prefixes is set; with validate, a flag that is not valid is left out, as Portage
// does for the files of profiles.
func expandUse(values []string, prefixes, validate bool) []string {
	prefix := ""
	flags := make([]string, 0, len(values))

	for _, value := range values {
		if name, found := strings.CutSuffix(value, ":"); found && prefixes && !strings.HasPrefix(value, "-") {
			prefix = strings.ToLower(name) + "_"

			continue
		}

		sign, flag := "", value
		if rest, minus := strings.CutPrefix(value, "-"); minus {
			sign, flag = "-", rest
		}

		flag = prefix + flag
		if validate && !useFlagPattern.MatchString(flag) {
			continue
		}

		flags = append(flags, sign+flag)
	}

	return flags
}

// repoChain is the masters of the repository name, then name, as setcpv and getUseForce visit them; nothing for
// a package whose repository is not known.
func (c *Config) repoChain(name string) []string {
	item := c.repos.Get(name)
	if item == nil {
		return nil
	}

	return append(slices.Clone(item.Masters), name)
}

// isStable tells whether the stable masks and forces apply to target, as Portage's KeywordsManager.isStable does:
// its keywords are accepted, and would not be if each were a testing keyword.
func (c *Config) isStable(target Version) bool {
	keywords := deleteString(slices.Clone(target.Keywords), resetToken)
	if c.missingKeywords(target.Match, keywords) != nil {
		return false
	}

	testing := make([]string, 0, len(keywords))
	for _, keyword := range keywords {
		if !strings.HasPrefix(keyword, "~") {
			keyword = "~" + keyword
		}

		testing = append(testing, keyword)
	}

	return c.missingKeywords(target.Match, testing) != nil
}

// iuseEffective are the flags that every ebuild of EAPI 5 or later may use without declaring them, as Portage's
// _calc_iuse_effective has them: IUSE_IMPLICIT, and the values of the USE_EXPAND_IMPLICIT variables.
func (c *Config) iuseEffective(expand []string) []string {
	flags := slices.Clone(c.iuseImplicit)

	for _, variable := range c.useExpandUnprefixed {
		if slices.Contains(c.useExpandImplicit, variable) {
			flags = append(flags, strings.Fields(c.Vars[keyUseExpandValues+variable])...)
		}
	}

	for _, variable := range c.useExpandImplicit {
		if slices.Contains(expand, variable) {
			for value := range strings.FieldsSeq(c.Vars[keyUseExpandValues+variable]) {
				flags = append(flags, strings.ToLower(variable)+"_"+value)
			}
		}
	}

	return flags
}

// defaultsUse is the USE of a make.defaults, after the values of its USE_EXPAND_UNPREFIXED variables and those of
// its USE_EXPAND variables that are defined somewhere, as flags, as Portage folds them in.
func defaultsUse(values map[string]string, unprefixed, expand []string) []string {
	var folded []string

	for _, variable := range unprefixed {
		if value, set := values[variable]; set {
			folded = append(folded, strings.Fields(value)...)
		}
	}

	for _, variable := range expand {
		value, set := values[variable]
		if !set {
			continue
		}

		prefix := strings.ToLower(variable) + "_"

		for token := range strings.FieldsSeq(value) {
			if flag, minus := strings.CutPrefix(token, "-"); minus {
				folded = append(folded, "-"+prefix+flag)
			} else {
				folded = append(folded, prefix+token)
			}
		}
	}

	return append(folded, strings.Fields(values[keyUse])...)
}

// internalUse are the defaults of IUSE as the layer "pkginternal" holds them: "+flag" sets flag, "-flag" unsets it.
func internalUse(defaults []string) []string {
	use := make([]string, 0, len(defaults))
	for _, flag := range defaults {
		use = append(use, strings.TrimPrefix(flag, "+"))
	}

	return use
}

// definedExpand are the variables of expand that a layer sets.
func definedExpand(expand []string, layers []map[string]string) []string {
	return slices.DeleteFunc(slices.Clone(expand), func(variable string) bool {
		return !slices.ContainsFunc(layers, func(layer map[string]string) bool {
			_, set := layer[variable]

			return set
		})
	})
}

// useOrder are the layers of USE_ORDER from the lowest to the highest.
func useOrder(value string) []string {
	if value == "" {
		value = defaultUseOrder
	}

	order := strings.Split(value, ":")
	slices.Reverse(order)

	return order
}

// without is values but the variables of names.
func without(values map[string]string, names []string) map[string]string {
	kept := maps.Clone(values)
	if kept == nil {
		kept = map[string]string{}
	}

	for _, name := range names {
		delete(kept, name)
	}

	return kept
}

// eapiAtLeast tells whether eapi is a number of at least minimum.
func eapiAtLeast(eapi string, minimum int) bool {
	number, err := strconv.Atoi(eapi)

	return err == nil && number >= minimum
}

// ignoreLine drops a line that does not parse: the USE of a package needs no warning, as Portage warns elsewhere.
func ignoreLine(line, error) {}
