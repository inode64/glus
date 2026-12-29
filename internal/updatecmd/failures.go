package updatecmd

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/atom"
)

const (
	// fetchPhase is the phase of a failure to download the sources.
	fetchPhase = "fetch"
	// failureLines are the lines that the summary shows of each failure: the message of die and the errors of the
	// build.
	failureLines = 6
	// errorLines are the errors of the build among them.
	errorLines = 3
	// contextLines are the lines before the end of a build that the output of emerge keeps for its errors, when its
	// build log is gone.
	contextLines = 200
	// buildLogTail is how much of the end of a build log is read for its errors.
	buildLogTail = 512 << 10
	// lineWidth bounds a line of a failure, as a command line of the compiler can take thousands of characters.
	lineWidth = 200
	// badChecksum is the cause of a file that is not the one that Portage expects.
	badChecksum = "checksum mismatch"
	// notBuilt is the cause of a package that emerge --keep-going did not build.
	notBuilt = "not built, as it needs a package that failed"
	// slackFailures are the failures that Slack gets, a line each.
	slackFailures = 3
	// lineLimit bounds a line read from the log of a command.
	lineLimit = 1 << 20
	// dieIndent starts each line of what die tells, after its first.
	dieIndent = " *   "
)

var (
	// dieLine starts what die tells of a package that failed, as isolated-functions.sh writes it.
	dieLine = regexp.MustCompile(`^\s*\* ERROR: (\S+?)(?:::\S+)? failed(?: \((\w+) phase\))?:$`)
	// droppedPackage is what emerge tells of a package that it does not build because it needs one that failed. It wraps
	// the text at 75 columns, which cuts a long name after one of its hyphens.
	droppedPackage = regexp.MustCompile(`^ \* emerge --keep-going: ([^\s:]+)`)
	// notMerged is what Portage tells of a package that it built but would not merge, as vartree.py writes it.
	notMerged = regexp.MustCompile(`^\s*\* Package '([^']+)' NOT merged (.*)$`)
	// brokenPhase is what Portage tells of a phase that ended without die, as one that a signal stopped, and failedBuild
	// what emerge tells next of its package: a postinst that fails does not undo the merge. packageTold starts what emerge
	// tells of a package at its end.
	brokenPhase = regexp.MustCompile(
		`^\s*\* (The ebuild phase '(\w+)' has (?:exited unexpectedly|been killed by signal \d+))\.`,
	)
	failedBuild = regexp.MustCompile(`^>>> Failed to (?:emerge|install|execute postinst for) ([^\s,]+)`)
	packageTold = regexp.MustCompile(`^ \* (?:M|Error m)essages for package ([^\s:]+)`)
	// buildLog is where die tells that the build log is.
	buildLogLine = regexp.MustCompile(`The complete build log is located at '(.+)'\.$`)
	// fetchFailed is what emerge tells of a package whose sources it could not download.
	fetchFailed = regexp.MustCompile(`Fetch failed for '([^']+)'`)
	// failedPackage is a package of the list of those that failed, which emerge tells at its end, as
	// " *  (dev-libs/foo-1.2:0/0::gentoo, ebuild scheduled for merge), Log file:".
	failedPackage = regexp.MustCompile(
		`^ \*  \(([^:\s]+)(?::\S*)?::\S+, \w+ scheduled for merge\)( \(postinst failed\))?`,
	)
	// listedLog is the build log of the package listed before.
	listedLog = regexp.MustCompile(`^ \* {3}'(.+)'$`)
	// errorLine is a line of a build that tells an error: of a compiler, a linker, a build system or a tool.
	errorLine = regexp.MustCompile(`(?i)(^|[\s:])(fatal )?error(\[\w+\])?:|undefined reference to|` +
		`No space left on device|Killed signal terminated program|virtual memory exhausted|Cannot allocate memory|` +
		`ACCESS DENIED|CMake Error|^\S+\.py", line \d+|Traceback \(most recent call last\)|Can't locate \S+ in @INC`)
	// warningLine is a warning of a compiler, or a line of the program that it shows: none tells what happened.
	warningLine = regexp.MustCompile(`: warning: |^ *\d* \| `)
	// noiseLine is a line of a build tool that tells that a step failed, after the error itself.
	noiseLine = regexp.MustCompile(`^(g?make(\[\d+\])?: \*{3}|ninja: build stopped|FAILED: )`)
	// packageBegun is what emerge tells of each package that it begins to build, to merge from its binary package, or to
	// download with --fetchonly.
	packageBegun = regexp.MustCompile(`^>>> (?:Emerging(?: binary)?|Fetching) \(\d+ of \d+\) `)
)

