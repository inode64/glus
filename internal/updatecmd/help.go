package updatecmd

import (
	"strconv"
	"strings"
)

// The help that glus.sh had, for "glus update", is made of these parts: those of Gentoo, those of Debian and Ubuntu,
// and those that both share. The words in braces are replaced with the values that the options have when --help is
// read.
const (
	gentooHelpHead = `  Gentoo Linux Utility Suite: maintenance run

  Usage: glus update [--full|--world|--dry-run|--plan] [OPTION]...
  Keep your gentoo linux up to date, update security problems daily
  and check that it is correct.

  PORTAGE OPTIONS:
     -S, --[no-]sync, ${GLUS_SYNC}
        Sync portage. GLUS_SYNC=auto skips it when the gentoo repository is on a
        network filesystem: the host that shares it is the one that syncs it.
        (default: {sync})

     --[no-]mount, ${GLUS_MOUNT} <auto|false>
        Mount the /etc/fstab entries under /usr/portage, /var/db/repos,
        /var/cache/binpkgs and /var/cache/distfiles that are not mounted, and
        unmount at the end only those mounted by this run. With Sermo
        installed it uses sermoctl mount/umount.
        (default: {mount})

     -e, -X, --exclude <EXCLUDE>, ${GLUS_EXCLUDE}
        Exclude packages.
        (default: "{exclude}")

     -i, --interactive
        Before each build, show on a full-screen list what emerge would build,
        with how long each package is expected to take, and leave out of the run
        the packages left out there.

     -P --[no-]pretend, ${GLUS_PRETEND}
        Instead of actually performing the merge, simply display what *would* have
        been installed if --pretend weren't used.
        (default: "{pretend}")

     -c --[no-]check, ${GLUS_CHECK}
        Check the system.
        (default: {check})

     --[no-]qcheck, ${GLUS_QCHECK}
        Check that the files of the installed packages are as Portage
        recorded them, with glus qcheck.
        (default: {qcheck})

     --[no-]webapps, ${GLUS_WEBAPPS}
        Bring the web applications up to date with glus webapps after the updates,
        before the clean. Its failure fails the run at its end, without stopping it.
        (default: {webapps})

     -C --[no-]clean, ${GLUS_CLEAN}
        Clean packages and source files after compile.
        (default: {clean})

     -f, --[no-]fetch, ${GLUS_FETCH}
        Only download, no compile or install.
        (default: {fetch})

     -b, --binary <auto|autoonly|true|false|only>, --no-binary, ${GLUS_BINARY}
        Use binary packages.
        Force use only binary packages for only option selected.
        (default: {binary})


  SETS:
     -p --packages <PACKAGES>, ${GLUS_PACKAGES}
        Add this packages for update.
        (default: "{packages}")

     -D, --[no-]deep
        Pass --deep to emerge, including updates of installed dependencies.
        Useful with --packages-only; --world and --full already use it.

     --with-bdeps <y|n>
        Include or omit installed build dependencies in emerge's calculation.
        By default emerge decides, except that the updates of world and of Go
        use y. With n, glus clean also removes what only builds packages, for
        a host that installs binary packages.

     --packages-only <PACKAGES>
        Update only these packages and their required dependencies.
        Skip sync, toolchain changes, hooks and general maintenance.

     --rebuild <CATEGORIES>
        Rebuild the installed packages of these categories, such as
        "dev-ruby dev-python", and only them, each slot from the best version
        it can install. Skip sync, toolchain changes, hooks and general
        maintenance, as --packages-only does.

     --rebuild-compiler <gcc|clang|llvm|go|rust|gcc,clang>
        Inventory the packages that gcc or clang built, by the evidence of
        their compiler, or those that use llvm, as Mesa does, go or rust, by
        their recorded dependencies, and rebuild exact installed versions from
        source. Skip sync, hooks, toolchain changes and general maintenance.
        Ignore EMERGE_OPTS and EMERGE_DEFAULT_OPTS for this operation.
        Refuse binary-only policy or an incomplete/blocked selection.
     --include-unknown
        With gcc or clang, include indeterminate packages; this may also
        rebuild scripts and data.
     --rebuild-packages <ATOMS>
        Limit the compiler inventory and rebuild to these installed packages.
        --exclude removes packages before the inventory, and takes sets and
        versions here too. --plan only shows the commands; --pretend also asks
        Portage to resolve the proposed rebuild.

     -g --[no-]go, ${GLUS_GO}
        Update Go applications and their compiler dependencies with --deep
        and --with-bdeps=y, rebuilding applications when the Go sub-slot changes.
        (default: {go})

     -m --[no-]modules, ${GLUS_MODULES}
        Build again from source the packages without the kernel modules of
        the newest kernel, when /usr/src/linux selects its sources.
        (default: {modules})

     -l --[no-]live, ${GLUS_LIVE}
        Add live packages for update. (force compile)
        (default: {live})

     -s --[no-]security, ${GLUS_SECURITY}
        Compile security relevant packages (daily process, for example).
        (default: {security})


  CLIENTS:
     --[no-]clients-clean, ${GLUS_CLIENTS_CLEAN}
        Remove the packages that nothing needs from each client after its
        world, unless one is in use. The clients are those of GLUS_CLIENTS.
        glus update installs its binary packages on them after cleaning and
        before the systemd check, by the same steps as glus clients.
        (default: {clientsClean})


  ACTIONS:
     --[no-]system
        Compile only system core (weekly process, for example).
        (default: {system})

     --world
        Update the whole world set with its dependencies (monthly process, for example).

     --full
        Recompile the entire system (annual process, for example).

     --dry-run, --plan
        Show the planned steps and commands without executing them.
        Shows commands like --debug and disables --quiet.
        (default: {dryRun})


`
	debianHelpHead = `  Gentoo Linux Utility Suite: maintenance run

  Usage: glus update [--dry-run|--plan] [OPTION]...
  Keep Debian or Ubuntu up to date with apt: update the package lists, have
  dpkg finish what an interrupted upgrade left, upgrade the packages,
  keeping the local configuration files, and check that the system is
  correct.

  APT OPTIONS:
     -S, --[no-]sync, ${GLUS_SYNC}
        Update the package lists with apt-get update.
        (default: {sync})

     -P --[no-]pretend, ${GLUS_PRETEND}
        Instead of actually upgrading, simply display what apt-get would do.
        (default: "{pretend}")

     -c --[no-]check, ${GLUS_CHECK}
        Check the dependencies with apt-get check.
        (default: {check})

     --[no-]qcheck, ${GLUS_QCHECK}
        Check that the files of the installed packages are as dpkg recorded
        them, with glus qcheck.
        (default: {qcheck})

     -C --[no-]clean, ${GLUS_CLEAN}
        Remove the packages that nothing needs, keeping their configuration
        files, and the package archives that apt downloaded.
        (default: {clean})

     -f, --[no-]fetch, ${GLUS_FETCH}
        Only download, no install.
        (default: {fetch})


  SETS:
     --packages-only <PACKAGES>
        Upgrade only these installed packages and what they require.
        Skip sync, hooks and general maintenance.


  ACTIONS:
     --dry-run, --plan
        Show the planned steps and commands without executing them.
        Shows commands like --debug and disables --quiet.
        (default: {dryRun})


`
	miscHelpHead = `  MISC OPTIONS:
     --[no-]debug, ${GLUS_DEBUG}
        Show the commands to run.
        (default: {debug})

     -q, --[no-]quiet, ${GLUS_QUIET}
        Suppress non-error messages.
        (default: {quiet})

     -x, --color <auto|true|false>, ${GLUS_COLOR}
        Colorize the output.
        (default: {color})

     --email <email> ${GLUS_EMAIL}
        Send mail for alerts and notifications.
        (default: "{email}")

     --slack-webhook <URL>, --no-slack, ${GLUS_SLACK_WEBHOOK}
        Send the final summary to a Slack incoming webhook. URL is never displayed.

     --notify <failures|always|never>, ${GLUS_NOTIFY}
        Final email/Slack notification policy (default: {notify}).

     --healthchecks <URL>, --no-healthchecks, ${{healthchecksVariable}}
        Ping this Healthchecks check when the run starts, and when it ends with its exit
        status and summary; glus.yml sets one per command. URL is never displayed.

     --log-dir <absolute path>, ${GLUS_LOG_DIR}
        Persistent run logs (default: {logDir}).

     --log-retention-days <days>, ${GLUS_LOG_RETENTION_DAYS}
        Also expire completed runs by age; 0 disables age expiration (default: {logRetention}).

     --log-rotations <count>, ${GLUS_LOG_ROTATIONS}
        Keep this many runs, including the current run; 0 disables the limit (default: {logRotations}).

`
	gentooMinFree = `     --min-free-gb <GiB>, ${GLUS_MIN_FREE_GB}
        Stop before the builds when the filesystem of PORTAGE_TMPDIR/portage,
        DISTDIR or, with FEATURES=buildpkg or buildsyspkg, PKGDIR has less free
        space; 0 disables the check (default: {minFree}).

`
	debianMinFree = `     --min-free-gb <GiB>, ${GLUS_MIN_FREE_GB}
        Stop before the upgrade when the filesystem of /var/cache/apt/archives
        or that of / has less free space, or /boot has no room for a kernel as
        large as the newest; 0 disables the check (default: {minFree}).

`
	// miscHelpTail ends with the hooks that every distribution runs.
	miscHelpTail = `     --fetch-attempts <count>, ${GLUS_FETCH_ATTEMPTS}
        Total fetch attempts (default: {fetchAttempts}).

     --fetch-delay <seconds>, ${GLUS_FETCH_DELAY}
        Delay between fetch attempts (default: {fetchDelay}).

     --cancel-grace <seconds>, ${GLUS_CANCEL_GRACE}
        Grace period before killing remaining update processes (default: {cancelGrace}).

     -v, --version
        Show version number and quit.

     -h, --help
        Show this help and quit.


    Hooks:
      GLUS_BEFORE_SYNC: "{beforeSync}"
      GLUS_AFTER_SYNC: "{afterSync}"
      GLUS_BEFORE_COMPILE: "{beforeCompile}"
      GLUS_AFTER_COMPILE: "{afterCompile}"
`
	gentooHooks = `      GLUS_BEFORE_CLIENTS: "{beforeClients}"
      GLUS_CLIENT_KEEPS_ETC: "{clientKeepsEtc}"
      GLUS_CLIENT_PREPARE: "{clientPrepare}"
      GLUS_CLIENT_MOUNTED: "{clientMounted}"
      GLUS_CLIENT_FINISH: "{clientFinish}"
`
	helpFoot = `
    Configuration file: {confFile}
    Report bugs to: <https://github.com/inode64/glus/issues>
`
)

