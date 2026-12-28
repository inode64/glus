// Package webapps finds what the web applications of a system need after their packages update: the copies that
// webapp-config installed of an older version, and the packages whose emerge --config has to run again. A
// definition per package tells how to bring each one up to date; packages without one are not touched.
package webapps

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/yamlconf"
	"github.com/inode64/glus/portage/atom"
)

// DefaultConfigDir is where a system keeps its own definitions, which add to the shipped ones.
const DefaultConfigDir = "/etc/portage/webapps.d"

const (
	// StepMajor is the step of the applications that upgrade one major version at a time, such as Nextcloud.
	StepMajor = "major"
	// StepAny lets an upgrade skip versions; it is the default, and it undoes a shipped StepMajor.
	StepAny = "any"

	definitionSuffix = ".yml"
	trueValue        = "true"
)

// The keys of a definition.
const (
	stepKey     = "step"
	ownerKey    = "run_as_owner_of"
	ifExistsKey = "if_exists"
	pathKey     = "path"
	configKey   = "config"
	beforeKey   = "before"
	afterKey    = "after"
	servicesKey = "services"
	commandsKey = "commands"
	watchKey    = "watch"
)

//go:embed defaults
var defaults embed.FS

// ErrDefinition reports a definition that cannot be applied.
var ErrDefinition = errors.New("invalid definition")

