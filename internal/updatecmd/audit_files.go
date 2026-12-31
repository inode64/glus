package updatecmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

// layoutDir is a base directory of the system: it may be a link to a directory, as /bin is to /usr/bin on a merged
// /usr. A directory that everyone shares, such as /tmp, has exactly mode 1777. The group writer, if any, may write
// it.
type layoutDir struct {
	path      string
	writer    string
	forbidden fs.FileMode
	required  bool
	shared    bool
}

// sensitivePath is a path, or a pattern of the names of a directory, whose files decide who logs in and what root
// runs. byName lets a file belong to the account of its name, as a crontab of /var/spool/cron/crontabs does.
type sensitivePath struct {
	pattern string
	groups  []string
	rule    fs.FileMode
	byName  bool
}

func layoutDirs() []layoutDir {
	return slices.Concat(
		[]layoutDir{
			{path: "/tmp", writer: "", forbidden: 0, required: true, shared: true},
			{path: "/var/tmp", writer: "", forbidden: 0, required: true, shared: true},
			{path: "/dev/shm", writer: "", forbidden: 0, required: false, shared: true},
			{path: "/root", writer: "", forbidden: privateBits, required: true, shared: false},
			// The rsyslog of Ubuntu, which does not run as root, creates its logs there.
			{path: "/var/log", writer: "syslog", forbidden: writeBits, required: false, shared: false},
		},
		closedDirs(true, "/", "/etc", "/usr", "/usr/bin", "/var", "/dev"),
		closedDirs(false, "/bin", "/sbin", "/lib", "/lib64", "/boot", "/home", "/opt", "/run", procDir, sysDir,
			"/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/libexec", "/usr/local", "/usr/local/bin", "/usr/local/sbin",
			"/usr/share", "/var/lib", "/var/cache", "/var/db", "/var/spool", "/var/empty"),
	)
}

// closedDirs are base directories that only root writes.
func closedDirs(required bool, names ...string) []layoutDir {
	dirs := make([]layoutDir, 0, len(names))
	for _, name := range names {
		dirs = append(dirs, layoutDir{path: name, writer: "", forbidden: writeBits, required: required, shared: false})
	}

	return dirs
}

// sensitivePaths are the files that hold the accounts, decide who logs in and as whom, and what root runs: anyone
// who can write one is root. Those that hold passwords and keys are private as well.
func sensitivePaths() []sensitivePath {
	return slices.Concat(
		[]sensitivePath{
			{pattern: "/etc/ssh/ssh_host_*_key", groups: nil, rule: keyBits, byName: false},
			{pattern: "/var/spool/cron/crontabs", groups: nil, rule: othersBits, byName: false},
			{
				pattern: "/var/spool/cron/crontabs/*",
				groups:  nil,
				rule:    keyBits &^ (readBit << groupShift),
				byName:  true,
			},
			{pattern: "/etc/security/opasswd", groups: nil, rule: keyBits, byName: false},
		},
		sensitiveGroup([]string{"root", "shadow"}, privateBits, shadowFile, gshadowFile, shadowFile+"-",
			gshadowFile+"-"),
		sensitiveGroup(nil, privateBits, "/root", "/etc/sudoers", "/etc/sudoers.d/*", "/etc/doas.conf"),
		// Debian's sudo installs it with mode 0755: its names are no secret, and its files are private themselves.
		sensitiveGroup(nil, writeBits, "/etc/sudoers.d"),
		sensitiveGroup(nil, writeBits, rootFiles()...),
	)
}

