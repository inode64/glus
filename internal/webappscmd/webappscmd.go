// Package webappscmd implements "glus webapps".
package webappscmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/healthchecks"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/webapps"
)

const commandName = "glus webapps"

const usage = `usage: glus webapps [options] [APP...]

Brings the web applications up to date after their packages update, as the definition of each package tells. It
upgrades the copies that webapp-config installed to the newest version that Portage installed in
/usr/share/webapps, with the commands that the application needs around the upgrade, and runs emerge --config,
or other commands, again for the packages that need them after each update. Packages without a definition are
not touched; their copies
that could be upgraded are listed. APP limits the run to some applications, by name or as category/name, such as
nextcloud or www-apps/nextcloud. Unless webapps: false in /etc/portage/glus.yml, glus update and glus maintain
run it after the updates, even after one that fails, so that the packages merged before it are configured.

Options:
  -p, --pretend         tell what would run, and run nothing
      --check           read the definitions, list them, and do nothing else
      --config-dir DIR  the system's own definitions, instead of /etc/portage/webapps.d
      --healthchecks URL, --no-healthchecks
                        report the run to the Healthchecks check with this ping URL, instead of the one that
                        the webapps key of the healthchecks section of /etc/portage/glus.yml sets, or to none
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
    commands:               shell commands run as root in / after each update of the package, after
                            emerge --config with config, such as mariadb-upgrade
    watch:                  packages, as category/name with the wildcards of a file name, such as dev-ruby/*,
                            whose merges also run emerge --config and commands again
    if_exists: PATH         run emerge --config and commands only where PATH exists
    path: DIR               search DIR first for the programs of the commands, such as /usr/lib64/php8.4/bin
                            where the php that eselect chose is not the one that the application needs
    services:               stop those that run while the application is brought up to date, and start them
                            again after it; with config or commands, run them only where one is enabled
  The lists of a file of the system follow the shipped ones, and the values that it sets replace the shipped
  ones.

Healthchecks:
  With a check, the run pings it when it starts, and when it ends with its exit status and its summary. A run
  that pretends, or that is limited to some applications, reports nothing. A ping that fails is warned about,
  and does not change the exit status.

Exit status: 0 when nothing needs attention; 1 when a copy or a package does, because a command failed, an
upgrade waits for a version, or no definition covers it; 2 for invalid arguments or definitions; 3 when it was
interrupted or could not read the copies.
`

const (
	configDirFlag    = "config-dir"
	healthchecksFlag = "healthchecks"
)

var errUsage = errors.New("invalid arguments")

type options struct {
	configDir string
	// healthchecks is the ping URL that --healthchecks gives; healthchecksSet tells whether it was given.
	healthchecks    string
	apps            []string
	pretend         bool
	check           bool
	healthchecksSet bool
	noHealthchecks  bool
}

// system is what a run acts on: the root of the tree that it reads, the commands that it runs, the client that
// reaches Healthchecks and the environment, which may hold the ping URL.
type system struct {
	exec   executor
	client *http.Client
	root   string
	env    []string
}

// Run runs "glus webapps" with args on this system.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr,
		system{exec: hostExecutor{}, client: healthchecks.Client(), root: "/", env: os.Environ()})
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, sys system) int {
	opts, err := parse(args)
	if err != nil {
		return cli.Usage(stdout, stderr, commandName, usage, err)
	}

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: nil, ConfigDir: opts.configDir})
	if err != nil {
		return cli.Fail(stderr, commandName, err, cli.ExitUsage)
	}

	if opts.check {
		return cli.Write(stdout, listDefinitions(definitions), cli.ExitOK)
	}

	pingURL, err := checkURL(opts, sys, stderr)
	if err != nil {
		return cli.Fail(stderr, commandName, err, cli.ExitUsage)
	}

	var check *healthchecks.Check

	if pingURL != "" {
		check = healthchecks.New(sys.client, pingURL)
		pinged(stderr, "start", check.Start(ctx))
	}

	status, summary := work(ctx, sys, stdout, stderr, opts, definitions)

	if check != nil {
		// An interrupted run reports how it ended too.
		pinged(stderr, "end", check.Finish(context.WithoutCancel(ctx), status, summary))
	}

	return status
}

