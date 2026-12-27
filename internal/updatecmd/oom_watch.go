package updatecmd

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/fsroot"
)

const (
	// oomInterval is how often a build is looked at: the packages told for a kill are those of this time around it.
	oomInterval = 2 * time.Second
	// kernelRecord holds the longest record of /dev/kmsg, which is read whole or not at all.
	kernelRecord = 8 << 10
	// kernelPriorities are the priorities of the records of the kernel: those of the programs, which root may write
	// too, start after them.
	kernelPriorities = 8
	// kibibyte is the unit of the memory of a process that was killed.
	kibibyte = 1 << 10
	// portageUID is the UID that Gentoo gives the account of the builds.
	portageUID = 250
)

var (
	// killedProcess is what the kernel tells of a process that it killed. Before Linux 5.4 it tells no UID, or tells it
	// before the name.
	killedProcess = regexp.MustCompile(`Killed process \d+(?:, UID (\d+),)? \((.*)\),? total-vm:\d+kB, ` +
		`anon-rss:(\d+)kB(?:, file-rss:(\d+)kB)?(?:, shmem-rss:(\d+)kB)?(?:, UID:(\d+))?`)
	// killedTask tells before it the cgroup of the process.
	killedTask = regexp.MustCompile(`^oom-kill:.*,task_memcg=(.*),task=`)
	// taskRow is a process of the table that comes first: its UID, and its memory in pages.
	taskRow = regexp.MustCompile(`^\[ *\d+\] +(\d+) +\d+ +\d+ +(\d+) `)
	// buildStarted and buildEnded are what emerge tells of each package that it builds.
	buildStarted = regexp.MustCompile(`^>>> Emerging \(\d+ of \d+\) ([^\s:]+)`)
	buildEnded   = regexp.MustCompile(`^>>> (?:Completed \(\d+ of \d+\)|(Failed)(?: to \w+)?) ([^\s:,]+)`)
)

// oomKill is a process that the OOM killer killed during a build.
type oomKill struct {
	name, cgroup string
	// packages are those that emerge was building.
	packages []string
	// size is the memory of the process, held that of all the processes of the account of the builds, and largest that
	// of the largest of these, in bytes: zero when the kernel does not tell them.
	size, held, largest int64
	// uid is -1 when the kernel log does not tell the process.
	uid int64
	// system tells that the whole system ran out of memory, and not a cgroup with a limit of its own.
	system bool
	// ofBuild tells that the builds took the memory, as far as the kernel tells.
	ofBuild bool
}

// oomWatch notes the processes that the OOM killer kills while emerge builds, and the packages that it builds then.
// The kernel counts those of the whole system: one that runs anything else kills processes that no build started.
type oomWatch struct {
	job *job
	// kernel and output are what the kernel and emerge tell, or nil when they cannot be read.
	kernel, output *tail
	quit, done     chan struct{}
	// log is the log of the command that ran before the build, and once emerge started, its own.
	log string
	// own is the cgroup of the run.
	own   string
	kills []oomKill
	// building are the packages that emerge builds now, failed those that failed, and during those that it was
	// building when the count of the kernel rose.
	building, failed, during []string
	files                    []io.Closer
	// next is what the kernel told of the process that it is about to kill.
	next oomKill
	// builder is the UID of the account of the builds.
	builder int64
	// before and last are the counts of the kernel when the watch began and when it last looked.
	before, last int
}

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

// kernelLog reads /dev/kmsg, each read a record, and ends where a read would wait for the next one.
type kernelLog int

func (k kernelLog) Read(buffer []byte) (int, error) {
	for {
		size, err := syscall.Read(int(k), buffer)

		switch {
		case errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.EINTR):
			// EPIPE tells that newer records took the place of some that were not read.
		case err != nil || size == 0:
			return 0, io.EOF
		default:
			return size, nil
		}
	}
}

func (k kernelLog) Close() error {
	err := syscall.Close(int(k))
	if err != nil {
		return fmt.Errorf("close the kernel log: %w", err)
	}

	return nil
}

// watchOOM watches the next command of the run until stop, or returns nil when the kernel does not count its kills.
func (j *job) watchOOM() *oomWatch {
	before := j.oomKills()
	if before < 0 {
		return nil
	}

	watch := new(oomWatch)
	watch.job, watch.before, watch.last = j, before, before
	watch.quit, watch.done = make(chan struct{}), make(chan struct{})
	watch.log, watch.own, watch.builder = j.run.currentLog(), j.ownCgroup(), portageUID
	name, _ := j.portageVar("PORTAGE_USERNAME", io.Discard)

	for _, user := range j.accounts() {
		if user.name == cmp.Or(name, "portage") {
			watch.builder = int64(user.uid)
		}
	}

	watch.openKernel(filepath.Join(j.sys.root, "dev", "kmsg"))

	go watch.run()

	return watch
}

// openKernel opens the log of the kernel after its last record. Without it, the kills are only counted.
func (w *oomWatch) openKernel(name string) {
	descriptor, err := syscall.Open(name, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}

	log := kernelLog(descriptor)
	w.files = append(w.files, log)

	_, err = syscall.Seek(descriptor, 0, io.SeekEnd)
	if err == nil {
		w.kernel = &tail{reader: bufio.NewReaderSize(log, kernelRecord), partial: ""}
	}
}

func (w *oomWatch) run() {
	defer close(w.done)

	ticker := time.NewTicker(oomInterval)
	defer ticker.Stop()

	for {
		select {
		case <-w.quit:
			w.look()

			return
		case <-ticker.C:
			w.look()
		}
	}
}

