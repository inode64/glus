// Command glus is the Gentoo Linux Utility Suite.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/binpkgcheckcmd"
	"github.com/inode64/glus/internal/buildinfo"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/completioncmd"
	"github.com/inode64/glus/internal/configcheckcmd"
	"github.com/inode64/glus/internal/cron2systemdcmd"
	"github.com/inode64/glus/internal/ebuilddiffcmd"
	"github.com/inode64/glus/internal/ecleancmd"
	"github.com/inode64/glus/internal/emergecmd"
	"github.com/inode64/glus/internal/etcupdatecmd"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/inventorycmd"
	"github.com/inode64/glus/internal/kernelcmd"
	"github.com/inode64/glus/internal/lostfilescmd"
	"github.com/inode64/glus/internal/mcpbridge"
	"github.com/inode64/glus/internal/mcpcmd"
	"github.com/inode64/glus/internal/perlcleanercmd"
	"github.com/inode64/glus/internal/qcheckcmd"
	"github.com/inode64/glus/internal/querycmd"
	"github.com/inode64/glus/internal/rc2systemdcmd"
	"github.com/inode64/glus/internal/revdepcmd"
	"github.com/inode64/glus/internal/securitycmd"
	"github.com/inode64/glus/internal/systemd2croncmd"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/internal/webappscmd"
	"github.com/inode64/glus/internal/worldcmd"
)

const (
	versionFlag   = "--version"
	helpFlag      = "--help"
	updateCommand = "update"
)

// usageHead begins the help of glus on every distribution.
const usageHead = `glus, the Gentoo Linux Utility Suite

usage: glus COMMAND [options]
       glus ` + versionFlag + ` | ` + helpFlag + `

Commands:
`

// gentooUsage is the help of glus on Gentoo, and debianUsage on Debian and Ubuntu: each lists the commands that run
// there.
const gentooUsage = usageHead +
	`  audit         check the accounts, the logins and the permissions of the files, without changing anything
  binpkg-check  check the binary packages of PKGDIR against their index, without changing anything
  clean         remove the packages that nothing needs and the archives no package uses
  clients       install the binary packages of this host on its clients over SSH
  completion    print the script that makes bash complete the commands of glus
  config-check  tell the lines of the package files of /etc/portage that are obsolete, repeated or not needed
  cron2systemd  convert the jobs of cron to timers of systemd, or tell what is in the way
  doctor        tell what the system needs, without changing anything
  ebuild-diff   tell how the ebuilds of the installed packages changed in their repositories since they were merged
  eclean        remove the distfiles or the binary packages that no installed package needs
  emerge        tell which packages emerge --update would update, without running emerge
  etc-update    review and merge the configuration updates that Portage sets aside
  history       tell what emerge merged and unmerged, and how long it took, from emerge.log
  inventory     tell the host, its kernel, profile and flags, its world file and its packages, to compare hosts
  kernel        list the kernels, or remove those of /boot, /lib/modules and /usr/src that are no longer needed
  logs          list the runs of update, sync, clean, maintain and clients, with their summaries and logs
  lostfiles     list the files that no installed package records
  maintain      check the system and rebuild what updates broke, without updating packages
  mcp           serve bounded read-only diagnostics over MCP stdio as an unprivileged user
  mcp-helper    answer one validated diagnostic request for the MCP server
  metrics       write how the last runs ended, and how old the system is, as metrics of Prometheus
  perl-cleaner  rebuild the Perl modules and programs that an update of Perl left behind
  qcheck        check that the files of the installed packages are as Portage recorded them
  query         list installed packages and query ownership, dependencies, paths, sizes and USE flags
  queue         show what the run in progress has left to build, and choose the packages to skip
  rc2systemd    convert a system that starts with OpenRC to start with systemd, or tell what is in the way
  revdep        rebuild the packages whose programs and libraries need a library that is gone
  security      tell the security advisories, the GLSAs, that affect the installed packages, and what fixes them
  status        tell whether a run is in progress and at which step, or how the last one ended
  sync          update the Portage repositories as the maintenance run does, with its hooks, lock and logs
  systemd2cron  convert timers of systemd to jobs of the cron of the system, or tell what is in the way
  update        the maintenance run: sync Portage, update the system and check it
  webapps       upgrade the copies of web applications and run what each one needs after an update
  world         check selected packages and sets, or repair invalid and uninstalled selections
`

const debianUsage = usageHead +
	`  audit         check the accounts, the logins and the permissions of the files, without changing anything
  clean         remove the packages that nothing needs, keeping their configuration, and apt's archives
  completion    print the script that makes bash complete the commands of glus
  cron2systemd  convert the jobs of cron to timers of systemd, or tell what is in the way
  doctor        tell what the system needs, without changing anything
  etc-update    review and merge the configuration updates that dpkg and ucf set aside
  history       tell what dpkg installed, upgraded and removed, from dpkg.log
  inventory     tell the host, its kernel, release and architecture, and its packages, to compare hosts
  kernel        list the kernels, or remove those of /boot and /lib/modules that no package installed
  logs          list the runs of update, sync, clean and maintain, with their summaries and logs
  lostfiles     list the files that no installed package records
  maintain      configure what dpkg left unfinished and check the system, without upgrading packages
  mcp           serve bounded read-only diagnostics over MCP stdio as an unprivileged user
  mcp-helper    answer one validated diagnostic request for the MCP server
  metrics       write how the last runs ended, and how old the system is, as metrics of Prometheus
  qcheck        check that the files of the installed packages are as dpkg recorded them
  query         list installed packages and query ownership, dependencies, paths and sizes
  security      tell the installed packages that a security archive offers upgrades of, and the upgrades
  status        tell whether a run is in progress and at which step, or how the last one ended
  sync          update apt's package lists as the maintenance run does, with its hooks, lock and logs
  systemd2cron  convert timers of systemd to jobs of the cron of the system, or tell what is in the way
  update        the maintenance run: update apt's package lists, upgrade the system and check it
`

