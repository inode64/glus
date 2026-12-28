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
	"strings"
	"syscall"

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
		sensitiveGroup(nil, privateBits, "/root", "/etc/sudoers", "/etc/sudoers.d", "/etc/sudoers.d/*",
			"/etc/doas.conf"),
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

// baseLayout tells the base directories of the system that are missing, that root does not own, that others can
// write, or that everyone shares without the sticky bit.
func (a *audit) baseLayout() finding {
	var problems []string

	for _, dir := range layoutDirs() {
		if problem := a.layoutProblem(dir); problem != "" {
			problems = append(problems, problem)
		}
	}

	return tally("base-layout", "the base directories have their owners and modes", "directory", "directories", "",
		problems)
}

// layoutProblem tells what is wrong with dir, or is empty.
func (a *audit) layoutProblem(dir layoutDir) string {
	info, err := a.root.Lstat(dir.path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		if dir.required {
			return dir.path + ": missing"
		}

		return ""
	case err != nil:
		return err.Error()
	case info.Mode()&fs.ModeSymlink != 0:
		link, err := a.root.Readlink(dir.path)
		if err != nil {
			return err.Error()
		}

		// What the system uses is where the link leads: it needs the owner and mode of the base directory.
		target, err := a.statFollowed(dir.path)
		if err != nil || !target.IsDir() {
			return dir.path + ": a link to " + link + ", which is not a directory"
		}

		return a.layoutMode(dir, dir.path+", a link to "+link, target)
	case !info.IsDir():
		return dir.path + ": not a directory"
	default:
		return a.layoutMode(dir, dir.path, info)
	}
}

// layoutMode tells what is wrong with the owner and mode of the base directory dir, named name and described by
// info, or is empty.
func (a *audit) layoutMode(dir layoutDir, name string, info fs.FileInfo) string {
	uid, gid := a.sys.owner(info)

	if !dir.shared {
		rule := pathRule{owners: nil, groups: nil, forbidden: dir.forbidden}
		if dir.writer != "" && a.groupName(gid) == dir.writer {
			rule.forbidden &^= groupWrite
		}

		return a.misfit(name, info, rule)
	}

	if uid != superuser || info.Mode().Perm() != fs.ModePerm || info.Mode()&fs.ModeSticky == 0 {
		return name + ": owned by " + a.userName(uid) + ", mode " + octal(info.Mode()) + "; root and 1777 wanted"
	}

	return ""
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
	case absent(err):
		return "", false, nil
	case err != nil:
		return "", false, err
	case info.Mode()&fs.ModeSymlink != 0:
		return "", false, nil
	}

	rule := pathRule{owners: nil, groups: sensitive.groups, forbidden: sensitive.rule}

	if sensitive.byName && a.accounts != nil {
		if user, found := a.accounts.byName(path.Base(name)); found {
			rule.owners = []uint32{user.uid}
		}
	}

	return a.misfit(name, info, rule), true, nil
}

// absent tells whether err is that of a path that does not exist, or that lies below a file, which holds nothing.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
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
	case absent(err):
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