// rootFiles are the files that hold the accounts, decide who logs in and what root runs, and that only root
// writes.
func rootFiles() []string {
	return []string{
		passwdFile, groupFile, passwdFile + "-", groupFile + "-", "/etc/shells", "/etc/login.defs",
		"/etc/securetty", "/etc/pam.d", "/etc/pam.d/*", "/etc/security", "/etc/security/*",
		"/etc/nsswitch.conf", "/etc/ssh", "/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d",
		"/etc/ssh/sshd_config.d/*", "/etc/ssh/ssh_host_*_key.pub", "/etc/crontab", "/etc/cron.d",
		"/etc/cron.d/*", "/etc/cron.hourly", "/etc/cron.hourly/*", "/etc/cron.daily", "/etc/cron.daily/*",
		"/etc/cron.weekly", "/etc/cron.weekly/*", "/etc/cron.monthly", "/etc/cron.monthly/*", "/etc/init.d",
		"/etc/init.d/*", "/etc/conf.d", "/etc/conf.d/*", "/etc/local.d", "/etc/local.d/*", "/etc/profile",
		"/etc/profile.d", "/etc/profile.d/*", "/etc/bash/bashrc", "/etc/environment", "/etc/ld.so.conf",
		"/etc/ld.so.conf.d", "/etc/ld.so.conf.d/*", "/etc/ld.so.preload", "/etc/fstab",
		"/etc/portage/make.conf", "/etc/portage/bashrc",
		// Debian's: where apt takes its packages from and the keys it trusts them with, and what it runs.
		"/etc/bash.bashrc", "/etc/apt/sources.list", "/etc/apt/sources.list.d", "/etc/apt/sources.list.d/*",
		"/etc/apt/trusted.gpg", "/etc/apt/trusted.gpg.d", "/etc/apt/trusted.gpg.d/*", "/etc/apt/keyrings",
		"/etc/apt/keyrings/*", "/etc/apt/apt.conf.d", "/etc/apt/apt.conf.d/*", "/etc/apt/preferences.d",
		"/etc/apt/preferences.d/*",
	}
}

// sensitiveGroup are the paths of patterns, in one of groups when there are any, without the permissions of rule.
func sensitiveGroup(groups []string, rule fs.FileMode, patterns ...string) []sensitivePath {
	paths := make([]sensitivePath, 0, len(patterns))
	for _, pattern := range patterns {
		paths = append(paths, sensitivePath{pattern: pattern, groups: groups, rule: rule, byName: false})
	}

	return paths
}

// defaultOverflowUID is the Linux kernel's default UID for unmapped owners in a user namespace (nobody).
const defaultOverflowUID uint32 = 65534

const uidMapFields = 3

// baseLayout tells the base directories of the system that are missing, that root does not own, that others can
// write, or that everyone shares without the sticky bit.
func (a *audit) baseLayout() finding {
	var problems []string

	overflow, inUserNS := a.userNamespaceOverflow()
	unread := 0

	for _, dir := range layoutDirs() {
		problem, err := a.layoutProblem(dir, overflow, inUserNS)
		if err != nil {
			unread++

			continue
		}

		if problem != "" {
			problems = append(problems, problem)
		}
	}

	result := tally("base-layout", "the base directories have their owners and modes", "directory", "directories", "",
		problems)
	if unread > 0 {
		return incomplete(result, cli.Plural(unread, "directory", "directories")+" could not be read")
	}

	return result
}

// userNamespaceOverflow reports whether the system runs in an unprivileged user namespace (UID 0 mapped to a non-zero
// host UID) and returns the kernel's overflow UID, which owns host-mounted /proc and /sys there.
func (a *audit) userNamespaceOverflow() (uint32, bool) {
	content, err := a.root.ReadFileLimit(procDir+"/self/uid_map", settingLimit)
	if err != nil {
		return 0, false
	}

	mapped := false

	for line := range strings.Lines(string(content)) {
		parts := strings.Fields(line)
		if len(parts) != uidMapFields {
			continue
		}

		inside, errIn := strconv.ParseUint(parts[0], 10, 32)
		outside, errOut := strconv.ParseUint(parts[1], 10, 32)
		length, errLen := strconv.ParseUint(parts[2], 10, 32)

		if errIn == nil && errOut == nil && errLen == nil && inside == 0 && length > 0 && outside != 0 {
			mapped = true

			break
		}
	}

	if !mapped {
		return 0, false
	}

	overflow := defaultOverflowUID

	raw, readErr := a.root.ReadFileLimit(procDir+"/sys/kernel/overflowuid", settingLimit)
	if readErr == nil {
		parsed, parseErr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
		if parseErr == nil {
			overflow = uint32(parsed)
		}
	}

	return overflow, true
}

