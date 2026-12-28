package updatecmd

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	// buildStarted and buildEnded are what emerge tells of each package that it builds.
	buildStarted = regexp.MustCompile(`^>>> Emerging \(\d+ of \d+\) ([^\s:]+)`)
	buildEnded   = regexp.MustCompile(`^>>> (?:Completed \(\d+ of \d+\)|(Failed)(?: to \w+)?) ([^\s:,]+)`)
)

// tail reads the lines that a file gets, also after its end was read once.
type tail struct {
	reader  *bufio.Reader
	partial string
}

// lines hands read each whole line since the last call.
func (t *tail) lines(read func(string)) {
	for {
		text, err := t.reader.ReadString('\n')
		t.partial += text

		if err != nil {
			return
		}

		line := t.partial
		t.partial = ""

		read(line)
	}
}

// buildProgress is what the output of an emerge tells so far of the packages that it builds.
type buildProgress struct {
	// building are the packages that emerge builds now, completed those that it merged, and failed those that failed.
	building, completed, failed []string
}

// read reads a line of the output, and returns the package whose build it tells that began, or nothing.
func (p *buildProgress) read(line string) string {
	if !strings.Contains(line, ">>> ") {
		return ""
	}

	line = plainLine(line)

	if match := buildStarted.FindStringSubmatch(line); match != nil {
		p.building = append(p.building, match[1])

		return match[1]
	}

	if match := buildEnded.FindStringSubmatch(line); match != nil {
		p.building = slices.DeleteFunc(p.building, func(name string) bool { return name == match[2] })

		if match[1] == "" {
			p.completed = append(p.completed, match[2])
		} else {
			// Portage tells first that a merge that fails completed.
			p.completed = slices.DeleteFunc(p.completed, func(name string) bool { return name == match[2] })
			p.failed = append(p.failed, match[2])
		}
	}

	return ""
}

// buildOutput follows what an emerge of the run tells of the packages that it builds, while it runs.
type buildOutput struct {
	run *runner
	// output is the log of the command, or nil before it starts and when it cannot be read.
	output *tail
	file   *os.File
	// log is the log of the command that ran before the build, and once emerge started, its own.
	log  string
	told buildProgress
}

// nextBuild follows the next command of the run.
func (r *runner) nextBuild() *buildOutput {
	build := new(buildOutput)
	build.run, build.log = r, r.currentLog()

	return build
}

// Close closes the log of the build.
func (b *buildOutput) Close() error {
	if b.file == nil {
		return nil
	}

	err := b.file.Close()
	if err != nil {
		return fmt.Errorf("close the log of the build: %w", err)
	}

	return nil
}

// follow reads on in the output of emerge, and returns the packages that it was building at any moment since the
// last time.
func (b *buildOutput) follow() []string {
	if b.output == nil {
		previous := b.log

		b.log = b.run.currentLog()
		if b.log == previous {
			return nil
		}

		file, err := os.Open(b.log)
		if err != nil {
			return nil
		}

		b.file, b.output = file, &tail{reader: bufio.NewReader(file), partial: ""}
	}

	packages := slices.Clone(b.told.building)

	b.output.lines(func(line string) {
		if began := b.told.read(line); began != "" {
			packages = append(packages, began)
		}
	})

	return packages
}

// repeat calls look at each interval, and a last time when quit closes; then it closes done.
func repeat(interval time.Duration, quit <-chan struct{}, done chan<- struct{}, look func()) {
	defer close(done)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-quit:
			look()

			return
		case <-ticker.C:
			look()
		}
	}
}
