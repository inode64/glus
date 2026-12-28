package updatecmd

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/compilerplan"
	"github.com/inode64/glus/internal/healthchecks"
	"github.com/inode64/glus/portage/atom"
)

const (
	// deepOption is the option of the runs that emerge takes too.
	deepOption = "--deep"
	yes        = "true"
	no         = "false" //nolint:varnamelen // The pair of glus.yml's words, yes and no, reads as the settings do.
	auto       = "auto"
	// autoOnly installs only binary packages, when PKGDIR has their index.
	autoOnly = "autoonly"
	// never and always are the notification policies besides the default, failures.
	never  = "never"
	always = "always"
	// The hooks: commands that glus.yml sets to run around the sync and the builds.
	beforeSync    = "GLUS_BEFORE_SYNC"
	afterSync     = "GLUS_AFTER_SYNC"
	beforeCompile = "GLUS_BEFORE_COMPILE"
	afterCompile  = "GLUS_AFTER_COMPILE"
	beforeClients = "GLUS_BEFORE_CLIENTS"
	// The hooks that run on each client, in the order of its update.
	clientKeepsEtc = "GLUS_CLIENT_KEEPS_ETC"
	clientPrepare  = "GLUS_CLIENT_PREPARE"
	clientMounted  = "GLUS_CLIENT_MOUNTED"
	clientFinish   = "GLUS_CLIENT_FINISH"
)

// Groups of options, by the commands besides update that take them; update takes every option.
const (
	updateOnly   = iota
	runGroup     // every command: where it mounts, logs and reports
	syncGroup    // glus sync: whether it syncs
	emergeGroup  // glus clean and glus maintain: how emerge runs
	checkGroup   // glus maintain: the checks
	pretendGroup // glus clean, glus maintain and glus clients: whether they only show what they would do
	clientsGroup // glus clients: how the clients are updated
	depsGroup    // glus clean: which installed dependencies count
)

var (
	errHelp    = errors.New("help requested")
	errVersion = errors.New("version requested")

	emailPattern = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
	slackPattern = regexp.MustCompile(
		`^https://hooks\.slack(-gov)?\.com/services/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`,
	)
	numberPattern = regexp.MustCompile(`^(0|[1-9]\d{0,6})$`)
)

// usageError is a mistake on the command line, worded as glus.sh worded it.
type usageError struct {
	text string
}

func (e usageError) Error() string {
	return e.text
}

// settings are the options of a run. As glus.sh did, it keeps them as words until validate checks them; the numbers
// are filled in by validate.
type settings struct {
	// vars are the variables of the environment and of glus.yml.
	vars map[string]string
	// command is the command that runs: update, or one that runs a part of it.
	command                                        string
	sync, mount, fetch, exclude, pretend, check    string
	qcheck, clean, binary, golang, modules, live   string
	packages, security, color, email, quiet, debug string
	system, world, full, logDir, logRetention      string
	logRotations, fetchAttempts, fetchDelay        string
	cancelGrace, slackWebhook, notify              string
	// minFree is the free space in GiB that the builds want, as given; minFreeGB once checked.
	minFree string
	// healthchecks is the ping URL of the check of the command.
	healthchecks, webapps string
	// categories are those whose installed packages --rebuild builds again.
	categories                                 string
	compiler, compilerPackages, includeUnknown string
	// deep and withBdeps are explicit dependency options for this update, not persisted defaults.
	deep, withBdeps string
	// interactive shows what each emerge would build on a full-screen list first; glus.yml does not set it.
	interactive string
	// clients are the SSH destinations of the clients that install the binary packages of this system.
	clients, clientsClean, clientsEtc, clientsEtcExclude string
	// selection names the clients that glus clients updates; chosen are those it chooses, every one without it.
	selection, chosen []string
	// removals are the installed packages that glus clean removes before the others that nothing needs.
	removals                                     []string
	retention, rotations, attempts, delay, grace int
	minFreeGB                                    int
	packagesOnly, rebuild, dryRun                bool
	// debian is set on Debian and Ubuntu, where apt keeps the system: the options of Portage are refused there.
	debian bool
}