// failure is a failure of emerge that the summary tells: a package, or emerge itself when it stopped before any
// build, why, and the lines that tell it. On Debian and Ubuntu, it is one of apt-get or dpkg.
type failure struct {
	// pkg is the package, as category/name-version, or empty for emerge itself.
	pkg string
	// program is the program that failed, apt-get or dpkg, or empty for emerge.
	program string
	phase   string
	cause   string
	// log is the build log of the package.
	log string
	// lines are what die told, and context the lines that the output of emerge had before.
	lines   []string
	context []string
}

// resolverCause is a message of emerge that stops it before it builds anything, and the cause it tells.
type resolverCause struct {
	pattern *regexp.Regexp
	cause   string
}

func resolverCauses() []resolverCause {
	return []resolverCause{
		{regexp.MustCompile(`^!!! Multiple package instances within a single package slot`), "slot conflict"},
		{regexp.MustCompile(`packages which cannot be installed at the same time`), "blocked packages"},
		// With --usepkgonly, emerge names the binary packages.
		{
			regexp.MustCompile(`^!!! All (ebuilds|binary packages) that could satisfy .* have been masked`),
			"masked packages",
		},
		{regexp.MustCompile(`^emerge: there are no ebuilds (built with USE flags )?to satisfy`), "no ebuild"},
		{regexp.MustCompile(`^emerge: there are no binary packages to satisfy`), "no binary package"},
		{regexp.MustCompile(`^!!! The ebuild selected to satisfy .* has unmet requirements`), "unmet REQUIRED_USE"},
		{
			regexp.MustCompile(`^The following (USE|keyword|license|mask) changes are necessary to proceed`),
			"configuration changes needed",
		},
		{regexp.MustCompile(`^ \* Error: circular dependencies`), "circular dependencies"},
	}
}

// resourceCause is a sign, in the output of a build, of a cause that its phase does not tell.
type resourceCause struct {
	cause string
	signs []string
}

// resourceCauses are the signs of the disk filled, the memory exhausted, the sandbox and a signal.
func resourceCauses() []resourceCause {
	return []resourceCause{
		{cause: "out of disk space", signs: []string{
			"No space left on device", "Disk quota exceeded", "You don't have enough free space in",
		}},
		{cause: "out of memory", signs: []string{
			"Killed signal terminated program", "terminated with signal 9 [Killed]", "(signal: 9, SIGKILL",
			"virtual memory exhausted", "Cannot allocate memory", "std::bad_alloc", "out of memory",
		}},
		{cause: "sandbox violation", signs: []string{"ACCESS DENIED", "ACCESS VIOLATION SUMMARY"}},
		// The sandbox tells the signals that end the build, as those of who stops it by hand, and Portage the one that
		// ended the shell of the phase.
		{cause: "stopped by a signal", signs: []string{"sandbox:stop  caught signal", "' has been killed by signal "}},
	}
}

// failureSummary words the failures of the commands of the run that failed, from their logs and, for a command that
// ran on this host, from the build logs of the packages: the lines of the summary, and the line of each failure
// for Slack.
func (j *job) failureSummary() ([]string, []string) {
	found := j.failures()
	if len(found) == 0 {
		return nil, nil
	}

	colors := j.run.colors
	lines := []string{colors.paint(colors.red, "Failures (the logs of the commands tell the rest):")}
	heads := make([]string, 0, len(found))

	for index := range found {
		item := &found[index]
		item.classify()
		head := item.head()
		lines = append(lines, "  "+colors.paint(colors.red, head))

		if len(heads) < slackFailures {
			heads = append(heads, head)
		}

		for _, line := range item.details() {
			lines = append(lines, "    "+line)
		}
	}

	return lines, heads
}

