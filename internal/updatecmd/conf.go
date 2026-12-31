package updatecmd

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/yamlconf"
	"github.com/inode64/glus/portage/config"
)

// The settings files of the runs, in the directory of glus's settings: glus.yml, and glus.conf, the shell file that
// glus.sh sourced.
const (
	confFile       = "glus.yml"
	legacyConfFile = "glus.conf"
)

// The keys of glus.yml that hold more than one value.
const (
	hooksKey        = "hooks"
	environmentKey  = "environment"
	healthchecksKey = "healthchecks"
)

var errShellInConf = errors.New("runs shell commands, which glus cannot do")

// runsCommands tells whether value holds a command substitution, which a shell would run: errShellInConf.
func runsCommands(value string) bool {
	return strings.Contains(value, "$(") || strings.Contains(value, "`")
}

// Each key of glus.yml sets the variable GLUS_ and the key in capitals, as glus.conf set it.

// scalarKeys are the keys that hold one value.
func scalarKeys() []string {
	return []string{
		"sync", "mount", "binary", "clean", "check", "qcheck", "webapps", "fetch", "pretend", "go", "modules", "live",
		"security", "email", "slack_webhook", "notify", "log_dir", "log_rotations", "log_retention_days",
		"fetch_attempts", "fetch_delay", "cancel_grace", "lock_file", "quiet", "debug", "color", "clients_clean",
		"clients_etc", "min_free_gb",
	}
}

// listKeys are the keys that hold a list of words, such as atoms or clients, or words separated by spaces.
func listKeys() []string {
	return []string{
		"exclude", "packages", "clients", "clients_etc_exclude", "audit_exclude", "world_keep", "config_readonly",
	}
}

// hookKeys are the keys of the hooks section, one for each hook.
func hookKeys() []string {
	hooks := allHooks()

	keys := make([]string, 0, len(hooks))
	for _, hook := range hooks {
		keys = append(keys, hookKey(hook))
	}

	return keys
}

// hookKey is the key of the hooks section that sets the variable of a hook, whose name glusVariable gives.
func hookKey(variable string) string {
	return strings.ToLower(strings.TrimPrefix(variable, "GLUS_"))
}

// healthchecksCommands are the keys of the healthchecks section: the commands that report to a check of their own.
// Each one has its own, as its runs have their own schedule: a sync must not tell the check of the updates that
// the system is up to date.
func healthchecksCommands() []string {
	return []string{updateCommand, syncCommand, cleanCommand, maintainCommand, clientsCommand, webappsCommand}
}

// healthchecksVariable is the variable that holds the ping URL of the check of command.
func healthchecksVariable(command string) string {
	return glusVariable(healthchecksKey + "_" + command)
}

// HealthchecksURL is the ping URL of the Healthchecks check of command, such as webapps, as glus.yml in dir, or else
// glus.conf, and then env set it; empty when none does. Reading a file that is not valid fails, as it fails the runs
// of glus update.
func HealthchecksURL(dir, command string, env []string, warn func(string)) (string, error) {
	vars := variables(env)

	conf, _, err := loadConf(dir, vars, warn)
	if err != nil {
		return "", err
	}

	maps.Copy(vars, conf)

	return vars[healthchecksVariable(command)], nil
}

// WorldKeep are the regular expressions of world_keep in glus.yml of root, or else glus.conf: the entries of world
// that glus world --redundant keeps. Reading a file that is not valid fails, as it fails the runs.
func WorldKeep(root *fsroot.Root) ([]string, error) {
	return listSetting(root, "world_keep")
}

// ConfigReadonly are the shell patterns of config_readonly in glus.yml of root, or else glus.conf: the package files
// that glus config-check shows but does not change, such as those that a configuration manager writes.
func ConfigReadonly(root *fsroot.Root) ([]string, error) {
	return listSetting(root, "config_readonly")
}

// listSetting are the values of the list key of glus.yml of root, or else glus.conf. Reading a file that is not
// valid fails, as it fails the runs.
func listSetting(root *fsroot.Root, key string) ([]string, error) {
	conf, _, err := loadConfIn(root, distro.Detect(root).ConfigDir(), map[string]string{}, func(string) {})
	if err != nil {
		return nil, err
	}

	return fields(conf[glusVariable(key)]), nil
}

// Paths are the places that the runs of glus update write outside their system's temporary directories.
type Paths struct {
	// LogDir is the directory of the logs of the runs.
	LogDir string
	// LockFile is the lock that the settings name, empty when the runs take the default one, which goes below
	// /run/lock or the temporary directory.
	LockFile string
}

// RunPaths are the Paths that glus.yml of root, or else glus.conf, sets, with the default log directory when it sets
// none. The environment is left out: it is that of the caller, not that of the runs. Reading a file that is not valid
// fails, as it fails the runs.
func RunPaths(root *fsroot.Root) (Paths, error) {
	conf, _, err := loadConfIn(root, distro.Detect(root).ConfigDir(), map[string]string{}, func(string) {})
	if err != nil {
		return Paths{}, err
	}

	return Paths{LogDir: newSettings(conf).logDir, LockFile: conf["GLUS_LOCK_FILE"]}, nil
}