// option is a command-line option: a switch, which gets "true" or "false" from its name, or one with a word.
type option struct {
	set  func(value string)
	word bool
}

// newSettings reads the defaults from vars as glus.sh did: a variable that is set, even empty, wins.
func newSettings(vars map[string]string) *settings {
	get := func(name, fallback string) string {
		value, found := vars[name]
		if !found {
			return fallback
		}

		return value
	}

	return &settings{
		vars: vars, command: updateCommand, sync: get("GLUS_SYNC", auto), mount: get("GLUS_MOUNT", auto),
		fetch:   get("GLUS_FETCH", no),
		exclude: get("GLUS_EXCLUDE", ""), pretend: get("GLUS_PRETEND", no), check: get("GLUS_CHECK", yes),
		qcheck: get("GLUS_QCHECK", no), clean: get("GLUS_CLEAN", no), binary: get("GLUS_BINARY", no),
		golang: get("GLUS_GO", no), modules: get("GLUS_MODULES", no), live: get("GLUS_LIVE", no),
		packages: get("GLUS_PACKAGES", ""), security: get("GLUS_SECURITY", yes), color: get("GLUS_COLOR", yes),
		email: get("GLUS_EMAIL", ""), quiet: get("GLUS_QUIET", no), debug: get("GLUS_DEBUG", no), system: no,
		world: no, full: no, logDir: cmp.Or(vars["GLUS_LOG_DIR"], "/var/log/glus"),
		logRetention: get("GLUS_LOG_RETENTION_DAYS", "0"), logRotations: get("GLUS_LOG_ROTATIONS", "10"),
		fetchAttempts: get("GLUS_FETCH_ATTEMPTS", "3"), fetchDelay: get("GLUS_FETCH_DELAY", "300"),
		cancelGrace: get("GLUS_CANCEL_GRACE", "10"), slackWebhook: get("GLUS_SLACK_WEBHOOK", ""),
		notify: get("GLUS_NOTIFY", "failures"), retention: 0, rotations: 0, attempts: 0, delay: 0, grace: 0,
		minFree: get("GLUS_MIN_FREE_GB", "2"), minFreeGB: 0,
		healthchecks: vars[healthchecksVariable(updateCommand)], webapps: get("GLUS_WEBAPPS", yes),
		compiler: "", compilerPackages: "", includeUnknown: no,
		categories: "", packagesOnly: false, rebuild: false, dryRun: false,
		deep: no, withBdeps: "", interactive: no,
		clients: get("GLUS_CLIENTS", ""), clientsClean: get("GLUS_CLIENTS_CLEAN", no),
		clientsEtc: get("GLUS_CLIENTS_ETC", yes), clientsEtcExclude: get("GLUS_CLIENTS_ETC_EXCLUDE", ""),
		selection: nil, chosen: nil, removals: nil, debian: false,
	}
}

// restrict makes the settings those of command. glus maintain checks and rebuilds whatever glus.yml sets for
// update, but does not remove packages, which glus clean does. Only glus update only downloads, and the pretend
// mode of glus.yml holds only for the commands that take --pretend: glus sync, which does not, syncs.
func (s *settings) restrict(command string) {
	s.command, s.healthchecks = command, s.vars[healthchecksVariable(command)]

	if command == maintainCommand {
		s.clean = no
	}

	if !s.takes(updateOnly) {
		s.fetch = no
	}

	if !s.takes(pretendGroup) {
		s.pretend = no
	}
}

// bdepsOption is the --with-bdeps of the runs that update a set with its dependencies: those that build them are
// updated too, unless the settings say otherwise.
func (s *settings) bdepsOption() string {
	return "--with-bdeps=" + s.bdeps()
}

func (s *settings) bdeps() string {
	return cmp.Or(s.withBdeps, "y")
}

// hooks are the hooks of glus.yml that the command runs.
func (s *settings) hooks() []string {
	switch s.command {
	case syncCommand:
		return []string{beforeSync, afterSync}
	case cleanCommand:
		return nil
	case maintainCommand:
		return []string{beforeCompile, afterCompile}
	case clientsCommand:
		return clientHooks()
	default:
		return allHooks()
	}
}