// helpText is the help of "glus update" on Gentoo, and debianHelpText on Debian and Ubuntu.
const (
	helpText       = gentooHelpHead + miscHelpHead + gentooMinFree + miscHelpTail + gentooHooks + helpFoot
	debianHelpText = debianHelpHead + miscHelpHead + debianMinFree + miscHelpTail + helpFoot
)

// manual is the help text of glus update on the distribution of the run.
func (s *settings) manual() string {
	if s.debian {
		return debianHelpText
	}

	return helpText
}

// about is what a command besides update does: its usage line and its description.
func (s *settings) about() (string, string) {
	if s.debian {
		return debianAbout(s.command)
	}

	return gentooAbout(s.command)
}

// debianAbout is what a command besides update does on Debian and Ubuntu: its usage line and its description.
func debianAbout(command string) (string, string) {
	switch command {
	case syncCommand:
		return "glus sync [--plan] [OPTION]...",
			"Update apt's package lists as glus update does: between the sync hooks, with\n" +
				"  its lock, logs and notifications, and only where GLUS_SYNC lets it."
	case cleanCommand:
		return "glus clean [--pretend|--plan] [OPTION]...",
			"Remove the packages that nothing needs, keeping their configuration files,\n" +
				"  then the package archives that apt downloaded, as glus update --clean does."
	default:
		return "glus maintain [--pretend|--plan] [OPTION]...",
			"Check the system as the end of glus update does: configure what dpkg left\n" +
				"  unconfigured and check the dependencies, without upgrading packages."
	}
}