// commandConf adds to vars, the variables of the environment, the settings of the runs, and returns them. It tells
// their warnings on stderr as command.
func commandConf(command string, vars map[string]string, stderr io.Writer, sys *system) (map[string]string, error) {
	conf, _, err := loadConf(sys.confDir(vars), vars, func(text string) {
		say(stderr, command+": "+text+"\n")
	})
	if err != nil {
		return nil, err
	}

	maps.Copy(vars, conf)

	return conf, nil
}

// loadConf reads the settings of the runs from dir: glus.yml, or else glus.conf, with a warning. It returns the
// variables that they set and the file that sets them: glus.yml when there is no file.
func loadConf(dir string, vars map[string]string, warn func(string)) (map[string]string, string, error) {
	root, err := fsroot.New("/")
	if err != nil {
		return nil, filepath.Join(dir, confFile), err
	}

	return loadConfIn(root, dir, vars, warn)
}

// loadConfIn reads the settings from dir within root so links stay inside root.
func loadConfIn(
	root *fsroot.Root, dir string, vars map[string]string, warn func(string),
) (map[string]string, string, error) {
	name := path.Join(dir, confFile)
	legacy := path.Join(dir, legacyConfFile)

	named, err := inPlace(root, name)
	if err != nil {
		return nil, name, err
	}

	old, err := inPlace(root, legacy)
	if err != nil {
		return nil, legacy, err
	}

	switch {
	case named:
		if old {
			warn(legacy + " is not read: " + name + " holds the settings")
		}

		values, err := readYAMLConf(root, name, vars)

		return values, name, err
	case old:
		warn(legacy + " is deprecated: write its settings in " + name)

		values, err := readConf(root, legacy, vars)

		return values, legacy, err
	default:
		return nil, name, nil
	}
}

// inPlace tells whether the directory of the settings holds the file name. A link whose target is gone counts: reading
// it fails, where the defaults would take its place without a word.
func inPlace(root *fsroot.Root, name string) (bool, error) {
	_, err := root.Lstat(name)
	if fsroot.Absent(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("find the settings: %w", err)
	}

	return true, nil
}

// gentooSettings are the variables of the settings that only the runs on Gentoo use, with how glus.yml names them.
func gentooSettings() map[string]string {
	settings := map[string]string{"EMERGE_OPTS": "EMERGE_OPTS of the environment"}

	for _, key := range []string{
		// The key that turns glus webapps on is named as the command.
		"mount", "binary", "exclude", "packages", "go", "modules", "live", "security", webappsCommand, "clients",
		"clients_clean", "clients_etc", "clients_etc_exclude", "world_keep", "config_readonly",
	} {
		settings[glusVariable(key)] = key
	}

	for _, hook := range clientHooks() {
		settings[hook] = hookKey(hook) + " of the hooks"
	}

	for _, command := range []string{clientsCommand, webappsCommand} {
		settings[healthchecksVariable(command)] = command + " of the healthchecks"
	}

	return settings
}

// ignoreGentooSettings leaves out of conf, read from file, the settings that only the runs on Gentoo use, with a
// warning for each: the same glus.yml may serve hosts of either distribution.
func ignoreGentooSettings(conf map[string]string, file string, warn func(string)) {
	gentoo := gentooSettings()

	for _, variable := range slices.Sorted(maps.Keys(conf)) {
		if name, found := gentoo[variable]; found {
			warn(file + ": " + name + " is only for Gentoo, and is ignored")
			delete(conf, variable)
		}
	}
}

// configuredEnvironment lets diagnostics and maintenance query Portage with the same settings. Notification
// credentials stay in glus rather than reaching subprocesses.
func configuredEnvironment(env []string, conf map[string]string) []string {
	for name, value := range conf {
		env = setenv(env, name, value)
	}

	env = unsetenv(env, "GLUS_SLACK_WEBHOOK")
	for _, name := range healthchecksCommands() {
		env = unsetenv(env, healthchecksVariable(name))
	}

	return env
}

