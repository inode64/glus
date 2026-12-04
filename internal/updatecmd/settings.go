package updatecmd

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	yes  = "true"
	no   = "false" //nolint:varnamelen // The pair of glus.conf's words, yes and no, reads as the settings do.
	auto = "auto"
	// never and always are the notification policies besides the default, failures.
	never  = "never"
	always = "always"
	// The hooks: commands that glus.conf sets to run around the sync and the builds.
	beforeSync    = "GLUS_BEFORE_SYNC"
	afterSync     = "GLUS_AFTER_SYNC"
	beforeCompile = "GLUS_BEFORE_COMPILE"
	afterCompile  = "GLUS_AFTER_COMPILE"
)

var (
	errHelp    = errors.New("help requested")
	errVersion = errors.New("version requested")

	emailPattern = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
	slackPattern = regexp.MustCompile(
		`^https://hooks\.slack(-gov)?\.com/services/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`,
	)
	numberPattern = regexp.MustCompile(`^(0|[1-9]\d{0,5})$`)
)

// usageError is a mistake on the command line, worded as glus.sh words it.
type usageError struct {
	text string
}

func (e usageError) Error() string {
	return e.text
}

// settings are the options of a run. Like glus.sh, it keeps them as words until validate checks them; the numbers
// are filled in by validate.
type settings struct {
	// vars are the variables of the environment and of glus.conf.
	vars                                           map[string]string
	sync, mount, fetch, exclude, pretend, check    string
	qcheck, clean, binary, golang, modules, live   string
	packages, security, color, email, quiet, debug string
	system, world, full, logDir, logRetention      string
	logRotations, fetchAttempts, fetchDelay        string
	cancelGrace, slackWebhook, notify              string
	retention, rotations, attempts, delay, grace   int
	packagesOnly, dryRun                           bool
}

// option is a command-line option: a switch, which gets "true" or "false" from its name, or one with a word.
type option struct {
	set  func(value string)
	word bool
}

// newSettings reads the defaults from vars as glus.sh does: a variable that is set, even empty, wins.
func newSettings(vars map[string]string) *settings {
	get := func(name, fallback string) string {
		value, found := vars[name]
		if !found {
			return fallback
		}

		return value
	}

	return &settings{
		vars: vars, sync: get("GLUS_SYNC", auto), mount: get("GLUS_MOUNT", auto), fetch: get("GLUS_FETCH", no),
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
		packagesOnly: false, dryRun: false,
	}
}

