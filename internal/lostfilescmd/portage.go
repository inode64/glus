package lostfilescmd

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles/rules"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
)

const (
	portagePackage = "sys-apps/portage"
	ccachePackage  = "dev-util/ccache"
)

// portageDir is a directory that a variable of Portage names, with what Portage writes in it.
type portageDir struct {
	// pkg is the package whose installation the rule depends on.
	pkg string
	// name is the variable.
	name string
	// dir is its value, or the directory that Portage uses when it is empty.
	dir string
	// below is the pattern, within dir, of what Portage writes there.
	below string
}

// portageRules expect the directories where Portage keeps the repositories, sources, binary packages, metadata,
// logs, builds and compiler cache of the system at root, as make.globals, make.conf and repos.conf set them, or
// where Portage puts them when a variable is empty: no shipped rule expects these directories elsewhere, so what a
// system no longer uses is reported. Each rule is a file named after the variable or the repository it comes from,
// without a line. A tree without repositories gives no rule for them; a configuration that Portage cannot read
// either is an error.
func portageRules(root *fsroot.Root) ([]*rules.File, error) {
	vars, err := portageconfig.Vars(root)
	if err != nil {
		return nil, fmt.Errorf("portage configuration: %w", err)
	}

	var files []*rules.File

	repos, err := repo.Load(root, vars)

	switch {
	case errors.Is(err, repo.ErrNoRepositories):
	case err != nil:
		return nil, fmt.Errorf("portage configuration: %w", err)
	default:
		for _, item := range repos.Repos() {
			files = appendPortageRule(files, portageDir{
				pkg: portagePackage, name: "repository " + item.Name, dir: item.Location, below: "/",
			})
		}
	}

	for _, dir := range portageDirs(vars) {
		files = appendPortageRule(files, dir)
	}

	return files, nil
}

// portageDirs are the directories that the variables of Portage name in vars.
func portageDirs(vars map[string]string) []portageDir {
	// PORT_LOGDIR is the old name of PORTAGE_LOGDIR, which Portage still reads. Without either, Portage keeps no
	// build log, and elog saves its messages in /var/log/portage/elog.
	logDir, logBelow := cmp.Or(vars["PORTAGE_LOGDIR"], vars["PORT_LOGDIR"]), "/"
	if logDir == "" {
		logDir, logBelow = "/var/log/portage", "/elog/"
	}

	// emerge.log and emerge-fetch.log go to /var/log unless EMERGE_LOG_DIR moves them.
	emergeLogDir := cmp.Or(vars["EMERGE_LOG_DIR"], "/var/log")

	// FEATURES=ccache caches in $PORTAGE_TMPDIR/ccache when CCACHE_DIR is empty or blank.
	ccacheDir := strings.TrimSpace(vars["CCACHE_DIR"])
	if ccacheDir == "" && vars["PORTAGE_TMPDIR"] != "" {
		ccacheDir = path.Join(vars["PORTAGE_TMPDIR"], "ccache")
	}

	return []portageDir{
		{pkg: portagePackage, name: "DISTDIR", dir: vars["DISTDIR"], below: "/"},
		{pkg: portagePackage, name: "PKGDIR", dir: vars["PKGDIR"], below: "/"},
		{pkg: portagePackage, name: "RPMDIR", dir: vars["RPMDIR"], below: "/"},
		{pkg: portagePackage, name: "PORTAGE_DEPCACHEDIR", dir: vars["PORTAGE_DEPCACHEDIR"], below: "/"},
		{pkg: portagePackage, name: "PORTAGE_LOGDIR", dir: logDir, below: logBelow},
		// emerge.log and emerge-fetch.log, with their rotations: the rest of the directory is not Portage's.
		{pkg: portagePackage, name: "EMERGE_LOG_DIR", dir: emergeLogDir, below: "/emerge*"},
		// Portage builds in $PORTAGE_TMPDIR/portage, and the rest of PORTAGE_TMPDIR, such as /tmp, is not its own.
		{pkg: portagePackage, name: "PORTAGE_TMPDIR", dir: vars["PORTAGE_TMPDIR"], below: "/portage/"},
		{pkg: ccachePackage, name: "CCACHE_DIR", dir: ccacheDir, below: "/"},
	}
}

// appendPortageRule adds the rule that expects dir.below within dir.dir. It adds none for a directory that is not
// an absolute path, as an unset variable, nor for one that would expect every path, as a DISTDIR of "/".
func appendPortageRule(files []*rules.File, dir portageDir) []*rules.File {
	if !path.IsAbs(dir.dir) {
		return files
	}

	prefix := literalPattern(path.Clean(dir.dir))
	if prefix == "/" {
		prefix = ""
	}

	pattern, err := rules.ParsePattern(prefix + dir.below)
	if err != nil {
		return files
	}

	section := rules.Section{
		Condition: rules.Condition{Terms: []rules.Term{{Package: dir.pkg, Init: "", Negated: false}}},
		Patterns:  []rules.Pattern{pattern},
	}

	return append(files, &rules.File{Name: dir.name, Sections: []rules.Section{section}})
}