// failures are those that the logs of the commands that failed tell, each package once, with the end of its build
// log when the command ran on this host. A command whose step ended well, as a download that passed when retried,
// tells none, nor does one that ran again: what failed then too is told by the last time.
func (j *job) failures() []failure {
	var found []failure

	for index, command := range j.run.commands {
		if command.status == 0 || command.log == "" || j.stepPassed(command.step) || j.ranAgain(index) {
			continue
		}

		items, err := j.commandFailures(command)
		if err != nil {
			j.run.warn("Unable to read why a command failed: " + err.Error())
		}

		for _, item := range items {
			if !command.remote {
				item.readBuildLog()
			}

			if !slices.ContainsFunc(found, item.same) {
				found = append(found, item)
			}
		}
	}

	// The run stopped the builds that glus queue left out.
	return slices.DeleteFunc(found, func(item failure) bool { return slices.Contains(j.leftOut, item.pkg) })
}

// ranAgain tells whether the command of the run at index failed and ran again until it ended: a signal may have stopped
// the run before.
func (j *job) ranAgain(index int) bool {
	commands := j.run.commands

	return slices.Contains(j.retriedLogs, commands[index].log) && index+1 < len(commands) &&
		commands[index+1].step == commands[index].step
}

// stepPassed tells whether the step of the plan with that index ended well.
func (j *job) stepPassed(step string) bool {
	return slices.ContainsFunc(j.records, func(record stepRecord) bool {
		return strconv.Itoa(record.index) == step && record.status == 0
	})
}

// same tells whether other is the same failure: of the same package, or for emerge itself, of the same cause.
func (f *failure) same(other failure) bool {
	return f.pkg == other.pkg && f.program == other.program && (f.pkg != "" || f.cause == other.cause)
}

// readFailures reads the failures that the log of a command tells, line by line: the log of a build can be large.
func readFailures(command commandRecord) ([]failure, error) {
	parser := failureParser{
		found: nil, stopped: nil, broken: nil, told: "", recent: nil, fetchLines: nil, dropped: nil, cutName: "",
		causes: resolverCauses(), current: -1, listed: -1, inDie: false,
	}
	err := eachLine(command, parser.read)

	return append(parser.found, parser.stopped...), err
}

// eachLine hands read each line of the log of command, as a terminal leaves it, reading line by line, as the log
// of a build can be large.
func eachLine(command commandRecord, read func(string)) error {
	file, err := os.Open(command.log)
	if err != nil {
		return fmt.Errorf("open the log: %w", err)
	}

	reader := bufio.NewReader(file)

	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			read(plainLine(line))
		}

		if readErr != nil {
			err = readErr

			break
		}
	}

	if errors.Is(err, io.EOF) {
		err = nil
	}

	return errors.Join(err, file.Close())
}

// plainLine is a line of output as a terminal leaves it: without its colors, and only what follows its last
// carriage return, as emerge redraws its status line.
func plainLine(line string) string {
	line = strings.TrimRight(line, "\r\n")
	if _, last, found := strings.CutLast(line, "\r"); found {
		line = last
	}

	if len(line) > lineLimit {
		line = line[:lineLimit]
	}

	return cli.Uncolored(line)
}

// failureParser reads the output of emerge line by line.
type failureParser struct {
	// found are the packages that failed, and stopped why emerge itself did.
	found, stopped []failure
	// broken is the failure of a phase that ended without die, until emerge names its package.
	broken *failure
	// told is the package whose messages emerge tells at its end.
	told string
	// recent are the last lines read, which hold the errors of a build that emerge showed.
	recent []string
	// fetchLines are the lines of a download that failed, until emerge names its package.
	fetchLines []string
	// dropped are the packages that emerge does not build because they need one that failed, and cutName the start of the
	// name of one that goes on in the next line.
	dropped []string
	cutName string
	// causes are resolverCauses, compiled once for all the lines of a log.
	causes []resolverCause
	// current is the failure in found whose die message is being read, or -1, and listed the one that the list of
	// failed packages named last.
	current, listed int
	inDie           bool
}