// parse reads the command line as glus.sh's opt_parse: "--name=value", grouped short switches and "-xWORD"; the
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
			return nil
		}

		opt, known := options[args[0]]
		if !known && strings.HasPrefix(args[0], "-x") {
			opt, known = options["--color"], true
		}

		if !known {
			parts, err := splitOption(args[0])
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
// themselves.
func splitOption(arg string) ([]string, error) {
	switch {
	case strings.HasPrefix(arg, "--") && strings.Contains(arg, "="):
		name, value, _ := strings.Cut(arg, "=")

		return []string{name, value}, nil
	case len(arg) > 2 && arg[0] == '-' && arg[1] != '-':
		return []string{arg[:2], "-" + arg[2:]}, nil
	default:
		return nil, usageError{text: "Illegal option " + arg}
	}
}

// options are the command-line options by name.
func (s *settings) options() map[string]option {
	options := map[string]option{}

	add := func(word bool, set func(string), names ...string) {
		for _, name := range names {
			options[name] = option{set: set, word: word}
		}
	}

	for target, names := range map[*string][]string{
		&s.sync: {"-S", "--sync", "--no-sync"}, &s.pretend: {"-P", "--pretend", "--no-pretend"},
		&s.check: {"-c", "--check", "--no-check"}, &s.qcheck: {"--qcheck", "--no-qcheck"},
		&s.clean: {"-C", "--clean", "--no-clean"}, &s.golang: {"-g", "--go", "--no-go"},
		&s.modules: {"-m", "--modules", "--no-modules"}, &s.live: {"-l", "--live", "--no-live"},
		&s.security: {"-s", "--security", "--no-security"}, &s.system: {"--system", "--no-system"},
		&s.world: {"--world"}, &s.full: {"--full"}, &s.fetch: {"-f", "--fetch", "--no-fetch"},
		&s.debug: {"--debug", "--no-debug"}, &s.quiet: {"-q", "--quiet", "--no-quiet"},
	} {
		add(false, func(value string) { *target = value }, names...)
	}

	for target, names := range map[*string][]string{
		&s.exclude: {"-e", "--exclude"}, &s.packages: {"-p", "--packages"}, &s.binary: {"-b", "--binary"},
		&s.color: {"--color"}, &s.email: {"--email", "-email"}, &s.slackWebhook: {"--slack-webhook"},
		&s.notify: {"--notify"}, &s.logDir: {"--log-dir"}, &s.logRotations: {"--log-rotations"},
		&s.logRetention: {"--log-retention-days"}, &s.fetchAttempts: {"--fetch-attempts"},
		&s.fetchDelay: {"--fetch-delay"}, &s.cancelGrace: {"--cancel-grace"},
	} {
		add(true, func(value string) { *target = value }, names...)
	}

	add(true, func(value string) { s.packages, s.packagesOnly = value, true }, "--packages-only")
	add(false, func(value string) {
		s.mount = no
		if value == yes {
			s.mount = auto
		}
	}, "--mount", "--no-mount")
	add(false, func(string) { s.enableDryRun() }, "--dry-run", "--plan")
	add(false, func(string) { s.binary = no }, "--no-binary")
	add(false, func(string) { s.slackWebhook = "" }, "--no-slack")

	return options
}

// enableDryRun plans the run: commands are shown and not run, and nothing is quiet.
func (s *settings) enableDryRun() {
	s.dryRun, s.debug, s.quiet = true, yes, no
}

// validate checks the settings as glus.sh's validate_config does and fills in the numbers. It returns the
// problems, worded as glus.sh words them.
func (s *settings) validate(found func(string) bool) []string {
	var problems []string

	check := func(problem string) {
		if problem != "" {
			problems = append(problems, problem)
		}
	}

	check(choice("GLUS_SYNC", s.sync, yes, no, auto))
	check(choice("GLUS_MOUNT", s.mount, auto, no))

	for _, value := range []struct{ name, value string }{
		{"GLUS_FETCH", s.fetch},
		{"GLUS_PRETEND", s.pretend},
		{"GLUS_CHECK", s.check},
		{"GLUS_QCHECK", s.qcheck},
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
	} {
		check(boolean(value.name, value.value))
	}

	problems = append(problems, s.packagesOnlyProblems()...)
	check(choice("GLUS_BINARY", s.binary, no, yes, "only", auto, "autoonly"))
	check(choice("GLUS_COLOR", s.color, yes, no, auto))

	if s.email != "" && !emailPattern.MatchString(s.email) {
		check("Invalid GLUS_EMAIL: " + s.email + ". Expected an email address.")
	}

	check(choice("GLUS_NOTIFY", s.notify, "failures", always, never))
	problems = append(problems, s.numbers()...)

	if !strings.HasPrefix(s.logDir, "/") || strings.ContainsAny(s.logDir, "\n\r\t") {
		check("GLUS_LOG_DIR must be an absolute path without control whitespace")
	}

	if s.slackWebhook != "" && !slackPattern.MatchString(s.slackWebhook) {
		check("Invalid Slack incoming webhook URL (value hidden)")
	}

	for _, hook := range []string{beforeSync, afterSync, beforeCompile, afterCompile} {
		check(validHook(hook, s.vars[hook], found))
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
	} {
		value, err := strconv.Atoi(number.value)
		if err != nil || !numberPattern.MatchString(number.value) || value < number.minimum ||
			value > number.maximum {
			problems = append(problems, "Invalid "+number.name+": expected an integer from "+
				strconv.Itoa(number.minimum)+" to "+strconv.Itoa(number.maximum))

			continue
		}

		*number.target = value
	}

	return problems
}

// wordOf reads the word of the option args[0], attached ("-xauto") or next, as opt_arg_str does.
func wordOf(args []string) (string, int, error) {
	name := args[0]

	switch {
	case len(name) > 2 && !strings.HasPrefix(name, "--"):
		return checkWord(name, name[2:], 1)
	case len(args) > 1:
		return checkWord(name, args[1], 2) //nolint:mnd // The option and its word.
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

func boolean(name, value string) string {
	if value == yes || value == no {
		return ""
	}

	return "Invalid " + name + ": " + value + ". Expected true or false."
}

func choice(name, value string, choices ...string) string {
	if slices.Contains(choices, value) {
		return ""
	}

	return "Invalid " + name + ": " + value + ". Expected one of: " + strings.Join(choices, "|") + "."
}

// validHook checks that a hook splits into a command that exists.
func validHook(name, value string, found func(string) bool) string {
	args, err := splitHook(value)

	switch {
	case errors.Is(err, errShellOperators):
		return "Invalid " + name + ": shell operators are not supported. Use a wrapper script instead."
	case err != nil:
		return "Invalid " + name + ": unbalanced quotes or unparseable value: " + value
	case len(args) == 0 || found(args[0]):
		return ""
	default:
		return "Invalid " + name + ": command not found: " + args[0]
	}
}
