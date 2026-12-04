// Package webappscmd implements "glus webapps".
package webappscmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/webapps"
)

const usage = `usage: glus webapps [options] [APP...]

Brings the web applications up to date after their packages update, as the definition of each package tells. It
upgrades the copies that webapp-config installed to the newest version that Portage installed in
/usr/share/webapps, with the commands that the application needs around the upgrade, and runs emerge --config
again for the packages that need it after each update. Packages without a definition are not touched; their copies
that could be upgraded are listed. APP limits the run to some applications, by name or as category/name, such as
nextcloud or www-apps/nextcloud.

Options:
  -p, --pretend         tell what would run, and run nothing
      --check           read the definitions, list them, and do nothing else
      --config-dir DIR  the system's own definitions, instead of /etc/portage/webapps.d
  -h, --help            this help

Definitions:
  glus ships a definition for each application that it knows, as category/name.yml. A file with the same name
  in /etc/portage/webapps.d adds to it, or defines another package. Its keys:
    step: major             upgrade one major version at a time, and stop at a major version that is not
                            in /usr/share/webapps, saying which one to install
    run_as_owner_of: FILE   run before and after as the owner of FILE of the copy, such as config/config.php
    before:, after:         shell commands run in the copy around webapp-config -U, or around emerge --config,
                            with WEBAPP_NAME, WEBAPP_DIR, WEBAPP_FROM and WEBAPP_TO in their environment
    config: true            run emerge --config after each update of the package
    if_exists: PATH         run emerge --config only where PATH exists
    services:               stop those that run while the application is brought up to date, and start them
                            again after it; with config, run emerge --config only where one is enabled
  The lists of a file of the system follow the shipped ones, and the values that it sets replace the shipped
  ones.

Exit status: 0 when nothing needs attention; 1 when a copy or a package does, because a command failed, an
upgrade waits for a version, or no definition covers it; 2 for invalid arguments or definitions; 3 when it was
interrupted or could not read the copies.
`

const configDirFlag = "config-dir"

var errUsage = errors.New("invalid arguments")

type options struct {
	configDir string
	apps      []string
	pretend   bool
	check     bool
	help      bool
}

// system is what a run acts on: the root of the tree that it reads, the commands that it runs.
type system struct {
	exec executor
	root string
}

// Run runs "glus webapps" with args on this system.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr, system{exec: hostExecutor{}, root: "/"})
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, sys system) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Write(stderr, "glus webapps: "+err.Error()+"\n\n"+usage, cli.ExitUsage)
	}

	if opts.help {
		return cli.Write(stdout, usage, cli.ExitOK)
	}

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: nil, ConfigDir: opts.configDir})
	if err != nil {
		return cli.Write(stderr, "glus webapps: "+err.Error()+"\n", cli.ExitUsage)
	}

	if opts.check {
		return cli.Write(stdout, listDefinitions(definitions), cli.ExitOK)
	}

	root, err := fsroot.New(sys.root)
	if err != nil {
		return cli.Write(stderr, "glus webapps: "+err.Error()+"\n", cli.ExitIncomplete)
	}

	installs, err := webapps.Installs(root)
	if err != nil {
		return cli.Write(stderr, "glus webapps: "+err.Error()+"\n", cli.ExitIncomplete)
	}

	run := newSession(root, sys.exec, stdout, stderr, opts, definitions)

	run.upgradeAll(ctx, installs)
	run.configureAll(ctx, definitions)

	return run.finish()
}

func parse(args []string) (options, error) {
	var opts options

	flags := flag.NewFlagSet("glus webapps", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.check, "check", false, "")
	flags.StringVar(&opts.configDir, configDirFlag, "", "")
	flags.BoolVar(&opts.help, "h", false, "")
	flags.BoolVar(&opts.help, "help", false, "")

	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return options{configDir: "", apps: nil, pretend: false, check: false, help: true}, nil
	}

	if err != nil {
		return options{}, fmt.Errorf("%w: %w", errUsage, err)
	}

	opts.apps = flags.Args()

	emptyDir := false

	flags.Visit(func(given *flag.Flag) {
		emptyDir = emptyDir || given.Name == configDirFlag && opts.configDir == ""
	})

	if emptyDir {
		return options{}, fmt.Errorf("%w: --%s takes a directory", errUsage, configDirFlag)
	}

	for _, app := range opts.apps {
		if app == "" || strings.HasPrefix(app, "-") {
			return options{}, fmt.Errorf("%w: %q is not the name of an application", errUsage, app)
		}
	}

	return opts, nil
}

// listDefinitions lists the packages that have a definition, with what it does and the files that define it.
func listDefinitions(definitions []webapps.Definition) string {
	lines := make([]string, 0, len(definitions))

	for index := range definitions {
		definition := &definitions[index]

		does := []string{"webapp-config -U"}
		if definition.Config {
			does = []string{"emerge --config"}
		}

		if definition.Step == webapps.StepMajor {
			does = append(does, "one major version at a time")
		}

		for _, list := range []struct {
			name     string
			commands []string
		}{{"before", definition.Before}, {"after", definition.After}, {"services", definition.Services}} {
			if len(list.commands) > 0 {
				does = append(does, fmt.Sprintf("%s: %d", list.name, len(list.commands)))
			}
		}

		lines = append(lines, definition.Package+": "+strings.Join(does, ", ")+"\n  "+
			strings.Join(definition.Files, "\n  ")+"\n")
	}

	return strings.Join(lines, "")
}
