package webapps

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

const (
	// DatabaseDir is webapp-config's record of the copies it installed: DatabaseDir/APP/VERSION/installs.
	DatabaseDir = "/var/db/webapps"
	// SharedDir holds the versions of each application that Portage installed: SharedDir/APP/VERSION.
	SharedDir = "/usr/share/webapps"

	installsFile = "installs"
	dotWebapp    = ".webapp"
	// configFiles lists the files of an application version that webapp-config protects, below htdocs/.
	configFiles = "config-files"
	htdocsDir   = "htdocs/"
	// protectPrefix starts the name of the new version of a protected file, as Portage's ._cfg0000_name.
	protectPrefix = "._cfg"
	// installsFields are the fields of a line of installsFile: a time, a user and a group id, and the directory.
	installsFields = 4
)

// Install is a copy of a web application that webapp-config installed.
type Install struct {
	// Unread is what kept the directory from being read, which tells nothing of the copy, or nil.
	Unread error
	// App and Version are the application and the version that webapp-config recorded.
	App, Version string
	// Dir is the directory of the copy.
	Dir string
	// Host and InstallDir are the -h and -d with which webapp-config installed it, from the .webapp of Dir.
	Host, InstallDir string
	// Owner is the "uid:gid" of its configuration files, from the .webapp of Dir, or empty.
	Owner string
	// Stale tells why the record does not match the directory, when it does not: webapp-config's database keeps
	// the copies that were removed by hand, or replaced by another application.
	Stale string
}

// String names the copy, as "nextcloud 31.0.9 in /var/www/cloud/htdocs".
func (i *Install) String() string {
	return i.App + " " + i.Version + " in " + i.Dir
}

// Installs lists the copies that webapp-config recorded in the tree at root, sorted by application, directory and
// version. A tree without DatabaseDir has none.
func Installs(root *fsroot.Root) ([]Install, error) {
	apps, err := root.ReadDir(DatabaseDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("webapp-config database: %w", err)
	}

	var installs []Install

	for _, app := range apps {
		// webapp-config keeps a .keep file of its package beside the applications.
		if !app.IsDir() {
			continue
		}

		versions, err := root.ReadDir(path.Join(DatabaseDir, app.Name()))
		if err != nil {
			return nil, fmt.Errorf("webapp-config database: %w", err)
		}

		for _, version := range versions {
			if !version.IsDir() {
				continue
			}

			found, err := readInstalls(root, app.Name(), version.Name())
			if err != nil {
				return nil, err
			}

			installs = append(installs, found...)
		}
	}

	slices.SortFunc(installs, func(one, other Install) int {
		return cmp.Or(strings.Compare(one.App, other.App), strings.Compare(one.Dir, other.Dir),
			atom.CompareVersions(one.Version, other.Version))
	})

	return installs, nil
}

func readInstalls(root *fsroot.Root, app, version string) ([]Install, error) {
	content, err := root.ReadFile(path.Join(DatabaseDir, app, version, installsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("webapp-config database: %w", err)
	}

	var installs []Install

	for line := range strings.Lines(string(content)) {
		fields := strings.SplitN(strings.TrimRight(line, "\n"), " ", installsFields)
		if len(fields) < installsFields || !path.IsAbs(fields[3]) {
			continue
		}

		install := Install{
			App: app, Version: version, Dir: path.Clean(fields[3]), Host: "", InstallDir: "", Owner: "", Stale: "",
			Unread: nil,
		}
		install.Stale, install.Unread = install.read(root)
		installs = append(installs, install)
	}

	return installs, nil
}

// shellVars reads the NAME="value" lines that webapp-config writes in a .webapp file.
func shellVars(text string) map[string]string {
	vars := map[string]string{}

	for line := range strings.Lines(text) {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || strings.HasPrefix(name, "#") {
			continue
		}

		unquoted, err := strconv.Unquote(value)
		if err == nil {
			value = unquoted
		}

		vars[name] = value
	}

	return vars
}

// Available lists the versions of app below SharedDir in the tree at root, oldest first.
func Available(root *fsroot.Root, app string) ([]string, error) {
	entries, err := root.ReadDir(path.Join(SharedDir, app))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("web applications: %w", err)
	}

	var versions []string

	for _, entry := range entries {
		if entry.IsDir() && atom.ValidVersion(entry.Name()) {
			versions = append(versions, entry.Name())
		}
	}

	slices.SortFunc(versions, atom.CompareVersions)

	return versions, nil
}