func (p *failureParser) read(line string) {
	if p.inDie {
		text, told := strings.CutPrefix(line, dieIndent)
		if told {
			p.found[p.current].lines = append(p.found[p.current].lines, strings.TrimSpace(text))

			return
		}

		p.inDie = false
	}

	if match := dieLine.FindStringSubmatch(line); match != nil {
		p.die(match[1], match[2])

		return
	}

	if match := buildLogLine.FindStringSubmatch(line); match != nil && p.current >= 0 {
		p.found[p.current].log = match[1]
	}

	// What emerge told before it went on did not stop it, as the changes that --autounmask-continue makes, and what a
	// package that it merged wrote, or a mirror with a bad file of its sources, is not of the next one.
	if packageBegun.MatchString(line) {
		p.stopped, p.recent, p.fetchLines = nil, nil, nil
	}

	p.brokenBuild(line)
	p.drop(line)
	p.failedList(line)
	p.refusedMerge(line)
	p.download(line)
	p.resolver(line)

	p.recent = append(p.recent, line)
	if len(p.recent) > contextLines {
		p.recent = p.recent[1:]
	}
}

// die starts the failure of pkg in phase, with the lines read before as its context. emerge tells the same failure
// again at its end, among the messages of the packages, which may come after its list of the packages that failed.
func (p *failureParser) die(pkg, phase string) {
	index := p.index(pkg)
	if index >= 0 {
		item := &p.found[index]
		p.current, p.inDie = index, len(item.lines) == 0
		item.phase = cmp.Or(phase, item.phase)

		return
	}

	p.found = append(p.found, failure{
		pkg: pkg, program: "", phase: phase, cause: "", log: "", lines: nil, context: slices.Clone(p.recent),
	})
	p.current, p.inDie = len(p.found)-1, true
}

// brokenBuild notes a package whose build ended in the middle of a phase, without die, with the lines read before as
// its context. emerge names the package next, and before the message when it tells it again at its end: only there with
// --jobs, which hides the output of the builds.
func (p *failureParser) brokenBuild(line string) {
	if match := brokenPhase.FindStringSubmatch(line); match != nil {
		p.brokenIn(match[2], match[1])

		return
	}

	if match := packageTold.FindStringSubmatch(line); match != nil {
		// The lines before are messages of other packages.
		p.told, p.recent = match[1], nil

		return
	}

	if !strings.HasPrefix(line, ">>> ") {
		return
	}

	// Another emerge may follow the messages of one.
	p.told = ""

	match := failedBuild.FindStringSubmatch(line)
	if match == nil {
		return
	}

	if p.broken != nil && p.index(match[1]) < 0 {
		p.broken.pkg = match[1]
		p.found = append(p.found, *p.broken)
	}

	// What follows is of another package.
	p.broken, p.recent = nil, nil
}

// brokenIn notes that phase ended without die, as message tells.
func (p *failureParser) brokenIn(phase, message string) {
	broken := failure{
		pkg: p.told, program: "", phase: phase, cause: "", log: "", lines: []string{message}, context: nil,
	}

	switch {
	case p.told == "":
		broken.context = slices.Clone(p.recent)
		p.broken = &broken
	case p.index(p.told) < 0:
		p.found = append(p.found, broken)
	}
}

// index is the position in found of the failure of pkg, or -1.
func (p *failureParser) index(pkg string) int {
	return slices.IndexFunc(p.found, func(item failure) bool { return item.pkg == pkg })
}

// drop notes the packages that emerge does not build because they need one that failed. Its list of those that failed
// has them too.
func (p *failureParser) drop(line string) {
	if match := droppedPackage.FindStringSubmatch(line); match != nil {
		p.cutName = match[1]
	} else if p.cutName != "" {
		rest, _, _ := strings.Cut(strings.TrimPrefix(line, " * "), " ")
		p.cutName += rest
	}

	if p.cutName != "" && !strings.HasSuffix(p.cutName, "-") {
		p.dropped, p.cutName = append(p.dropped, p.cutName), ""
	}
}

// failedList notes the packages of the list of those that failed, which emerge tells at its end: one that failed
// without die, as a merge that collided with the files of another package, is only there.
func (p *failureParser) failedList(line string) {
	if match := listedLog.FindStringSubmatch(line); match != nil && p.listed >= 0 {
		if p.found[p.listed].log == "" {
			p.found[p.listed].log = match[1]
		}

		p.listed = -1

		return
	}

	p.listed = -1

	match := failedPackage.FindStringSubmatch(line)
	if match == nil {
		return
	}

	// Only this list gives the version of a binary package with its BUILD_ID.
	pkg := match[1]

	_, err := atom.ParseCPV(pkg)
	if err != nil {
		pkg = atom.WithoutBuildID(pkg)
	}

	p.listed = p.index(pkg)
	if p.listed >= 0 {
		return
	}

	phase := ""
	if match[2] != "" {
		phase = "postinst"
	}

	cause := ""
	if slices.Contains(p.dropped, pkg) {
		cause = notBuilt
	}

	// The lines before the list are those of other packages.
	p.found = append(p.found, failure{
		pkg: pkg, program: "", phase: phase, cause: cause, log: "", lines: nil, context: nil,
	})
	p.listed = len(p.found) - 1
}

