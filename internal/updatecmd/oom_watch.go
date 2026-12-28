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
	// ofBuild tells that the builds took the memory, as far as the kernel tells, and builder that the process was one of
	// theirs, for whose end a package failed.
	ofBuild, builder bool
}

// oomWatch notes the processes that the OOM killer kills while emerge builds, and the packages that it builds then.
// The kernel counts those of the whole system: one that runs anything else kills processes that no build started.
type oomWatch struct {
	job *job
	// kernel is what the kernel tells, or nil when it cannot be read, and build what emerge tells.
	kernel     *tail
	build      *buildOutput
	quit, done chan struct{}
	// own is the cgroup of the run.
	own   string
	kills []oomKill
	// during are the packages that emerge was building when the count of the kernel rose.
	during []string
	files  []io.Closer
	// next is what the kernel told of the process that it is about to kill.
	next oomKill
	// builder is the UID of the account of the builds.
	builder int64
	// before and last are the counts of the kernel when the watch began and when it last looked.
	before, last int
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
	watch.build, watch.own, watch.builder = j.run.nextBuild(), j.ownCgroup(), portageUID
	name, _ := j.portageVar("PORTAGE_USERNAME", io.Discard)

	for _, user := range j.accounts() {
		if user.name == cmp.Or(name, "portage") {
			watch.builder = int64(user.uid)
		}
	}

	watch.openKernel(filepath.Join(j.sys.root, "dev", "kmsg"))

	go repeat(oomInterval, watch.quit, watch.done, watch.look)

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

// stop ends the watch, and returns the processes killed since it began.
func (w *oomWatch) stop() []oomKill {
	close(w.quit)
	<-w.done

	for _, file := range append(w.files, w.build) {
		err := file.Close()
		if err != nil {
			w.job.run.warn("Unable to close a log: " + err.Error())
		}
	}

	// What the kernel log does not tell, or cannot be read, may well be of the build.
	for range w.last - w.before - len(w.kills) {
		var unknown oomKill

		unknown.uid, unknown.ofBuild, unknown.builder, unknown.packages = -1, true, true, w.during
		w.kills = append(w.kills, unknown)
	}

	for index := range w.kills {
		kill := &w.kills[index]

		// Of the packages that emerge was building, the memory lacked for those that failed, but not for those that glus
		// queue stopped.
		failed := slices.DeleteFunc(slices.Clone(kill.packages), func(name string) bool {
			return !slices.Contains(w.build.told.failed, name) || slices.Contains(w.job.leftOut, name)
		})
		if kill.builder && len(failed) > 0 {
			kill.packages = failed
		}
	}

	return w.kills
}

// look reads what the kernel and emerge told since the last time.
func (w *oomWatch) look() {
	packages := w.build.follow()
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
		kill.builder = true
	case superuser:
		// Root installs what the builds make, and builds it without userpriv. FEATURES=cgroup has a cgroup for each. A run
		// in the root cgroup shares it with nothing of a container or a service, which have theirs below it.
		kill.builder = kill.cgroup == w.own || w.own != "/" && fsroot.Within(kill.cgroup, w.own) ||
			strings.Contains(kill.cgroup, "/portage/emerge-")
	}

	// The kernel kills the largest process, which may be a service that was there before the builds took the rest.
	kill.ofBuild = kill.builder || kill.system && kill.held > kill.size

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

// ownCgroup is the cgroup of this run, which its commands share, that accounts for the memory, or "/" when the
// kernel does not tell it.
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