// gentooAbout is what a command besides update does on Gentoo: its usage line and its description.
func gentooAbout(command string) (string, string) {
	switch command {
	case syncCommand:
		return "glus sync [--plan] [OPTION]...",
			"Sync Portage as glus update does: between the sync hooks, with its lock,\n" +
				"  mounts, logs and notifications, and only where GLUS_SYNC lets it."
	case cleanCommand:
		return "glus clean [--pretend|--plan] [OPTION]... [PACKAGE]...",
			"Remove the packages that nothing needs, then the source archives, and the\n" +
				"  binary packages where the host uses them, as glus update --clean does.\n" +
				"  The packages named go first, with their entries of world, when no other\n" +
				"  package needs them; else it tells which do, and removes nothing."
	case clientsCommand:
		return "glus clients [--pretend|--plan] [OPTION]... [CLIENT|REGEX]...",
			"Install the binary packages of this host on its clients over SSH, as the end\n" +
				"  of glus update does: those of GLUS_CLIENTS, or the ones named by their\n" +
				"  destination, host, first label of the host or a regular expression."
	default:
		return "glus maintain [--pretend|--plan] [OPTION]...",
			"Check the system and rebuild what Perl and library updates broke, as the end\n" +
				"  of glus update does, without updating packages."
	}
}