// stop ends the watch, and returns the processes killed since it began.
func (w *oomWatch) stop() []oomKill {
	close(w.quit)
	<-w.done

	for _, file := range w.files {
		err := file.Close()
		if err != nil {
			w.job.run.warn("Unable to close a log: " + err.Error())
		}
	}

	// What the kernel log does not tell, or cannot be read, may well be of the build.
	for range w.last - w.before - len(w.kills) {
		var unknown oomKill

		unknown.uid, unknown.ofBuild, unknown.packages = -1, true, w.during
		w.kills = append(w.kills, unknown)
	}

	for index := range w.kills {
		kill := &w.kills[index]

		// Of the packages that emerge was building, the memory lacked for those that failed.
		failed := slices.DeleteFunc(slices.Clone(kill.packages), func(name string) bool {
			return !slices.Contains(w.failed, name)
		})
		if kill.ofBuild && len(failed) > 0 {
			kill.packages = failed
		}
	}

	return w.kills
}

// look reads what the kernel and emerge told since the last time.
func (w *oomWatch) look() {
	packages := w.followBuild()
	known := len(w.kills)

	if w.kernel != nil {
		w.kernel.lines(w.record)
	}

	for index := known; index < len(w.kills); index++ {
		w.kills[index].packages = packages
	}

	count := w.job.oomKills()
	if count > w.last {
		w.last, w.during = count, appendNew(w.during, packages)
	}
}

// followBuild reads on in the output of emerge, and returns the packages that it was building at any moment since the
// last time.
func (w *oomWatch) followBuild() []string {
	if w.output == nil {
		previous := w.log

		w.log = w.job.run.currentLog()
		if w.log == previous {
			return nil
		}

		file, err := os.Open(w.log)
		if err != nil {
			return nil
		}

		w.files = append(w.files, file)
		w.output = &tail{reader: bufio.NewReader(file), partial: ""}
	}

	packages := slices.Clone(w.building)

	w.output.lines(func(line string) {
		if !strings.Contains(line, ">>> ") {
			return
		}

		line = plainLine(line)

		if match := buildStarted.FindStringSubmatch(line); match != nil {
			w.building, packages = append(w.building, match[1]), append(packages, match[1])
		}

		if match := buildEnded.FindStringSubmatch(line); match != nil {
			w.building = slices.DeleteFunc(w.building, func(name string) bool { return name == match[2] })

			if match[1] != "" {
				w.failed = append(w.failed, match[2])
			}
		}
	})

	return packages
}

// record reads a line of /dev/kmsg, as "3,1739,264157703986,-;Out of memory: Killed process 42 (cc1plus) …".
func (w *oomWatch) record(line string) {
	header, message, found := strings.Cut(line, ";")
	priority, _, _ := strings.Cut(header, ",")

	number, err := strconv.Atoi(priority)
	if !found || err != nil || number >= kernelPriorities {
		return
	}

	if strings.Contains(message, " invoked oom-killer: ") {
		var next oomKill

		w.next = next

		return
	}

	if match := taskRow.FindStringSubmatch(message); match != nil {
		if match[1] == strconv.FormatInt(w.builder, 10) {
			memory := decimal(match[2]) * int64(os.Getpagesize())
			w.next.held += memory
			w.next.largest = max(w.next.largest, memory)
		}

		return
	}

	if match := killedTask.FindStringSubmatch(message); match != nil {
		w.next.cgroup, w.next.system = match[1], strings.Contains(message, ",global_oom,")

		return
	}

	if match := killedProcess.FindStringSubmatch(message); match != nil {
		w.killed(match)
	}
}

// killed notes the process that match, of killedProcess, tells.
func (w *oomWatch) killed(match []string) {
	kill := w.next
	kill.name, kill.uid = match[2], -1
	kill.size = (decimal(match[3]) + decimal(match[4]) + decimal(match[5])) * kibibyte

	for _, uid := range []string{match[1], match[6]} {
		if uid != "" {
			kill.uid = decimal(uid)
		}
	}

	switch kill.uid {
	case -1, w.builder:
		kill.ofBuild = true
	case superuser:
		// Root installs what the builds make, and builds it without userpriv. FEATURES=cgroup has a cgroup for each.
		kill.ofBuild = fsroot.Within(kill.cgroup, w.own) || strings.Contains(kill.cgroup, "/portage/emerge-")
	}

	// The kernel kills the largest process, which may be a service that was there before the builds took the rest.
	kill.ofBuild = kill.ofBuild || kill.system && kill.held > kill.size

	w.kills = append(w.kills, kill)
}

// decimal is the number that text, digits of a pattern, tells, or zero when it is empty.
func decimal(text string) int64 {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}

	return number
}

// ownCgroup is the cgroup of this run, which its commands share, that accounts for the memory, or "/", which has
// every other within, when the kernel does not tell it.
func (j *job) ownCgroup() string {
	content, err := os.ReadFile(j.sys.proc("self", "cgroup"))
	if err != nil {
		return "/"
	}

	own := "/"

	for line := range strings.Lines(string(content)) {
		_, controllers, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ":")
		names, name, found := strings.Cut(controllers, ":")

		// "0::/path" is that of cgroup v2; with v1, "9:memory:/path" is the one that counts.
		if found && (names == "" && own == "/" || slices.Contains(strings.Split(names, ","), "memory")) {
			own = name
		}
	}

	return own
}

// accounts are those of the system, or none when they cannot be read.
func (j *job) accounts() []account {
	content, err := os.ReadFile(filepath.Join(j.sys.root, passwdFile))
	if err != nil {
		return nil
	}

	return parsePasswd(string(content), func(int, string) {})
}