// refusedMerge notes a package that Portage built but would not merge: its files collide with those of another
// package, or the file systems it goes to are read-only.
func (p *failureParser) refusedMerge(line string) {
	match := notMerged.FindStringSubmatch(line)
	if len(match) == 0 || p.index(match[1]) >= 0 {
		return
	}

	cause := "merge refused"

	// Portage wraps its message at 70 characters: the reason may go on the next line, after the list of collisions.
	switch {
	case strings.Contains(match[2], "collisions") || slices.ContainsFunc(p.recent, func(recent string) bool {
		return strings.Contains(recent, "Detected file collision")
	}):
		cause = "file collision"
	case strings.Contains(match[2], "read-only"):
		cause = "read-only file system"
	}

	p.found = append(p.found, failure{
		pkg: match[1], program: "", phase: "", cause: cause, log: "", lines: []string{strings.TrimSpace(line)[2:]},
		context: nil,
	})
}

// download notes a download that failed, which emerge then tells for its package: its checksum, when it differs,
// or else the download.
func (p *failureParser) download(line string) {
	switch {
	case strings.HasPrefix(line, "!!! Couldn't download"), strings.HasPrefix(line, "!!! Fetched file:"),
		strings.HasPrefix(line, "!!! Digest verification failed"), strings.HasPrefix(line, "!!! Reason:"):
		p.fetchLines = append(p.fetchLines, line)
	case fetchFailed.MatchString(line):
		pkg := fetchFailed.FindStringSubmatch(line)[1]

		if p.index(pkg) < 0 {
			cause := "download failed"

			if slices.ContainsFunc(p.fetchLines, func(fetched string) bool {
				return strings.HasSuffix(fetched, "VERIFY FAILED!") || strings.Contains(fetched, "Digest verification")
			}) {
				cause = badChecksum
			}

			p.found = append(p.found, failure{
				pkg: pkg, program: "", phase: fetchPhase, cause: cause, log: "", lines: p.fetchLines, context: nil,
			})
		}

		p.fetchLines = nil
	case failedBuild.MatchString(line):
		p.unverified(failedBuild.FindStringSubmatch(line)[1])
	}
}

// unverified notes pkg, which failed, when its binary package or its ebuild is not the one that the index of the
// packages or the Manifest tells: emerge names no download of it.
func (p *failureParser) unverified(pkg string) {
	first := slices.IndexFunc(p.fetchLines, func(line string) bool {
		return strings.HasPrefix(line, "!!! Digest verification failed")
	})
	if first < 0 {
		return
	}

	if p.index(pkg) < 0 {
		p.found = append(p.found, failure{
			pkg: pkg, program: "", phase: fetchPhase, cause: badChecksum, log: "", lines: p.fetchLines[first:],
			context: nil,
		})
	}

	p.fetchLines = nil
}

// resolver notes a message that stops emerge before it builds anything.
func (p *failureParser) resolver(line string) {
	for _, known := range p.causes {
		if !known.pattern.MatchString(line) {
			continue
		}

		if !slices.ContainsFunc(p.stopped, func(item failure) bool { return item.cause == known.cause }) {
			p.stopped = append(p.stopped, failure{
				pkg: "", program: "", phase: "", cause: known.cause, log: "", lines: []string{line}, context: nil,
			})
		}

		return
	}
}

// readBuildLog takes the end of the build log of the failure, when it is still there, as its context: a build
// whose output emerge did not show left its errors there alone. Portage removes the log with the build directory,
// unless PORTAGE_LOGDIR keeps it.
func (f *failure) readBuildLog() {
	if f.log == "" {
		return
	}

	file, err := os.Open(f.log)
	if err != nil {
		return
	}

	content, start, read := logTail(file)

	err = file.Close()
	if !read || err != nil {
		return
	}

	var lines []string
	for line := range strings.Lines(string(content)) {
		lines = append(lines, plainLine(line))
	}

	// The first line may start in the middle.
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}

	f.context = lines
}