// allHooks are the hooks of glus.yml, in the order that a run meets them.
func allHooks() []string {
	return append([]string{beforeSync, afterSync, beforeCompile, afterCompile}, clientHooks()...)
}

// clientHooks are the hooks of the update of the clients: the first runs here, the others on each client.
func clientHooks() []string {
	return []string{beforeClients, clientKeepsEtc, clientPrepare, clientMounted, clientFinish}
}

// title names the command in the summary and the email subject: GLUS alone is the update, as in glus.sh's.
func (s *settings) title() string {
	if s.command == updateCommand {
		return "GLUS"
	}

	return "GLUS " + s.command
}

// logPrefix starts the names of the command's log directories. Each command keeps its own rotation, so that
// frequent syncs do not remove the logs of the updates.
func (s *settings) logPrefix() string {
	if s.command == updateCommand {
		return "run-"
	}

	return s.command + "-"
}

// parse reads the command line as glus.sh's opt_parse did: "--name=value", grouped short switches and "-xWORD"; the
// arguments after "--" are ignored.
func (s *settings) parse(args []string) error {
	options := s.options()

	for len(args) > 0 {
		switch args[0] {
		case "-v", "--version":
			return errVersion
		case "-h", "--help":
			return errHelp
		case "--":
			s.operands(args[1:]...)

			return nil
		}

		if s.operand(args[0]) {
			args = args[1:]

			continue
		}

		opt, known := options[args[0]]
		if !known && strings.HasPrefix(args[0], "-x") {
			opt, known = options["--color"], true
		}

		if !known {
			parts, err := s.splitOption(args[0])
			if err != nil {
				return err
			}

			args = append(parts, args[1:]...)

			continue
		}

		used, err := opt.apply(args)
		if err != nil {
			return err
		}

		args = args[used:]
	}

	return nil
}

// operands takes the arguments that are not options: the clients that glus clients updates, or the packages that
// glus clean removes. The other commands take none, and it tells whether it took them.
func (s *settings) operands(args ...string) bool {
	switch s.command {
	case clientsCommand:
		s.selection = append(s.selection, args...)
	case cleanCommand:
		s.removals = append(s.removals, args...)
	default:
		return false
	}

	return true
}

// operand takes arg when it is not an option and the command takes operands, and tells whether it took it.
func (s *settings) operand(arg string) bool {
	return !strings.HasPrefix(arg, "-") && s.operands(arg)
}

// apply sets the option args[0] from its name or its word, and returns how many arguments it took.
func (o option) apply(args []string) (int, error) {
	if !o.word {
		o.set(strconv.FormatBool(!strings.HasPrefix(args[0], "--no-")))

		return 1, nil
	}

	value, used, err := wordOf(args)
	if err != nil {
		return 0, err
	}

	o.set(value)

	return used, nil
}

// splitOption splits "--name=value" and grouped short options ("-Sq" into "-S" and "-q") that are not options
// themselves. On Debian and Ubuntu, it refuses the options of Portage.
func (s *settings) splitOption(arg string) ([]string, error) {
	switch {
	case s.debian && slices.Contains(gentooOptions(), arg):
		return nil, usageError{text: "Option " + arg + " is only for Gentoo"}
	case strings.HasPrefix(arg, "--") && strings.Contains(arg, "="):
		name, value, _ := strings.Cut(arg, "=")

		return []string{name, value}, nil
	case len(arg) > 2 && arg[0] == '-' && arg[1] != '-':
		return []string{arg[:2], "-" + arg[2:]}, nil
	default:
		return nil, usageError{text: "Illegal option " + arg}
	}
}

