package updatecmd

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
)

const (
	// executable is X_OK of access(2).
	executable = 1
	// writable is W_OK of access(2).
	writable = 2
	// Slack gets as long as curl had in glus.sh.
	slackConnect = 10 * time.Second
	slackTotal   = 20 * time.Second
)

var errNotFound = errors.New("command not found")

// system names the programs and files that a run uses by absolute path, as glus.sh did; tests point them at
// fakes. Other programs are looked up in the PATH of the run.
type system struct {
	client *http.Client
	// freeSpace tells the free space of the filesystem of a path, in bytes.
	freeSpace func(path string) (float64, error)
	// owner tells the user and group IDs that own a file: tests, which cannot give files to other users, fake them.
	owner func(info fs.FileInfo) (uid, gid uint32)
	// capability reads the file capabilities of a file, or none: tests, which cannot set them, fake them.
	capability     func(path string) ([]byte, error)
	pythonExec     string
	etcUpdate      string
	binutilsConfig string
	gccConfig      string
	envUpdate      string
	// sendmail is the MTA's, which takes the email of the summary.
	sendmail    string
	profile     string
	cryptHeader string
	systemd     string
	lockDir     string
	// glus is this program, which the run calls for glus webapps.
	glus string
	// root is the system whose installed packages --rebuild reads, with the configuration and repositories that
	// tell what emerge can install.
	root string
	// sshd is the SSH server, which tells glus audit its effective configuration.
	sshd string
	// mountInfo is the mount table, whose virtual and network file systems glus audit does not walk.
	mountInfo string
	// aptGet and dpkg are the programs of apt and dpkg that the runs call on Debian and Ubuntu, and aptConfig the one
	// that tells glus doctor the configuration of apt.
	aptGet    string
	dpkg      string
	aptConfig string
	// release is the distribution of the system, which tells where glus.yml is and how to maintain the system.
	release distro.Release
}

// procFS is the file system through which the kernel tells itself and its processes, which it mounts on procDir,
// and sysFS the one through which it tells its devices and drivers, on sysDir.
const (
	procFS  = "proc"
	procDir = "/" + procFS
	sysFS   = "sysfs"
	sysDir  = "/sys"
)

// proc is the path of names within the /proc of root.
func (s *system) proc(names ...string) string {
	return filepath.Join(append([]string{s.root, procFS}, names...)...)
}

func defaultSystem() *system {
	dialer := new(net.Dialer)
	dialer.Timeout = slackConnect

	// curl, which glus.sh posted with, also took the proxy from the environment.
	transport := new(http.Transport)
	transport.Proxy, transport.DialContext = http.ProxyFromEnvironment, dialer.DialContext

	client := new(http.Client)
	client.Transport, client.Timeout = transport, slackTotal
	// A redirect could repeat the message somewhere else: glus.sh's curl did not follow them either.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &system{
		client:         client,
		pythonExec:     "/usr/lib/python-exec",
		etcUpdate:      "/usr/sbin/etc-update",
		binutilsConfig: "/usr/bin/binutils-config",
		gccConfig:      "/usr/bin/gcc-config",
		envUpdate:      "/usr/sbin/env-update",
		sendmail:       "/usr/sbin/sendmail",
		profile:        "/etc/profile",
		cryptHeader:    "/usr/include/crypt.h",
		systemd:        "/run/systemd/system",
		lockDir:        "/run/lock",
		glus:           thisProgram(),
		root:           "/",
		release:        detectRelease("/"),
		aptGet:         "/usr/bin/apt-get",
		dpkg:           "/usr/bin/dpkg",
		aptConfig:      "/usr/bin/apt-config",
		sshd:           "/usr/sbin/sshd",
		mountInfo:      lostfiles.DefaultMountInfo,
		owner:          fileOwner,
		capability:     fileCapability,
		freeSpace:      freeSpace,
	}
}

// detectRelease is the distribution of the tree at dir. A tree that cannot be read is taken for Gentoo's, as one
// that tells nothing is.
func detectRelease(dir string) distro.Release {
	root, err := fsroot.New(dir)
	if err != nil {
		return distro.Parse("")
	}

	return distro.Detect(root)
}

// confDir is the directory of glus.yml: that of the settings of glus on the distribution of the system, with ETCDIR,
// even empty when it is set, in place of /etc.
func (s *system) confDir(vars map[string]string) string {
	return filepath.Join(etcDir(vars), strings.TrimPrefix(s.release.ConfigDir(), "/etc"))
}

// fileOwner tells the user and group IDs that own the file of info, or those of root when the file system does not
// tell them.
func fileOwner(info fs.FileInfo) (uint32, uint32) {
	stat, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, 0
	}

	return stat.Uid, stat.Gid
}

// thisProgram is the path of the running glus, or its name for the PATH when the system cannot tell it.
func thisProgram() string {
	program, err := os.Executable()
	if err != nil {
		return "glus"
	}

	return program
}

// lookPath finds a program as the shell does with search as PATH. A name with a slash is taken as it is.
func lookPath(name, search string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}

	for _, dir := range filepath.SplitList(search) {
		candidate := filepath.Join(cmp.Or(dir, "."), name)

		if isRegular(candidate) && accessible(candidate, executable) {
			return candidate, nil
		}
	}

	return "", errNotFound
}

// searchPath is the PATH of env.
func searchPath(env []string) string {
	for _, entry := range env {
		if key, value, _ := strings.Cut(entry, "="); key == "PATH" {
			return value
		}
	}

	return ""
}

// setenv sets name in env, in place of an earlier value.
func setenv(env []string, name, value string) []string {
	return append(unsetenv(env, name), name+"="+value)
}

func unsetenv(env []string, name string) []string {
	kept := make([]string, 0, len(env))

	for _, entry := range env {
		if key, _, _ := strings.Cut(entry, "="); key != name {
			kept = append(kept, entry)
		}
	}

	return kept
}

// variables are the variables of env by name.
func variables(env []string) map[string]string {
	values := make(map[string]string, len(env))

	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}

	return values
}

// accessible tells whether access(2) grants mode on name, as the shell's -x and -w tests do.
// lineNumber is the number that follows prefix on the first line of text that starts with it and holds one, as
// "PPid:" does in /proc/PID/status: the blanks around the line and the number do not count.
func lineNumber(text, prefix string) (int, bool) {
	for line := range strings.Lines(text) {
		value, found := strings.CutPrefix(strings.TrimSpace(line), prefix)
		if !found {
			continue
		}

		number, err := strconv.Atoi(strings.TrimSpace(value))
		if err == nil {
			return number, true
		}
	}

	return 0, false
}

func accessible(name string, mode uint32) bool {
	return syscall.Access(name, mode) == nil
}

// isTerminal tells whether writer is a terminal, as the shell's -t test does.
func isTerminal(writer io.Writer) bool {
	file, isFile := writer.(*os.File)
	if !isFile {
		return false
	}

	return term.IsTerminal(int(file.Fd()))
}