// logTail is the end of the build log file, where it starts, and whether it could be read.
func logTail(file *os.File) ([]byte, int64, bool) {
	// FEATURES=compress-build-logs.
	if strings.HasSuffix(file.Name(), ".gz") {
		return unzippedTail(file)
	}

	info, err := file.Stat()
	if err != nil {
		return nil, 0, false
	}

	start := max(info.Size()-buildLogTail, 0)

	content, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))

	return content, start, err == nil
}

// unzippedTail is logTail of a compressed log, of which it reads what it can: a build that was killed may have left it
// without its end.
func unzippedTail(file io.Reader) ([]byte, int64, bool) {
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, 0, false
	}

	var (
		content []byte
		start   int64
	)

	chunk := make([]byte, buildLogTail)

	for err == nil {
		var size int

		size, err = io.ReadFull(reader, chunk)
		content = append(content, chunk[:size]...)

		if over := len(content) - buildLogTail; over > 0 {
			content, start = slices.Delete(content, 0, over), start+int64(over)
		}
	}

	return content, start, len(content) > 0
}

// classify sets the cause of the failure, unless the output of emerge told it: the disk, the memory, the sandbox
// or a collision of files when its output shows their signs, or else its phase.
func (f *failure) classify() {
	if f.cause != "" {
		return
	}

	f.cause = causeOfSigns(slices.Concat(f.lines, f.context))
	if f.cause != "" {
		return
	}

	switch f.phase {
	case "compile", "configure", "install":
		f.cause = f.phase + " error"
	case "test":
		f.cause = "test failure"
	case "unpack", "prepare":
		f.cause = "unpack or patch error"
	case "setup", "pretend":
		f.cause = "requirements of the package"
	case "":
		f.cause = "build error"
	default:
		f.cause = f.phase + " error"
	}
}

// causeOfSigns is the cause that the signs in lines tell of the disk, the memory or the sandbox, or empty.
func causeOfSigns(lines []string) string {
	text := strings.Join(slices.DeleteFunc(slices.Clone(lines), warningLine.MatchString), "\n")

	for _, resource := range resourceCauses() {
		for _, sign := range resource.signs {
			if strings.Contains(text, sign) {
				return resource.cause
			}
		}
	}

	return ""
}

// head is the line that names the failure.
func (f *failure) head() string {
	name := cmp.Or(f.pkg, f.program, emergeProgram)

	head := name + ": " + f.cause
	if f.phase != "" && !strings.HasPrefix(f.cause, f.phase) && f.phase != fetchPhase {
		head += " (" + f.phase + " phase)"
	}

	return head
}

// details are the lines under the head of the failure: what die told, the first errors of the build, and the
// build log.
func (f *failure) details() []string {
	lines := slices.Clone(f.lines)
	lines = append(lines, buildErrors(f.context)...)

	if len(lines) > failureLines {
		lines = lines[:failureLines]
	}

	for index, line := range lines {
		if len(line) > lineWidth {
			// The cut goes before a character, not within it, as gcc quotes names as ‘name’ in a UTF-8 locale.
			end := lineWidth
			for end > 0 && !utf8.RuneStart(line[end]) {
				end--
			}

			lines[index] = line[:end] + "…"
		}
	}

	if f.log != "" {
		lines = append(lines, "Build log: "+f.log)
	}

	return lines
}

// buildErrors are the first lines of context that tell errors, each once; those of the build tools, which follow
// them, only when there are no others. The lines of Portage itself, which start with "* ", are not the build's.
func buildErrors(context []string) []string {
	var found, noise []string

	for _, line := range context {
		trimmed := strings.TrimSpace(line)

		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "* ") || slices.Contains(found, trimmed):
		case noiseLine.MatchString(trimmed):
			noise = append(noise, trimmed)
		case errorLine.MatchString(trimmed) && len(found) < errorLines:
			found = append(found, trimmed)
		}
	}

	if len(found) == 0 && len(noise) > 0 {
		return noise[len(noise)-1:]
	}

	return found
}
