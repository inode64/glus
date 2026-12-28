package config

import (
	"cmp"
	"errors"
	"io/fs"
	"maps"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/repo"
)

// configRootVar names the directory that holds the configuration of Portage, /etc/portage below it.
const configRootVar = "PORTAGE_CONFIGROOT"

// Environment reads package-independent build settings such as FEATURES, DISTDIR, PKGDIR,
// PORTAGE_TMPDIR, PORTAGE_LOGDIR and EMERGE_DEFAULT_OPTS. The calling environment wins over
// make.conf, profiles, make.globals and profile.env; FEATURES is incremental across these layers.
// Environment variables do not participate in expansion inside configuration files, as in Portage.
// This does not evaluate package-specific USE or execute configuration files.
func Environment(root *fsroot.Root, env map[string]string) (map[string]string, error) {
	layers, err := environmentLayers(root, env)
	if err != nil {
		return nil, err
	}

	env = maps.Clone(env)

	conf := layers[len(layers)-1]
	for _, name := range stackVar(keyProfileOnly, layers[:len(layers)-1]) {
		delete(conf, name)
		delete(env, name)
	}

	layers = append(layers, env)

	values := map[string]string{}
	for _, layer := range layers {
		maps.Copy(values, layer)
	}

	for _, name := range []string{
		keyFeatures, keyConfigProtect, keyConfigProtectMask, "ENV_UNSET", keyProfileOnly,
	} {
		values[name] = strings.Join(stackVar(name, layers), " ")
	}

	return values, nil
}

func environmentLayers(root *fsroot.Root, env map[string]string) ([]map[string]string, error) {
	locations := environmentPaths(env)

	// env-update quotes the values with ', and Portage, as a shell, expands nothing in this file.
	envD, err := ReadVars(root, path.Join(locations["EROOT"], profileEnv), nil)
	if err != nil {
		return nil, err
	}

	globals, err := readVars(root, makeGlobals, merge(envD, locations))
	if err != nil {
		return nil, err
	}

	base := merge(merge(envD, locations), globals)

	nodes, err := environmentProfile(root, base)
	if err != nil {
		return nil, err
	}

	layers := []map[string]string{envD, locations, globals}

	for _, node := range nodes {
		values, readErr := readVars(root, path.Join(node.dir, "make.defaults"), base)
		if readErr != nil {
			return nil, readErr
		}

		layers = append(layers, values)
		maps.Copy(base, values)
	}

	conf, err := readConfAt(root, base, locations[configRootVar])
	if err != nil {
		return nil, err
	}

	return append(layers, conf), nil
}

func environmentProfile(root *fsroot.Root, base map[string]string) ([]profileNode, error) {
	prefix := base[configRootVar]

	_, err := profileDirAt(root, prefix)
	if errors.Is(err, fs.ErrNotExist) {
		// Paths from make.conf remain useful before the shared profile has been mounted.
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	conf, err := readConfAt(root, base, prefix)
	if err != nil {
		return nil, err
	}

	repos, err := repo.Load(root, merge(base, conf))
	if errors.Is(err, repo.ErrNoRepositories) {
		repos, err = new(repo.Set), nil
	}

	if err != nil {
		return nil, err
	}

	return loadProfileAt(root, repos, prefix)
}

func environmentPaths(env map[string]string) map[string]string {
	root := fsroot.Clean(cmp.Or(env["ROOT"], "/"))
	sysroot := fsroot.Clean(cmp.Or(env["SYSROOT"], root))
	prefix := env["EPREFIX"]

	return map[string]string{
		"ROOT": withSlash(root), "EPREFIX": prefix, "EROOT": withSlash(path.Join(root, prefix)),
		"SYSROOT": withSlash(sysroot), "ESYSROOT": withSlash(path.Join(sysroot, prefix)),
		"BROOT": prefix, configRootVar: cmp.Or(env[configRootVar], "/"),
	}
}

// withSlash is dir ending in one slash, as Portage writes the directories of ROOT and SYSROOT.
func withSlash(dir string) string {
	return strings.TrimRight(dir, "/") + "/"
}