// options are the command-line options of the command by name.
func (s *settings) options() map[string]option {
	options := map[string]option{}

	add := func(word bool, group int, set func(string), names ...string) {
		if !s.takes(group) {
			return
		}

		for _, name := range names {
			options[name] = option{set: set, word: word}
		}
	}

	for _, named := range s.switches() {
		add(false, named.group, func(value string) { *named.target = value }, named.names...)
	}

	for _, named := range s.words() {
		add(true, named.group, func(value string) { *named.target = value }, named.names...)
	}

	add(true, updateOnly, func(value string) { s.packages, s.packagesOnly = value, true }, "--packages-only")
	add(true, updateOnly, func(value string) { s.categories, s.rebuild = value, true }, "--rebuild")
	add(true, updateOnly, func(value string) { s.compiler = cmp.Or(value, " ") }, "--rebuild-compiler")
	add(true, updateOnly, func(value string) { s.compilerPackages = cmp.Or(value, " ") }, "--rebuild-packages")
	add(false, updateOnly, func(value string) { s.includeUnknown = value }, "--include-unknown")
	add(false, runGroup, func(value string) {
		s.mount = no
		if value == yes {
			s.mount = auto
		}
	}, "--mount", "--no-mount")
	add(false, runGroup, func(string) { s.enableDryRun() }, "--dry-run", "--plan")
	add(false, emergeGroup, func(string) { s.binary = no }, "--no-binary")
	add(false, runGroup, func(string) { s.slackWebhook = "" }, "--no-slack")
	add(false, runGroup, func(string) { s.healthchecks = "" }, "--no-healthchecks")

	if s.debian {
		for _, name := range gentooOptions() {
			delete(options, name)
		}
	}

	// glus maintain checks no free space on Debian and Ubuntu, where it builds and downloads nothing.
	if s.debian && s.command == maintainCommand {
		delete(options, "--min-free-gb")
	}

	return options
}

// gentooOptions are the options of the runs that tell Portage what to do, which Debian and Ubuntu do not take.
func gentooOptions() []string {
	return []string{
		"--mount", "--no-mount", "-b", "--binary", "--no-binary", "-e", "-X", "--exclude", "-p", "--packages", "-g",
		"--go", "--no-go", "-m", "--modules", "--no-modules", "-l", "--live", "--no-live", "-s", "--security",
		"--no-security", "--system", "--no-system", "--world", "--full", "-D", deepOption, "--no-deep", "--with-bdeps",
		"--rebuild", "--rebuild-compiler", "--rebuild-packages", "--include-unknown", "--webapps", "--no-webapps",
		"--clients-clean", "--no-clients-clean", "-i", "--interactive",
	}
}

// namedSetting is a setting with the names of its options, and the group of commands that take them.
type namedSetting struct {
	target *string
	names  []string
	group  int
}

// switches are the settings that options switch on and off.
func (s *settings) switches() []namedSetting {
	return []namedSetting{
		{&s.sync, []string{"-S", "--sync", "--no-sync"}, syncGroup},
		{&s.pretend, []string{"-P", "--pretend", "--no-pretend"}, pretendGroup},
		{&s.clientsClean, []string{"--clients-clean", "--no-clients-clean"}, clientsGroup},
		{&s.check, []string{"-c", "--check", "--no-check"}, checkGroup},
		{&s.qcheck, []string{"--qcheck", "--no-qcheck"}, checkGroup},
		{&s.webapps, []string{"--webapps", "--no-webapps"}, checkGroup},
		{&s.clean, []string{"-C", "--clean", "--no-clean"}, updateOnly},
		{&s.golang, []string{"-g", "--go", "--no-go"}, updateOnly},
		{&s.modules, []string{"-m", "--modules", "--no-modules"}, updateOnly},
		{&s.live, []string{"-l", "--live", "--no-live"}, updateOnly},
		{&s.security, []string{"-s", "--security", "--no-security"}, updateOnly},
		{&s.system, []string{"--system", "--no-system"}, updateOnly},
		{&s.world, []string{"--world"}, updateOnly},
		{&s.full, []string{"--full"}, updateOnly},
		{&s.deep, []string{"-D", deepOption, "--no-deep"}, updateOnly},
		{&s.fetch, []string{"-f", "--fetch", "--no-fetch"}, updateOnly},
		{&s.interactive, []string{"-i", "--interactive"}, updateOnly},
		{&s.debug, []string{"--debug", "--no-debug"}, runGroup},
		{&s.quiet, []string{"-q", "--quiet", "--no-quiet"}, runGroup},
	}
}