// help is the help of the command with the values that the options have now. Besides update, a command describes
// its options with the paragraphs of the manual that name them.
func (s *settings) help(confFile string) string {
	if s.command == updateCommand {
		return s.fill(s.manual(), confFile)
	}

	usage, description := s.about()
	hooks := s.hooks()

	parts := []string{
		s.fill("  Gentoo Linux Utility Suite: "+s.command+"\n\n  Usage: "+usage+"\n  "+description+"\n\n  OPTIONS:\n"+
			strings.Join(s.optionsHelp(), "\n\n")+"\n\n\n", confFile),
	}

	if len(hooks) > 0 {
		parts = append(parts, "    Hooks:\n")
		for _, hook := range hooks {
			parts = append(parts, "      "+hook+": \""+s.vars[hook]+"\"\n")
		}

		parts = append(parts, "\n")
	}

	parts = append(parts, "    Configuration file: "+confFile+"\n",
		"    Report bugs to: <https://github.com/inode64/glus/issues>\n")

	return strings.Join(parts, "")
}

// optionsHelp are the paragraphs of the manual that describe an option that the command takes, in their order, with
// those of the version and the help.
func (s *settings) optionsHelp() []string {
	options := s.options()

	var paragraphs []string

	for chunk := range strings.SplitSeq(s.manual(), "\n\n") {
		lines := strings.Split(chunk, "\n")
		// The first option of a section shares its chunk with the section's heading.
		for len(lines) > 0 && (strings.TrimSpace(lines[0]) == "" || strings.HasSuffix(lines[0], ":")) {
			lines = lines[1:]
		}

		if len(lines) == 0 {
			continue
		}

		for word := range strings.FieldsSeq(lines[0]) {
			name := strings.Replace(strings.TrimSuffix(word, ","), "[no-]", "", 1)
			if _, found := options[name]; found || name == "-v" || name == "-h" {
				paragraphs = append(paragraphs, strings.Join(lines, "\n"))

				break
			}
		}
	}

	return paragraphs
}

// fill replaces the words in braces of a help text with the values that the options have now.
func (s *settings) fill(text, confFile string) string {
	return strings.NewReplacer(
		"{sync}", s.sync, "{mount}", s.mount, "{exclude}", s.exclude, "{pretend}", s.pretend, "{check}", s.check,
		"{qcheck}", s.qcheck, "{webapps}", s.webapps, "{clean}", s.clean, "{fetch}", s.fetch, "{binary}", s.binary,
		"{packages}", s.packages, "{go}", s.golang, "{modules}", s.modules, "{live}", s.live,
		"{security}", s.security, "{system}", s.system, "{dryRun}", strconv.FormatBool(s.dryRun),
		"{debug}", s.debug, "{quiet}", s.quiet, "{color}", s.color, "{email}", s.email, "{notify}", s.notify,
		"{logDir}", s.logDir, "{logRetention}", s.logRetention, "{logRotations}", s.logRotations,
		"{fetchAttempts}", s.fetchAttempts, "{fetchDelay}", s.fetchDelay, "{cancelGrace}", s.cancelGrace,
		"{minFree}", s.minFree,
		"{beforeSync}", s.vars[beforeSync], "{afterSync}", s.vars[afterSync],
		"{beforeCompile}", s.vars[beforeCompile], "{afterCompile}", s.vars[afterCompile], "{confFile}", confFile,
		"{clientsClean}", s.clientsClean, "{beforeClients}", s.vars[beforeClients],
		"{clientKeepsEtc}", s.vars[clientKeepsEtc], "{clientPrepare}", s.vars[clientPrepare],
		"{clientMounted}", s.vars[clientMounted], "{clientFinish}", s.vars[clientFinish],
		"{healthchecksVariable}", healthchecksVariable(s.command),
	).Replace(text)
}