// PendingConfig lists the new versions of the protected files of the copy that webapp-config set aside, as
// ._cfg0000_name beside each file, after installing version of its application. It needs the list of protected
// files of version below SharedDir; without it, it finds none.
func (i *Install) PendingConfig(root *fsroot.Root, version string) []string {
	content, err := root.ReadFile(path.Join(SharedDir, i.App, version, configFiles))
	if err != nil {
		return nil
	}

	var pending []string

	for line := range strings.Lines(string(content)) {
		file, found := strings.CutPrefix(strings.TrimSpace(line), htdocsDir)
		if !found || file == "" {
			continue
		}

		dir, base := path.Split(path.Join(i.Dir, path.Clean("/"+file)))

		entries, err := root.ReadDir(dir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			rest, found := strings.CutPrefix(entry.Name(), protectPrefix)
			if found && len(rest) > 5 && rest[4] == '_' && rest[5:] == base && isDigits(rest[:4]) {
				pending = append(pending, path.Join(dir, entry.Name()))
			}
		}
	}

	return pending
}

// read fills in what the .webapp of the copy says, and returns why the copy does not match its record, if it does not,
// or what kept it from being read.
func (i *Install) read(root *fsroot.Root) (string, error) {
	_, err := root.Lstat(i.Dir)
	if gone(err) {
		return "the directory is gone", nil
	}

	if err != nil {
		return "", err
	}

	content, err := root.ReadFile(path.Join(i.Dir, dotWebapp))
	if gone(err) {
		return "the directory has no " + dotWebapp, nil
	}

	if err != nil {
		return "", err
	}

	vars := shellVars(string(content))
	if vars["WEB_PN"] != i.App || vars["WEB_PVR"] != i.Version {
		return "the directory holds " + vars["WEB_PN"] + " " + vars["WEB_PVR"], nil
	}

	i.Host, i.InstallDir, i.Owner = vars["WEB_HOSTNAME"], vars["WEB_INSTALLDIR"], vars["WEB_INSTALLEDFOR"]

	return "", nil
}

// gone tells whether err reports that a path is not there, or that a directory of it is something else now.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func isDigits(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}

// Path lists the versions of available, sorted oldest first, through which an upgrade from current goes: the newest
// one, or with StepMajor the newest of each next major version. It also returns the newest version that the path
// does not reach, because StepMajor stops at a major version that is not available, or empty.
func Path(current string, available []string, step string) ([]string, string) {
	newer := slices.DeleteFunc(slices.Clone(available), func(version string) bool {
		return atom.CompareVersions(version, current) <= 0
	})
	if len(newer) == 0 {
		return nil, ""
	}

	newest := newer[len(newer)-1]
	if step != StepMajor {
		return []string{newest}, ""
	}

	var steps []string

	for next := nextMajorStep(current, newer); next != ""; next = nextMajorStep(next, newer) {
		steps = append(steps, next)
	}

	reached := current
	if len(steps) > 0 {
		reached = steps[len(steps)-1]
	}

	if atom.CompareVersions(newest, reached) > 0 {
		return steps, newest
	}

	return steps, ""
}

// Finish the current major's maintenance updates before entering the next major.
func nextMajorStep(from string, versions []string) string {
	next := ""

	for _, version := range versions {
		if atom.CompareVersions(version, from) > 0 && major(version) <= major(from)+1 {
			if next != "" && major(next) == major(from) && major(version) > major(from) {
				break
			}

			next = version
		}
	}

	return next
}

// major is the first number of version, or -1 when it does not start with one.
func major(version string) int {
	digits := version[:len(version)-len(strings.TrimLeft(version, "0123456789"))]

	number, err := strconv.Atoi(digits)
	if err != nil {
		return -1
	}

	return number
}

// NextMajor is the major version that follows the one of version.
func NextMajor(version string) int {
	return major(version) + 1
}