// words are the settings that options give a word.
func (s *settings) words() []namedSetting {
	return []namedSetting{
		{&s.exclude, []string{"-e", "-X", "--exclude"}, emergeGroup},
		{&s.packages, []string{"-p", "--packages"}, updateOnly},
		{&s.withBdeps, []string{"--with-bdeps"}, depsGroup},
		{&s.binary, []string{"-b", "--binary"}, emergeGroup},
		{&s.color, []string{"--color"}, runGroup},
		{&s.email, []string{"--email", "-email"}, runGroup},
		{&s.slackWebhook, []string{"--slack-webhook"}, runGroup},
		{&s.healthchecks, []string{"--healthchecks"}, runGroup},
		{&s.notify, []string{"--notify"}, runGroup},
		{&s.logDir, []string{"--log-dir"}, runGroup},
		{&s.logRotations, []string{"--log-rotations"}, runGroup},
		{&s.logRetention, []string{"--log-retention-days"}, runGroup},
		{&s.fetchAttempts, []string{"--fetch-attempts"}, updateOnly},
		{&s.fetchDelay, []string{"--fetch-delay"}, updateOnly},
		{&s.cancelGrace, []string{"--cancel-grace"}, runGroup},
		{&s.minFree, []string{"--min-free-gb"}, checkGroup},
	}
}

// takes tells whether the command takes the options of group.
func (s *settings) takes(group int) bool {
	switch s.command {
	case syncCommand:
		return group == runGroup || group == syncGroup
	case cleanCommand:
		return group == runGroup || group == emergeGroup || group == pretendGroup || group == depsGroup
	case maintainCommand:
		return group == runGroup || group == emergeGroup || group == checkGroup || group == pretendGroup
	case clientsCommand:
		return group == runGroup || group == clientsGroup || group == pretendGroup
	default:
		return true
	}
}

// enableDryRun plans the run: commands are shown and not run, and nothing is quiet.
func (s *settings) enableDryRun() {
	s.dryRun, s.debug, s.quiet = true, yes, no
}

// validate checks the settings as glus.sh's validate_config did and fills in the numbers. It returns the
// problems, worded as glus.sh worded them.
func (s *settings) validate(found func(string) bool) []string {
	var problems []string

	check := func(problem string) {
		if problem != "" {
			problems = append(problems, problem)
		}
	}

	check(choice("GLUS_SYNC", s.sync, yes, no, auto))
	check(choice("GLUS_MOUNT", s.mount, auto, no))
	check(choice("--with-bdeps", s.withBdeps, "", "y", "n"))

	for _, value := range []struct{ name, value string }{
		{"GLUS_FETCH", s.fetch},
		{"GLUS_PRETEND", s.pretend},
		{"GLUS_CHECK", s.check},
		{"GLUS_QCHECK", s.qcheck},
		{"GLUS_WEBAPPS", s.webapps},
		{"GLUS_CLEAN", s.clean},
		{"GLUS_GO", s.golang},
		{"GLUS_MODULES", s.modules},
		{"GLUS_LIVE", s.live},
		{"GLUS_SECURITY", s.security},
		{"GLUS_QUIET", s.quiet},
		{"GLUS_DEBUG", s.debug},
		{"system", s.system},
		{"world", s.world},
		{"full", s.full},
		{deepOption, s.deep},
	} {
		check(boolean(value.name, value.value))
	}

	problems = slices.Concat(problems, s.packagesOnlyProblems(), s.rebuildProblems(), s.clientsProblems())
	problems = slices.Concat(problems, s.compilerProblems(), s.removalProblems())
	check(choice("GLUS_BINARY", s.binary, no, yes, "only", auto, autoOnly))
	check(choice("GLUS_COLOR", s.color, yes, no, auto))

	if s.email != "" && !emailPattern.MatchString(s.email) {
		check(invalid("GLUS_EMAIL", s.email+". Expected an email address."))
	}

	check(choice("GLUS_NOTIFY", s.notify, "failures", always, never))
	problems = append(problems, s.numbers()...)

	if !strings.HasPrefix(s.logDir, "/") || strings.ContainsAny(s.logDir, "\n\r\t") {
		check("GLUS_LOG_DIR must be an absolute path without control whitespace")
	}

	if s.slackWebhook != "" && !slackPattern.MatchString(s.slackWebhook) {
		check("Invalid Slack incoming webhook URL (value hidden)")
	}

	if s.healthchecks != "" && !healthchecks.Valid(s.healthchecks) {
		check("Invalid Healthchecks ping URL of glus " + s.command + " (value hidden)")
	}

	problems = append(problems, s.hookProblems(found)...)

	return problems
}