// layoutProblem tells what is wrong with dir, or is empty, with an error when dir cannot be read.
func (a *audit) layoutProblem(dir layoutDir, overflow uint32, inUserNS bool) (string, error) {
	info, err := a.root.Lstat(dir.path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		if dir.required {
			return dir.path + ": missing", nil
		}

		return "", nil
	case err != nil:
		return "", err
	case info.Mode()&fs.ModeSymlink != 0:
		return a.layoutLink(dir, overflow, inUserNS)
	case !info.IsDir():
		return dir.path + ": not a directory", nil
	default:
		return a.layoutMode(dir, dir.path, info, overflow, inUserNS)
	}
}

func (a *audit) layoutLink(dir layoutDir, overflow uint32, inUserNS bool) (string, error) {
	link, err := a.root.Readlink(dir.path)
	if err != nil {
		return "", err
	}

	// What the system uses is where the link leads: it needs the owner and mode of the base directory.
	target, err := a.statFollowed(dir.path)

	switch {
	case fsroot.Absent(err):
		return dir.path + ": a link to " + link + ", which is not a directory", nil
	case err != nil:
		return "", err
	case !target.IsDir():
		return dir.path + ": a link to " + link + ", which is not a directory", nil
	default:
		return a.layoutMode(dir, dir.path+", a link to "+link, target, overflow, inUserNS)
	}
}

// layoutMode tells what is wrong with the owner and mode of the base directory dir, named name and described by
// info, or is empty.
func (a *audit) layoutMode(
	dir layoutDir, name string, info fs.FileInfo, overflow uint32, inUserNS bool,
) (string, error) {
	uid, gid := a.sys.owner(info)

	if dir.shared {
		if uid != superuser || info.Mode().Perm() != fs.ModePerm || info.Mode()&fs.ModeSticky == 0 {
			return name + ": owned by " + a.userName(uid) + ", mode " + octal(info.Mode()) +
				"; root and 1777 wanted", nil
		}

		return "", nil
	}

	rule := pathRule{owners: nil, groups: nil, forbidden: dir.forbidden}
	if inUserNS && (dir.path == procDir || dir.path == sysDir) {
		rule.owners = []uint32{overflow}
	}

	if dir.writer != "" && a.accounts == nil && info.Mode()&groupWrite != 0 {
		return "", a.accountsErr
	}

	if dir.writer != "" && a.accounts != nil && a.groupName(gid) == dir.writer {
		rule.forbidden &^= groupWrite
	}

	return a.misfit(name, info, rule), nil
}

// sensitiveFiles tells the files that decide who logs in and what root runs, and that someone else than root can
// change, or that others can read when they hold passwords or keys.
func (a *audit) sensitiveFiles() finding {
	var problems []string

	count, unread := 0, 0

	for _, sensitive := range sensitivePaths() {
		names, err := a.matches(sensitive.pattern)
		if err != nil {
			unread++
		}

		for _, name := range names {
			problem, checked, err := a.sensitiveProblem(sensitive, name)

			switch {
			case err != nil:
				unread++
			case checked:
				count++
			}

			if problem != "" {
				problems = append(problems, problem)
			}
		}
	}

	result := tally("sensitive-files", cli.Plural(count, "file", "files")+" of the accounts, logins and root's "+
		"programs have their owners and modes", "file", "files", "", problems)
	if unread > 0 {
		return incomplete(result, cli.Plural(unread, "path", "paths")+" could not be read")
	}

	return result
}