// serviceName is what OpenRC and systemd take as the name of a service, without a path or an option.
var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._-]*$`)

// Definition tells how to bring the web application of a package up to date.
type Definition struct {
	// Package is the category and name, such as "www-apps/nextcloud"; the name is the application's in
	// webapp-config.
	Package string
	// Step is StepMajor when an upgrade may not skip a major version, and StepAny or empty when it may.
	Step string
	// RunAsOwnerOf is a file of the copy, relative to its directory, whose owner runs Before and After; empty runs
	// them as root. A file of root in a directory of another account fails the upgrade.
	RunAsOwnerOf string
	// IfExists is a path that must exist for emerge --config and Commands to run, such as the configuration that
	// the application needs, which a host that only builds the package lacks.
	IfExists string
	// Path is a directory searched first for the programs of the commands, such as /usr/lib64/php8.4/bin where
	// the php of eselect is another version than the one that the application needs.
	Path string
	// Files are the files that define the package: the shipped one first, then the system's own.
	Files []string
	// Before and After are shell commands run around the upgrade of each copy, in its directory, or around emerge
	// --config and Commands.
	Before, After []string
	// Services are stopped while the application is brought up to date, those that run, and started again after.
	// With Config or Commands, these run only where one of them is enabled.
	Services []string
	// Commands are shell commands that the package needs after each update, run as root in /, after emerge
	// --config when Config is set: those of a package that is no web application, such as mariadb-upgrade.
	Commands []string
	// Watch are other packages, as category/name with the wildcards of path.Match, such as dev-ruby/*, whose
	// merges also make emerge --config and Commands run again: those that merged since these last ran.
	Watch []string
	// Config tells that emerge --config has to run after each update of the package.
	Config bool
}

// Updates tells that the package needs something after each update: emerge --config, or its Commands.
func (d *Definition) Updates() bool {
	return d.Config || len(d.Commands) > 0
}

// Name is the name of the package, which webapp-config gives to its application.
func (d *Definition) Name() string {
	return path.Base(d.Package)
}

// LoadOptions select the definitions to load.
type LoadOptions struct {
	// Defaults are the shipped definitions, as category/package.yml files; nil means the embedded ones.
	Defaults fs.FS
	// ConfigDir is the directory of the system's own definitions; empty means DefaultConfigDir.
	ConfigDir string
}

// Load reads the shipped definitions, then the system's own, and returns one definition per package, sorted. A
// file of the system's own adds to the shipped one of its package: its lists follow the shipped ones, and the
// values that it sets replace the shipped ones. A missing ConfigDir is not an error. It reports every problem.
func Load(opts LoadOptions) ([]Definition, error) {
	shipped, dir := opts.Defaults, "."
	if shipped == nil {
		shipped, dir = defaults, "defaults"
	}

	configDir := opts.ConfigDir
	if configDir == "" {
		configDir = DefaultConfigDir
	}

	loaded := map[string]Definition{}

	problems := readTree(shipped, dir, func(name string) string { return name }, loaded)

	_, err := os.Stat(configDir)

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		problems = append(problems, fmt.Errorf("definitions: %w", err))
	default:
		problems = append(problems, readTree(os.DirFS(configDir), ".", func(name string) string {
			return path.Join(configDir, name)
		}, loaded)...)
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	result := make([]Definition, 0, len(loaded))
	for _, name := range slices.Sorted(maps.Keys(loaded)) {
		result = append(result, loaded[name])
	}

	return result, nil
}

// readTree adds the definitions of tree below dir to loaded, naming each file as label names it.
func readTree(tree fs.FS, dir string, label func(string) string, loaded map[string]Definition) []error {
	var problems []error

	err := fs.WalkDir(tree, dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || !strings.HasSuffix(name, definitionSuffix) {
			return nil
		}

		relative := strings.TrimPrefix(strings.TrimPrefix(name, dir), "/")
		problems = append(problems, readFile(tree, name, relative, label(relative), loaded)...)

		return nil
	})
	if err != nil {
		problems = append(problems, fmt.Errorf("definitions: %w", err))
	}

	return problems
}

func readFile(tree fs.FS, name, relative, label string, loaded map[string]Definition) []error {
	pkg := strings.TrimSuffix(relative, definitionSuffix)

	category, pn, found := strings.Cut(pkg, "/")
	if !found || strings.Contains(pn, "/") || !atom.ValidCategory(category) || !atom.ValidName(pn) {
		return []error{fmt.Errorf("%s: %w: name it category/package%s", label, ErrDefinition, definitionSuffix)}
	}

	content, err := fs.ReadFile(tree, name)
	if err != nil {
		return []error{fmt.Errorf("definitions: %w", err)}
	}

	layer, problems := parse(label, string(content))
	if len(problems) > 0 {
		return problems
	}

	current := loaded[pkg]
	current.Package = pkg
	current.add(label, &layer)
	loaded[pkg] = current

	return nil
}

// layer is what one file says of a package; configSet tells that it says whether Config.
type layer struct {
	Definition

	configSet bool
}

// add adds what layer says to d: the lists follow, and the values that it sets replace the ones of d.
func (d *Definition) add(file string, more *layer) {
	d.Files = append(d.Files, file)
	d.Step = cmp.Or(more.Step, d.Step)
	d.RunAsOwnerOf = cmp.Or(more.RunAsOwnerOf, d.RunAsOwnerOf)
	d.IfExists = cmp.Or(more.IfExists, d.IfExists)
	d.Path = cmp.Or(more.Path, d.Path)
	d.Before = append(d.Before, more.Before...)
	d.After = append(d.After, more.After...)
	d.Services = append(d.Services, more.Services...)
	d.Commands = append(d.Commands, more.Commands...)
	d.Watch = append(d.Watch, more.Watch...)

	if more.configSet {
		d.Config = more.Config
	}
}

// parse reads a definition file, named name in its problems, each with its line.
func parse(name, text string) (layer, []error) {
	entries, err := yamlconf.Parse(name, text)
	if err != nil {
		return layer{}, []error{fmt.Errorf("%w", err)}
	}

	var (
		result   layer
		problems []error
	)

	for _, entry := range entries {
		err := result.read(entry)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s:%d: %w", name, entry.Line, err))
		}
	}

	return result, problems
}

// read reads the key of entry into l.
func (l *layer) read(entry yamlconf.Entry) error {
	switch entry.Key {
	case stepKey, ownerKey, ifExistsKey, pathKey, configKey:
		if entry.Kind != yamlconf.Scalar {
			return fmt.Errorf("%w: %s takes one value", ErrDefinition, entry.Key)
		}

		return l.readScalar(entry.Key, entry.Value)
	case beforeKey, afterKey, servicesKey, commandsKey, watchKey:
		if !entry.Listed() {
			return fmt.Errorf("%w: list the %s below it, one per line after \"- \"", ErrDefinition, entry.Key)
		}

		return l.readList(entry.Key, entry.Items)
	default:
		return fmt.Errorf("%w: unknown key %q; the keys are %s", ErrDefinition, entry.Key,
			strings.Join([]string{
				stepKey, ownerKey, ifExistsKey, pathKey, configKey, beforeKey, afterKey, servicesKey, commandsKey,
				watchKey,
			}, ", "))
	}
}

func (l *layer) readScalar(key, value string) error {
	switch key {
	case stepKey:
		if !slices.Contains([]string{"", StepMajor, StepAny}, value) {
			return fmt.Errorf("%w: %s takes %s or %s, not %q", ErrDefinition, key, StepMajor, StepAny, value)
		}

		l.Step = value
	case ownerKey:
		if value != "" && (path.IsAbs(value) || path.Clean(value) != value || value == "." ||
			value == ".." || strings.HasPrefix(value, "../")) {
			return fmt.Errorf("%w: %s takes a file of the copy, relative to its directory, not %q", ErrDefinition,
				key, value)
		}

		l.RunAsOwnerOf = value
	case ifExistsKey:
		return setAbsolute(key, value, &l.IfExists)
	case pathKey:
		return setAbsolute(key, value, &l.Path)
	default:
		if !yamlconf.Boolean(value) {
			return fmt.Errorf("%w: %s takes true or false", ErrDefinition, key)
		}

		l.Config, l.configSet = value == trueValue, value != ""
	}

	return nil
}

// setAbsolute sets target to value, an absolute path, or to none when value is empty.
func setAbsolute(key, value string, target *string) error {
	if value != "" && (!path.IsAbs(value) || path.Clean(value) != value) {
		return fmt.Errorf("%w: %s takes an absolute path, not %q", ErrDefinition, key, value)
	}

	*target = value

	return nil
}

// packagePattern tells whether pattern names packages as category/name, with the wildcards of path.Match.
func packagePattern(pattern string) bool {
	category, name, found := strings.Cut(pattern, "/")
	_, err := path.Match(pattern, "")

	return found && category != "" && name != "" && !strings.Contains(name, "/") && err == nil
}

func (l *layer) readList(key string, items []yamlconf.Item) error {
	var problems []error

	for _, item := range items {
		switch {
		case item.Value == "":
			problems = append(problems, fmt.Errorf("%w: line %d: an empty item", ErrDefinition, item.Line))
		case key == servicesKey && !serviceName.MatchString(item.Value):
			problems = append(problems, fmt.Errorf("%w: line %d: %q is not the name of a service", ErrDefinition,
				item.Line, item.Value))
		case key == servicesKey:
			l.Services = append(l.Services, item.Value)
		case key == watchKey && !packagePattern(item.Value):
			problems = append(problems, fmt.Errorf("%w: line %d: %q is not a package as category/name, which may "+
				"hold the wildcards of a file name", ErrDefinition, item.Line, item.Value))
		case key == watchKey:
			l.Watch = append(l.Watch, item.Value)
		case key == beforeKey:
			l.Before = append(l.Before, item.Value)
		case key == commandsKey:
			l.Commands = append(l.Commands, item.Value)
		default:
			l.After = append(l.After, item.Value)
		}
	}

	return errors.Join(problems...)
}