// removalProblems checks that the packages that glus clean removes are atoms of Portage.
func (s *settings) removalProblems() []string {
	if s.debian && len(s.removals) > 0 {
		return []string{"glus clean removes the packages it names only on Gentoo"}
	}

	var problems []string

	for _, name := range s.removals {
		_, err := atom.ParseDep(name, atom.DepOptions{Wildcards: false, Blockers: false})
		if err != nil {
			problems = append(problems, "glus clean removes installed packages, named as category/name or as an "+
				"atom: "+name)
		}
	}

	return problems
}

// packagesOnlyProblems checks that --packages-only has packages, and no set that it would leave out.
func (s *settings) packagesOnlyProblems() []string {
	var problems []string

	if !s.packagesOnly {
		return nil
	}

	if strings.TrimSpace(s.packages) == "" {
		problems = append(problems, "--packages-only requires at least one package")
	}

	if s.system == yes || s.world == yes || s.full == yes {
		problems = append(problems, "--packages-only cannot be combined with --system, --world or --full")
	}

	return problems
}

// rebuildProblems checks that --rebuild has categories, and no other choice of packages.
func (s *settings) rebuildProblems() []string {
	var problems []string

	if !s.rebuild {
		return nil
	}

	categories := fields(s.categories)
	if len(categories) == 0 {
		problems = append(problems, "--rebuild requires at least one category")
	}

	for _, category := range categories {
		if !atom.ValidCategory(category) {
			problems = append(problems, "Invalid category for --rebuild: "+category+". Expected one such as dev-ruby.")
		}
	}

	if s.packagesOnly || s.system == yes || s.world == yes || s.full == yes {
		problems = append(problems, "--rebuild cannot be combined with --packages-only, --system, --world or --full")
	}

	return problems
}

// hookProblems checks the hooks that the command runs: that they exist, but for those that run on the clients,
// whose syntax only can be checked here.
func (s *settings) hookProblems(found func(string) bool) []string {
	var problems []string

	for _, hook := range s.hooks() {
		exists := found
		if hook != beforeClients && slices.Contains(clientHooks(), hook) {
			exists = func(string) bool { return true }
		}

		if problem := validHook(hook, s.vars[hook], exists); problem != "" {
			problems = append(problems, problem)
		}
	}

	return problems
}

// clientsProblems checks the clients of glus.yml, and chooses those of glus clients.
func (s *settings) clientsProblems() []string {
	var problems []string

	for _, value := range []struct{ name, value string }{
		{"GLUS_CLIENTS_CLEAN", s.clientsClean},
		{"GLUS_CLIENTS_ETC", s.clientsEtc},
	} {
		if problem := boolean(value.name, value.value); problem != "" {
			problems = append(problems, problem)
		}
	}

	clients := fields(s.clients)
	for _, client := range clients {
		if !destinationPattern.MatchString(client) {
			problems = append(problems, "Invalid client in GLUS_CLIENTS: "+client+". Expected an SSH destination "+
				"such as root@host.example.com.")
		}
	}

	if s.command != clientsCommand {
		s.chosen = clients

		return problems
	}

	if len(clients) == 0 {
		return append(problems, "glus clients updates the clients of GLUS_CLIENTS, and glus.yml has none")
	}

	chosen, unmatched := chooseClients(clients, s.selection)
	s.chosen = chosen

	return append(problems, unmatched...)
}

// partial tells a run that does not bring the whole system up to date: in pretend mode, one that only downloads,
// or a selective one.
func (s *settings) partial() bool {
	return s.pretend == yes || s.fetch != no || s.selective()
}