// sensitiveProblem tells how name, a path of sensitive, breaks its rule, and whether it checked it: a link, or
// nothing, is no file of its own, and the files that a link points to have their own rules. One that cannot be read
// is an error.
func (a *audit) sensitiveProblem(sensitive sensitivePath, name string) (string, bool, error) {
	info, err := a.root.Lstat(name)

	switch {
	case fsroot.Absent(err):
		return "", false, nil
	case err != nil:
		return "", false, err
	case info.Mode()&fs.ModeSymlink != 0:
		return "", false, nil
	}

	rule := pathRule{owners: nil, groups: sensitive.groups, forbidden: sensitive.rule}

	if a.accounts == nil && (sensitive.byName || len(sensitive.groups) > 0) {
		return "", false, a.accountsErr
	}

	if sensitive.byName {
		if user, found := a.accounts.byName(path.Base(name)); found {
			rule.owners = []uint32{user.uid}
		}
	}

	return a.misfit(name, info, rule), true, nil
}

// matches are the paths of pattern: the path itself, or when its last name is a pattern of path.Match, the names of
// its directory that it matches. A directory that cannot be read is an error.
func (a *audit) matches(pattern string) ([]string, error) {
	dir, base := path.Split(pattern)
	if !strings.ContainsAny(base, "*?[") {
		return []string{pattern}, nil
	}

	entries, err := a.root.ReadDir(dir)

	switch {
	case fsroot.Absent(err):
		return nil, nil
	case err != nil:
		return nil, err
	}

	var names []string

	for _, entry := range entries {
		matched, err := path.Match(base, entry.Name())
		if err == nil && matched {
			names = append(names, path.Join(dir, entry.Name()))
		}
	}

	return names, nil
}

// preload tells the libraries of /etc/ld.so.preload, which every program loads, as a rootkit hides itself.
func (a *audit) preload() finding {
	const name = "preload"

	content, err := a.root.ReadFile("/etc/ld.so.preload")

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return found(name, stateOK, "no /etc/ld.so.preload", "", nil)
	case err != nil:
		return unknown(name, err)
	}

	var libraries []string

	for _, line := range contentLines(string(content)) {
		line, _, _ = strings.Cut(line, "#")
		libraries = append(libraries, strings.Fields(line)...)
	}

	return tally(name, "/etc/ld.so.preload loads nothing", "library that every program loads",
		"libraries that every program loads", "make sure that you put them in /etc/ld.so.preload", libraries)
}

// sshdSettings are the lines of sshd -T that let someone log in too easily: without a password, as root with a
// password, with keys that others can change, with an environment that escapes the restrictions of its key, or
// trusting other hosts.
func sshdSettings() []string {
	return []string{
		"permitemptypasswords yes", "permitrootlogin yes", "strictmodes no", "permituserenvironment yes",
		"hostbasedauthentication yes", "ignorerhosts no",
	}
}

// sshd tells the settings of the SSH server that let someone log in too easily, as sshd -T tells them.
func (a *audit) sshd(ctx context.Context) finding {
	const name = "sshd"

	if !isRegular(a.sys.sshd) {
		return found(name, stateSkipped, "no "+a.sys.sshd, "", nil)
	}

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(ctx, a.sys.sshd, "-T") //nolint:gosec // The SSH server of the system.
	command.Env, command.Stdout, command.Stderr = a.env, &stdout, &stderr

	err := command.Run()
	if err != nil {
		why, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")

		return found(name, stateUnknown, "sshd -T failed: "+cmp.Or(why, err.Error()), asRoot, nil)
	}

	var problems []string

	settings := sshdSettings()

	for _, line := range contentLines(stdout.String()) {
		// sshd -T prints directive names in lower case or mixed case depending on its version.
		setting := strings.ToLower(strings.Join(strings.Fields(line), " "))
		if slices.Contains(settings, setting) {
			problems = append(problems, setting)
		}
	}

	slices.Sort(problems)

	return tally(name, "no setting lets someone log in too easily", "setting", "settings",
		"change them in /etc/ssh/sshd_config", problems)
}