// work brings the copies and the packages up to date, and returns the exit status with the summary of the run.
func work(ctx context.Context, sys system, stdout, stderr io.Writer, opts options,
	definitions []webapps.Definition,
) (int, string) {
	root, err := fsroot.New(sys.root)
	if err != nil {
		return cli.Fail(stderr, commandName, err, cli.ExitIncomplete), err.Error() + "\n"
	}

	installs, err := webapps.Installs(root)
	if err != nil {
		return cli.Fail(stderr, commandName, err, cli.ExitIncomplete), err.Error() + "\n"
	}

	if app := unknownApp(opts.apps, definitions, installs); app != "" {
		err = fmt.Errorf("%w: %s names no definition and no copy", errUsage, app)

		return cli.Fail(stderr, commandName, err, cli.ExitUsage), err.Error() + "\n"
	}

	run := newSession(root, sys.exec, stdout, stderr, opts, definitions)

	run.upgradeAll(ctx, installs)
	run.configureAll(ctx, definitions)

	return run.finish()
}

// checkURL is the ping URL of the Healthchecks check that the run reports to, or empty. A run that pretends or is
// limited to some applications is not the run that the check watches: it reports nothing, and cannot make the
// check look up to date.
func checkURL(opts options, sys system, stderr io.Writer) (string, error) {
	if opts.pretend || len(opts.apps) > 0 || opts.noHealthchecks {
		return "", nil
	}

	pingURL := opts.healthchecks

	if !opts.healthchecksSet {
		var err error

		pingURL, err = updatecmd.HealthchecksURL(filepath.Join(sys.root, "etc", "portage"), "webapps", sys.env,
			func(text string) { cli.Write(stderr, commandName+": "+text+"\n", cli.ExitOK) })
		if err != nil {
			return "", fmt.Errorf("%w", err)
		}
	}

	if pingURL != "" && !healthchecks.Valid(pingURL) {
		return "", fmt.Errorf("%w: invalid Healthchecks ping URL (value hidden)", errUsage)
	}

	return pingURL, nil
}

// pinged warns when a ping failed: the run goes on, and its exit status does not change.
func pinged(stderr io.Writer, which string, err error) {
	if err != nil {
		cli.Write(stderr, commandName+": the Healthchecks "+which+" ping failed: "+err.Error()+
			"; the exit status is unchanged\n", cli.ExitOK)
	}
}

func parse(args []string) (options, error) {
	var opts options

	flags := cli.Flags(commandName)

	flags.BoolVar(&opts.pretend, "p", false, "")
	flags.BoolVar(&opts.pretend, "pretend", false, "")
	flags.BoolVar(&opts.check, "check", false, "")
	flags.StringVar(&opts.configDir, configDirFlag, "", "")
	flags.StringVar(&opts.healthchecks, healthchecksFlag, "", "")
	flags.BoolVar(&opts.noHealthchecks, "no-"+healthchecksFlag, false, "")

	err := flags.Parse(args)
	if err != nil {
		return options{}, fmt.Errorf("%w: %w", errUsage, err)
	}

	opts.apps = flags.Args()

	emptyDir := false

	flags.Visit(func(given *flag.Flag) {
		emptyDir = emptyDir || given.Name == configDirFlag && opts.configDir == ""
		opts.healthchecksSet = opts.healthchecksSet || given.Name == healthchecksFlag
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

// unknownApp is the first of apps that names neither a definition, by its name or its package, nor a copy, as a
// misspelt one, or is empty.
func unknownApp(apps []string, definitions []webapps.Definition, installs []webapps.Install) string {
	for _, app := range apps {
		known := slices.ContainsFunc(installs, func(install webapps.Install) bool { return install.App == app })

		for index := range definitions {
			known = known || definitions[index].Name() == app || definitions[index].Package == app
		}

		if !known {
			return app
		}
	}

	return ""
}

// listDefinitions lists the packages that have a definition, with what it does and the files that define it.
func listDefinitions(definitions []webapps.Definition) string {
	lines := make([]string, 0, len(definitions))

	for index := range definitions {
		definition := &definitions[index]

		var does []string

		switch {
		case definition.Config:
			does = []string{"emerge --config"}
		case len(definition.Commands) == 0:
			does = []string{"webapp-config -U"}
		}

		if definition.Step == webapps.StepMajor {
			does = append(does, "one major version at a time")
		}

		for _, list := range []struct {
			name     string
			commands []string
		}{
			{"before", definition.Before},
			{"after", definition.After},
			{"commands", definition.Commands},
			{"services", definition.Services},
			{"watch", definition.Watch},
		} {
			if len(list.commands) > 0 {
				does = append(does, fmt.Sprintf("%s: %d", list.name, len(list.commands)))
			}
		}

		lines = append(lines, definition.Package+": "+strings.Join(does, ", ")+"\n  "+
			strings.Join(definition.Files, "\n  ")+"\n")
	}

	return strings.Join(lines, "")
}
