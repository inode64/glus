// Command glus is the Gentoo Linux Utility Suite.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/inode64/glus/internal/buildinfo"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/emergecmd"
	"github.com/inode64/glus/internal/etcupdatecmd"
	"github.com/inode64/glus/internal/lostfilescmd"
	"github.com/inode64/glus/internal/updatecmd"
)

const (
	versionFlag = "--version"
	helpFlag    = "--help"
)

const usage = `glus, the Gentoo Linux Utility Suite

usage: glus COMMAND [options]
       glus ` + versionFlag + ` | ` + helpFlag + `

Commands:
  clean       remove the packages that nothing needs and the archives no package uses
  emerge      tell which packages emerge --update would update, without running emerge
  etc-update  review and merge the configuration updates that Portage sets aside
  logs        list the runs of update, sync, clean and maintain, with their summaries and logs
  lostfiles   list the files that no installed package records
  maintain    check the system and rebuild what updates broke, without updating packages
  status      tell whether a run is in progress and at which step, or how the last one ended
  sync        update the Portage repositories as the maintenance run does, with its hooks, lock and logs
  update      the maintenance run: sync Portage, update the system and check it
`

func main() {
	// Interrupting a command ends it cleanly: scans report what they saw and exit as incomplete.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := run(ctx, os.Args[1:], os.Stdout, os.Stderr)

	stop()
	os.Exit(status)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "emerge":
			return emergecmd.Run(ctx, args[1:], stdout, stderr)
		case "etc-update":
			return etcupdatecmd.Run(ctx, args[1:], stdout, stderr)
		case "lostfiles":
			return lostfilescmd.Run(ctx, args[1:], stdout, stderr)
		case "update", "sync", "clean", "maintain":
			return updatecmd.Run(ctx, args[0], args[1:], stdout, stderr)
		case "status":
			return updatecmd.Status(ctx, args[1:], stdout, stderr)
		case "logs":
			return updatecmd.Logs(ctx, args[1:], stdout, stderr)
		}
	}

	if len(args) == 1 {
		switch args[0] {
		case "-v", versionFlag:
			return cli.Write(stdout, buildinfo.Line()+"\n", cli.ExitOK)
		case "-h", helpFlag:
			return cli.Write(stdout, usage, cli.ExitOK)
		}
	}

	return cli.Write(stderr, usage, cli.ExitUsage)
}