// selective tells a run that builds only the packages that its command line names, and leaves the rest of the
// maintenance out, or that updates only the clients that it names.
func (s *settings) selective() bool {
	return s.packagesOnly || s.rebuild || s.compiler != "" || len(s.selection) > 0
}

// numbers checks and converts the numeric settings.
func (s *settings) numbers() []string {
	var problems []string

	for _, number := range []struct {
		target           *int
		name, value      string
		minimum, maximum int
	}{
		{&s.retention, "GLUS_LOG_RETENTION_DAYS", s.logRetention, 0, 36500},
		{&s.rotations, "GLUS_LOG_ROTATIONS", s.logRotations, 0, 100000},
		{&s.attempts, "GLUS_FETCH_ATTEMPTS", s.fetchAttempts, 1, 100},
		{&s.delay, "GLUS_FETCH_DELAY", s.fetchDelay, 0, 86400},
		{&s.grace, "GLUS_CANCEL_GRACE", s.cancelGrace, 0, 300},
		{&s.minFreeGB, "GLUS_MIN_FREE_GB", s.minFree, 0, 1000000},
	} {
		value, err := strconv.Atoi(number.value)
		if err != nil || !numberPattern.MatchString(number.value) || value < number.minimum ||
			value > number.maximum {
			problems = append(problems, invalid(number.name, "expected an integer from "+
				strconv.Itoa(number.minimum)+" to "+strconv.Itoa(number.maximum)))

			continue
		}

		*number.target = value
	}

	return problems
}

// wordOf reads the word of the option args[0], attached ("-xauto") or next, as opt_arg_str does.
func wordOf(args []string) (string, int, error) {
	const apart = 2 // The option and its word.

	name := args[0]

	switch {
	case len(name) > 2 && !strings.HasPrefix(name, "--"):
		return checkWord(name, name[2:], 1)
	case len(args) > 1:
		return checkWord(name, args[1], apart)
	default:
		return "", 0, usageError{text: "No argument for " + name + " option"}
	}
}

func checkWord(name, value string, used int) (string, int, error) {
	if strings.HasPrefix(value, "-") {
		return "", 0, usageError{text: "Non a valid argument for " + name + " option"}
	}

	return value, used, nil
}

// invalid words why the setting name has an invalid value.
func invalid(name, why string) string {
	return "Invalid " + name + ": " + why
}

func boolean(name, value string) string {
	if value == yes || value == no {
		return ""
	}

	return invalid(name, value+". Expected true or false.")
}

func choice(name, value string, choices ...string) string {
	if slices.Contains(choices, value) {
		return ""
	}

	return invalid(name, value+". Expected one of: "+strings.Join(choices, "|")+".")
}

// validHook checks that a hook splits into a command that exists.
func validHook(name, value string, found func(string) bool) string {
	args, err := splitHook(value)

	switch {
	case errors.Is(err, errShellOperators):
		return invalid(name, "shell operators are not supported. Use a wrapper script instead.")
	case err != nil:
		return invalid(name, "unbalanced quotes or unparseable value: "+value)
	case len(args) == 0 || found(args[0]):
		return ""
	default:
		return invalid(name, "command not found: "+args[0])
	}
}

func (s *settings) compilerProblems() []string {
	if s.compiler == "" {
		if s.includeUnknown == yes || s.compilerPackages != "" {
			return []string{"--include-unknown and --rebuild-packages require --rebuild-compiler"}
		}

		return nil
	}

	var problems []string

	_, err := compilerplan.Parse(s.compiler)
	if err != nil {
		problems = append(problems, err.Error())
	}

	if s.compilerPackages != "" && len(fields(s.compilerPackages)) == 0 {
		problems = append(problems, "--rebuild-packages requires at least one installed atom or set")
	}

	if s.rebuild || s.packagesOnly || s.system == yes || s.world == yes || s.full == yes {
		problems = append(
			problems,
			"--rebuild-compiler cannot be combined with --rebuild, --packages-only, --system, --world or --full",
		)
	}

	if s.deep == yes || s.withBdeps == "n" {
		problems = append(
			problems,
			"--rebuild-compiler fixes installed versions and includes build dependencies; omit --deep and --with-bdeps=n",
		)
	}

	return problems
}
