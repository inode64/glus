package lostfilescmd

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/lostfiles/rules"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/webapps"
)

const (
	portagePackage   = "sys-apps/portage"
	ccachePackage    = "dev-util/ccache"
	genkernelPackage = "sys-kernel/genkernel"
	// genkernelConf is the configuration that genkernel sources unless --config names another.
	genkernelConf = "/etc/genkernel.conf"
)

// portageDir is a directory that a variable of Portage, or a setting of glus, names, with what is written in it.
type portageDir struct {
	// pkg is the package whose installation the rule depends on, empty for none.
	pkg string
	// name is the variable.
	name string
	// dir is its value, or the directory that Portage uses when it is empty.
	dir string
	// below is the pattern, within dir, of what is written there; empty for dir itself, as for a file.
	below string
	// foreign marks dir as the tree of another root, whose links a scan does not check.
	foreign bool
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
				pkg: portagePackage, name: "repository " + item.Name, dir: item.Location, below: "/", foreign: false,
			})
		}
	}

	for _, dir := range portageDirs(vars) {
		files = appendPortageRule(files, dir)
	}

	return files, nil
}

// glusRules expect what glus keeps on the tree at root: the state of glus webapps, the logs of the runs of glus
// update where its glus.yml puts them, and the lock that it names, which a run holds while it lasts. They apply
// whether a package installed glus or not, since a copy installed by hand keeps the same. As with the directories
// of Portage, the logs that the runs no longer write somewhere are reported there. A glus.yml that the runs cannot
// read stops the scan, as it stops them.
func glusRules(root *fsroot.Root) ([]*rules.File, error) {
	paths, err := updatecmd.RunPaths(root.Host("/etc"))
	if err != nil {
		return nil, fmt.Errorf("glus configuration: %w", err)
	}

	// Without what glus webapps records, it runs emerge --config again for each package.
	files := appendPortageRule(nil, portageDir{
		pkg: "", name: "glus webapps", dir: path.Dir(webapps.StateDir), below: "/", foreign: false,
	})
	files = appendPortageRule(files, portageDir{
		pkg: "", name: "GLUS_LOG_DIR", dir: paths.LogDir, below: "/", foreign: false,
	})

	return appendPortageRule(files, portageDir{
		pkg: "", name: "GLUS_LOCK_FILE", dir: paths.LockFile, below: "", foreign: false,
	}), nil
}

// errGenkernelCommand reports a setting of genkernel.conf that runs a command to get its value.
var errGenkernelCommand = errors.New("runs a command, which glus does not")

// genkernelRules expect the initramfs overlay of genkernel where INITRAMFS_OVERLAY of /etc/genkernel.conf puts it,
// as /etc/genkernel/overlay: genkernel has none by default, so no shipped rule can name it. Its links point into the
// initramfs, as usr/bin/modprobe to kmod, so they are not checked on the system. An overlay given with
// --initramfs-overlay is not known. A genkernel.conf that glus cannot read without running it stops the scan, since
// the overlay that it names would read as lost.
func genkernelRules(root *fsroot.Root) ([]*rules.File, error) {
	vars, err := portageconfig.ReadVars(root, genkernelConf, map[string]string{})
	if err != nil {
		return nil, fmt.Errorf("genkernel configuration: %w", err)
	}

	overlay := vars["INITRAMFS_OVERLAY"]
	if strings.Contains(overlay, "$(") || strings.Contains(overlay, "`") {
		return nil, fmt.Errorf("genkernel configuration: %s: INITRAMFS_OVERLAY %w", genkernelConf, errGenkernelCommand)
	}

	return appendPortageRule(nil, portageDir{
		pkg: genkernelPackage, name: "INITRAMFS_OVERLAY", dir: overlay, below: "/", foreign: true,
	}), nil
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
		{pkg: portagePackage, name: "DISTDIR", dir: vars["DISTDIR"], below: "/", foreign: false},
		{pkg: portagePackage, name: "PKGDIR", dir: vars["PKGDIR"], below: "/", foreign: false},
		{pkg: portagePackage, name: "RPMDIR", dir: vars["RPMDIR"], below: "/", foreign: false},
		{
			pkg:     portagePackage,
			name:    "PORTAGE_DEPCACHEDIR",
			dir:     vars["PORTAGE_DEPCACHEDIR"],
			below:   "/",
			foreign: false,
		},
		{pkg: portagePackage, name: "PORTAGE_LOGDIR", dir: logDir, below: logBelow, foreign: false},
		// emerge.log and emerge-fetch.log, with their rotations: the rest of the directory is not Portage's.
		{pkg: portagePackage, name: "EMERGE_LOG_DIR", dir: emergeLogDir, below: "/emerge*", foreign: false},
		// Portage builds in $PORTAGE_TMPDIR/portage, and the rest of PORTAGE_TMPDIR, such as /tmp, is not its own.
		{pkg: portagePackage, name: "PORTAGE_TMPDIR", dir: vars["PORTAGE_TMPDIR"], below: "/portage/", foreign: false},
		{pkg: ccachePackage, name: "CCACHE_DIR", dir: ccacheDir, below: "/", foreign: false},
	}
}

// appendPortageRule adds the rule that expects dir.below within dir.dir, and the directories that lead to it as "dir"
// lines expect them: no package records one made for it, such as /etc/genkernel for /etc/genkernel/overlay, which
// would read as lost while it serves. It adds none for a directory that is not an absolute path, as an unset
// variable, nor for one that would expect every path, as a DISTDIR of "/".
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

	pattern.Foreign = dir.foreign

	section := rules.Section{Condition: rules.Condition{Terms: nil}, Patterns: []rules.Pattern{pattern}}

	// dir.dir leads to what the pattern expects when that is below it, and its parents always do.
	parent := path.Clean(dir.dir)
	if dir.below == "" || dir.below == "/" {
		parent = path.Dir(parent)
	}

	for ; parent != "/"; parent = path.Dir(parent) {
		known, err := rules.ParsePattern(literalPattern(parent))
		if err == nil {
			known.Known, known.DirOnly = true, true
			section.Patterns = append(section.Patterns, known)
		}
	}

	if dir.pkg != "" {
		section.Condition.Terms = []rules.Term{{Package: dir.pkg, Init: "", Negated: false}}
	}

	return append(files, &rules.File{Name: dir.name, Sections: []rules.Section{section}})
}