// errGentooOnly refuses a command that serves Gentoo alone.
var errGentooOnly = errors.New("only for Gentoo")

func main() {
	// Interrupting a command ends it cleanly: scans report what they saw and exit as incomplete.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := run(ctx, distro.DetectDir("/").Family, commandLine(os.Args), os.Stdout, os.Stderr)

	stop()
	os.Exit(status)
}

// commandLine is the command to run and its arguments. Called glus.sh, glus runs "glus update": schedules and scripts
// know the maintenance run by that name, and portage-config's hook finds the run that holds the lock by it among
// its parents.
func commandLine(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}

	if filepath.Base(argv[0]) == "glus.sh" {
		return append([]string{updateCommand}, argv[1:]...)
	}

	return argv[1:]
}

// command is a glus command: it runs with the arguments after its name and returns the exit status.
type command func(ctx context.Context, args []string, stdout, stderr io.Writer) int

// commands are the glus commands, by name.
func commands() map[string]command {
	return map[string]command{
		"audit":        updatecmd.Audit,
		"binpkg-check": binpkgcheckcmd.Run,
		"clean":        maintenance("clean"),
		"clients":      maintenance("clients"),
		"completion":   completioncmd.Run,
		"config-check": configcheckcmd.Run,
		"cron2systemd": cron2systemdcmd.Run,
		"doctor":       updatecmd.Doctor,
		"ebuild-diff":  ebuilddiffcmd.Run,
		"eclean":       ecleancmd.Run,
		"emerge":       emergecmd.Run,
		"etc-update":   etcupdatecmd.Run,
		"history":      historycmd.Run,
		"inventory":    inventorycmd.Run,
		"kernel":       kernelcmd.Run,
		"logs":         updatecmd.Logs,
		"lostfiles":    lostfilescmd.Run,
		"maintain":     maintenance("maintain"),
		"mcp":          mcpcmd.Run,
		"mcp-helper":   mcpHelper,
		"metrics":      updatecmd.Metrics,
		"perl-cleaner": perlcleanercmd.Run,
		"qcheck":       qcheckcmd.Run,
		"query":        querycmd.Run,
		"queue":        updatecmd.Queue,
		"rc2systemd":   rc2systemdcmd.Run,
		"revdep":       revdepcmd.Run,
		"security":     securitycmd.Run,
		"status":       updatecmd.Status,
		"sync":         maintenance("sync"),
		"systemd2cron": systemd2croncmd.Run,
		updateCommand:  maintenance(updateCommand),
		"webapps":      webappscmd.Run,
		"world":        worldcmd.Run,
	}
}

// usage is the help of glus on family. A distribution that glus cannot tell is taken for Gentoo, which glus served
// alone before it knew others.
func usage(family distro.Family) string {
	if family == distro.Debian {
		return debianUsage
	}

	return gentooUsage
}

// listed tells whether help lists the command name, which runs only where its help lists it.
func listed(help, name string) bool {
	return strings.Contains(help, "\n  "+name+" ")
}

func run(ctx context.Context, family distro.Family, args []string, stdout, stderr io.Writer) int {
	help := usage(family)

	if len(args) > 0 && args[0] == completioncmd.Hidden {
		return completioncmd.Complete(ctx, commandHelp(ctx, family), args[1:], stdout)
	}

	if len(args) > 0 {
		found, ok := commands()[args[0]]

		switch {
		case !ok:
		case !listed(help, args[0]):
			return cli.Fail(stderr, "glus "+args[0], errGentooOnly, cli.ExitUsage)
		default:
			return found(ctx, args[1:], stdout, stderr)
		}
	}

	if len(args) == 1 {
		switch args[0] {
		case "-v", versionFlag:
			return cli.Write(stdout, buildinfo.Line()+"\n", cli.ExitOK)
		case "-h", helpFlag:
			return cli.Write(stdout, help, cli.ExitOK)
		}
	}

	return cli.Write(stderr, help, cli.ExitUsage)
}

// commandHelp gives the help of glus on family, and of the commands that run there.
func commandHelp(ctx context.Context, family distro.Family) completioncmd.Help {
	return func(name string) string {
		help := usage(family)
		if name == "" {
			return help
		}

		found, ok := commands()[name]
		if !ok || !listed(help, name) {
			return ""
		}

		var text strings.Builder

		found(ctx, []string{helpFlag}, &text, io.Discard)

		return text.String()
	}
}

// maintenance is the command of a run of glus update named name.
func maintenance(name string) command {
	return func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		return updatecmd.Run(ctx, name, args, stdout, stderr)
	}
}

// mcpHelper answers the request that the MCP server writes on its standard input.
func mcpHelper(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return mcpbridge.Helper(ctx, args, os.Stdin, stdout, stderr)
}