// readYAMLConf reads glus.yml into the variables that its keys set. A key without a value sets nothing, so that the
// environment or the default applies; the environment section sets the variables it names, expanded as glus.conf
// expanded them. It reports every problem.
func readYAMLConf(root *fsroot.Root, name string, vars map[string]string) (map[string]string, error) {
	content, err := root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	entries, err := yamlconf.Parse(name, string(content))
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	reader := confReader{name: name, values: map[string]string{}, problems: nil}
	hooks, lists, scalars := hookKeys(), listKeys(), scalarKeys()

	var environment []yamlconf.Entry

	for _, entry := range entries {
		switch {
		case entry.Key == hooksKey:
			reader.section(entry, func(field yamlconf.Entry) {
				if !slices.Contains(hooks, field.Key) {
					reader.failf(
						field.Line,
						"unknown hook %q; the hooks are %s",
						field.Key,
						strings.Join(hooks, ", "),
					)

					return
				}

				reader.set(field, glusVariable(field.Key), field.Value)
			})
		case entry.Key == environmentKey:
			reader.section(entry, func(field yamlconf.Entry) { environment = append(environment, field) })
		case entry.Key == healthchecksKey:
			reader.section(entry, reader.healthchecks)
		case slices.Contains(lists, entry.Key):
			reader.list(entry)
		case !slices.Contains(scalars, entry.Key):
			reader.failf(entry.Line, "unknown key %q", entry.Key)
		case entry.Kind != yamlconf.Scalar:
			reader.failf(entry.Line, "%s takes one value", entry.Key)
		default:
			reader.set(entry, glusVariable(entry.Key), entry.Value)
		}
	}

	// The environment expands what the environment of glus and the keys set, as glus.conf did.
	for _, field := range environment {
		reader.export(field, vars)
	}

	if len(reader.problems) > 0 {
		return nil, errors.Join(reader.problems...)
	}

	return reader.values, nil
}

type confReader struct {
	values   map[string]string
	name     string
	problems []error
}

func (r *confReader) failf(line int, format string, args ...any) {
	r.problems = append(r.problems, fmt.Errorf("%s:%d: %w: %s", r.name, line, yamlconf.ErrInvalid,
		fmt.Sprintf(format, args...)))
}

// set sets variable to value; an empty value sets nothing.
func (r *confReader) set(entry yamlconf.Entry, variable, value string) {
	if runsCommands(value) {
		r.failf(entry.Line, "%s %v", entry.Key, errShellInConf)

		return
	}

	if value != "" {
		r.values[variable] = value
	}
}

// section reads the keys of a section with read; a section without keys is empty.
func (r *confReader) section(entry yamlconf.Entry, read func(yamlconf.Entry)) {
	if entry.Kind == yamlconf.List || entry.Value != "" {
		r.failf(entry.Line, "write the keys of %s below it, one per line", entry.Key)

		return
	}

	for _, field := range entry.Fields {
		read(field)
	}
}

// healthchecks reads a key of the healthchecks section: the ping URL of the check of a command.
func (r *confReader) healthchecks(field yamlconf.Entry) {
	if !slices.Contains(healthchecksCommands(), field.Key) {
		r.failf(field.Line, "unknown command %q in %s; the commands are %s", field.Key, healthchecksKey,
			strings.Join(healthchecksCommands(), ", "))

		return
	}

	r.set(field, healthchecksVariable(field.Key), field.Value)
}

// list reads a list of atoms, or one value that separates them with spaces.
func (r *confReader) list(entry yamlconf.Entry) {
	switch entry.Kind {
	case yamlconf.Scalar:
		r.set(entry, glusVariable(entry.Key), entry.Value)
	case yamlconf.Section:
		r.failf(entry.Line, "%s takes a list", entry.Key)
	case yamlconf.List:
		atoms := make([]string, 0, len(entry.Items))

		for _, item := range entry.Items {
			if item.Value == "" || len(fields(item.Value)) > 1 {
				r.failf(item.Line, "write one word in each item of %s", entry.Key)
			}

			atoms = append(atoms, item.Value)
		}

		r.set(entry, glusVariable(entry.Key), strings.Join(atoms, " "))
	}
}

// export sets the variable of the environment that field names, expanded with vars and what the keys set. Unlike a
// key, an empty value sets the variable empty.
func (r *confReader) export(field yamlconf.Entry, vars map[string]string) {
	switch {
	case !shellName(field.Key):
		r.failf(field.Line, "%q is not the name of a variable", field.Key)

		return
	case strings.HasPrefix(field.Key, "GLUS_"):
		r.failf(field.Line, "set %s with its key, not in %s", field.Key, environmentKey)

		return
	case runsCommands(field.Value):
		r.failf(field.Line, "%s %v", field.Key, errShellInConf)

		return
	}

	known := maps.Clone(vars)
	if known == nil {
		known = map[string]string{}
	}

	maps.Copy(known, r.values)

	value, err := config.ExpandShell(field.Value, known)
	if err != nil {
		r.failf(field.Line, "%s: %v", field.Key, err)

		return
	}

	r.values[field.Key] = value
}

// glusVariable is the variable that a key of glus.yml sets.
func glusVariable(key string) string {
	return "GLUS_" + strings.ToUpper(key)
}

func shellName(name string) bool {
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}

	return !strings.ContainsFunc(name, func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '_'
	})
}

// readConf reads glus.conf without running it: assignments, "export" and "source".
func readConf(root *fsroot.Root, name string, vars map[string]string) (map[string]string, error) {
	// ReadVars takes a file that is not there, as the target of a link, for one that sets nothing.
	_, err := root.Stat(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	values, err := config.ReadVars(root, name, vars)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	for variable, value := range values {
		if runsCommands(value) {
			return nil, fmt.Errorf("%s: %s %w", name, variable, errShellInConf)
		}
	}

	return values, nil
}
