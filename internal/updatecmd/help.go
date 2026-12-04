package updatecmd

import (
	"strconv"
	"strings"
)

// helpText is the help of glus.sh for "glus update". The words in braces are replaced with the values that the
// options have when --help is read.
const helpText = `  Gentoo Linux Utility Suite: maintenance run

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

     -e, --exclude <EXCLUDE>, ${GLUS_EXCLUDE}
        Exclude packages.
        (default: "{exclude}")

     -P --[no-]pretend, ${GLUS_PRETEND}
        Instead of actually performing the merge, simply display what *would* have
        been installed if --pretend weren't used.
        (default: "{pretend}")

     -c --[no-]check, ${GLUS_CHECK}
        Check the system.
        (default: {check})

     --[no-]qcheck, ${GLUS_QCHECK}
        Verify installed package integrity with qcheck.
        (default: {qcheck})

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

     --packages-only <PACKAGES>
        Update only these packages and their required dependencies.
        Skip sync, toolchain changes, hooks and general maintenance.

     -g --[no-]go, ${GLUS_GO}
        Add go lang packages for update.
        (default: {go})

     -m --[no-]modules, ${GLUS_MODULES}
        Add kernel modules for update.
        (default: {modules})

     -l --[no-]live, ${GLUS_LIVE}
        Add live packages for update. (force compile)
        (default: {live})

     -s --[no-]security, ${GLUS_SECURITY}
        Compile security relevant packages (daily process, for example).
        (default: {security})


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


  MISC OPTIONS:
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

     --log-dir <absolute path>, ${GLUS_LOG_DIR}
        Persistent run logs (default: {logDir}).

     --log-retention-days <days>, ${GLUS_LOG_RETENTION_DAYS}
        Also expire completed runs by age; 0 disables age expiration (default: {logRetention}).

     --log-rotations <count>, ${GLUS_LOG_ROTATIONS}
        Keep this many runs, including the current run; 0 disables the limit (default: {logRotations}).

     --fetch-attempts <count>, ${GLUS_FETCH_ATTEMPTS}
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

    Configuration file: {confFile}
    Report bugs to: <https://github.com/inode64/glus/issues>
`

// help is the help with the values that the options have now.
func (s *settings) help(confFile string) string {
	return strings.NewReplacer(
		"{sync}", s.sync, "{mount}", s.mount, "{exclude}", s.exclude, "{pretend}", s.pretend, "{check}", s.check,
		"{qcheck}", s.qcheck, "{clean}", s.clean, "{fetch}", s.fetch, "{binary}", s.binary,
		"{packages}", s.packages, "{go}", s.golang, "{modules}", s.modules, "{live}", s.live,
		"{security}", s.security, "{system}", s.system, "{dryRun}", strconv.FormatBool(s.dryRun),
		"{debug}", s.debug, "{quiet}", s.quiet, "{color}", s.color, "{email}", s.email, "{notify}", s.notify,
		"{logDir}", s.logDir, "{logRetention}", s.logRetention, "{logRotations}", s.logRotations,
		"{fetchAttempts}", s.fetchAttempts, "{fetchDelay}", s.fetchDelay, "{cancelGrace}", s.cancelGrace,
		"{beforeSync}", s.vars[beforeSync], "{afterSync}", s.vars[afterSync],
		"{beforeCompile}", s.vars[beforeCompile], "{afterCompile}", s.vars[afterCompile], "{confFile}", confFile,
	).Replace(helpText)
}
