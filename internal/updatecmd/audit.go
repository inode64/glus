package updatecmd

import (
	"context"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/installed"
	"github.com/inode64/glus/pkgdb"
)

const auditUsage = `usage: glus audit [--json] [--quick]

Checks the security of the system, without changing anything:

  - the base directories, and the files that hold the accounts, the logins and what root runs, with their owners
    and permissions;
  - the settings of the running kernel that harden it, as /proc/sys tells them;
  - the accounts of passwd, group, shadow and gshadow: their homes, groups, shells and passwords, those that their
    acct-user packages set, and those whose packages were removed;
  - the SSH server's settings and the SSH files of each home;
  - the sockets that wait for connections, with the programs that hold them and their packages;
  - walking the local file systems, the files whose user or group has no account, the setuid and setgid files and
    those with capabilities that no package installed or that changed since, and the files that everyone can
    write.

On Debian and Ubuntu, the packages are those of dpkg, the sources and keys of apt are among the files that only
root may change, and the checks of acct-user packages, which only Gentoo has, are left out.

Options:
  --json    write one JSON object: the host, how many checks need attention, and each check
  --quick   leave out the checks that walk the file systems

The walk leaves out virtual and network file systems, the storage of containers, snapshots, and the directories that
audit_exclude of glus.yml lists. Run it as root, who reads /etc/shadow and every file.

Exit status: 0 nothing needs attention, 1 something does, 2 usage errors, 3 nothing needs attention but a check
could not be done.
`

// The permissions that the rules of glus audit name.
const (
	// writeBits let the group and everyone else write.
	writeBits fs.FileMode = 0o022
	// privateBits give everyone else nothing and the group no write.
	privateBits fs.FileMode = 0o027
	// keyBits give the group and everyone else nothing, as ssh wants of a private key.
	keyBits     fs.FileMode = 0o077
	othersBits  fs.FileMode = 0o007
	othersWrite fs.FileMode = 0o002
	// othersSearch lets everyone else enter a directory.
	othersSearch fs.FileMode = 0o001
	groupWrite   fs.FileMode = 0o020
	runBits      fs.FileMode = 0o111
	// groupShift moves the bits of the group to those of everyone else.
	groupShift = 3
	readBit    = 0o4
	writeBit   = 0o2
	runBit     = 0o1
	setuidBit  = 0o4000
	setgidBit  = 0o2000
	stickyBit  = 0o1000
	octalBase  = 8
	// superuser is the UID of root.
	superuser = 0
	// uidKind and gidKind are the words that tell a user from a group by its number, as idWord writes them.
	uidKind = "UID"
	gidKind = "GID"
)

// auditExclude are the directories that the walk of glus audit never enters: the storage of containers and of
// virtual machines, whose files belong to the accounts of other systems, and the snapshots of snapper, each a copy
// of the whole file system.
func auditExclude() []string {
	return []string{
		"/var/lib/docker", "/var/lib/containers", "/var/lib/lxc", "/var/lib/lxd", "/var/lib/incus",
		"/var/lib/machines", "/.snapshots",
	}
}

// audit is the system that glus audit checks.
type audit struct {
	root *fsroot.Root
	sys  *system
	// accounts are those of the system, or nil when /etc/passwd cannot be read, and accountsErr why.
	accounts    *accounts
	accountsErr error
	// databaseErr tells why the installed-package database could not be read.
	databaseErr error
	// index records the paths of the installed packages, once built: indexErr tells why there is none.
	index    *pkgdb.Index
	indexErr error
	// walked is what the walk of the file systems found, or nil when --quick leaves it out.
	walked  *walk
	env     []string
	exclude []string
	// database is the installed-package database, without a Source when it cannot be read.
	database installed.Database
	indexed  bool
}

// pathRule is what a path of the system must be: owned by root or by one of owners, in one of groups when there are
// any, and without the permissions of forbidden.
type pathRule struct {
	owners    []uint32
	groups    []string
	forbidden fs.FileMode
}

// Audit runs "glus audit" with args, the arguments after the command name, and returns the exit status.
func Audit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runAudit(ctx, args, os.Environ(), stdout, stderr, defaultSystem())
}

func runAudit(ctx context.Context, args, env []string, stdout, stderr io.Writer, sys *system) int {
	flags := cli.Flags(auditCommand)
	asJSON := flags.Bool("json", false, "")
	quick := flags.Bool("quick", false, "")

	err := cli.ParseNoArgs(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, auditCommand, auditUsage, err)
	}

	examined, problem := newAudit(env, stderr, sys)
	if examined == nil {
		return cli.Write(stderr, auditCommand+": "+problem+"\n", cli.ExitUsage)
	}

	if !*quick {
		examined.walked = examined.walk(ctx)
	}

	return writeReport(auditName, examined.checks(ctx), *asJSON, stdout, stderr)
}

// newAudit reads glus.yml, the accounts and the package database of the system. Without glus.yml, it tells why.
func newAudit(env []string, stderr io.Writer, sys *system) (*audit, string) {
	vars := variables(env)

	conf, _, err := loadConf(sys.confDir(vars), vars, func(text string) {
		say(stderr, auditCommand+": "+text+"\n")
	})
	if err != nil {
		return nil, err.Error()
	}

	maps.Copy(vars, conf)

	root, err := fsroot.New(sys.root)
	if err != nil {
		return nil, err.Error()
	}

	exclude := auditExclude()
	for _, dir := range fields(vars["GLUS_AUDIT_EXCLUDE"]) {
		exclude = append(exclude, fsroot.Clean(dir))
	}

	accounts, accountsErr := readAccounts(root)
	database, databaseErr := installed.Open(root)

	return &audit{
		root:        root,
		sys:         sys,
		env:         env,
		exclude:     exclude,
		walked:      nil,
		index:       nil,
		indexErr:    nil,
		indexed:     false,
		accounts:    accounts,
		accountsErr: accountsErr,
		database:    database,
		databaseErr: databaseErr,
	}, ""
}

// checks are the checks of the system, in the order that the report gives them.
func (a *audit) checks(ctx context.Context) []finding {
	accounts := []finding{a.passwd(), a.groups(), a.shadow(), a.superusers(), a.primaryGroups()}

	// The acct-user and acct-group packages, and the eclass that locks the account of a removed one, are Gentoo's.
	if a.database.Release.Family != distro.Debian {
		accounts = append(accounts, a.packagedAccounts(ctx), a.removedAccounts(ctx))
	}

	return slices.Concat(
		[]finding{a.baseLayout(), a.sensitiveFiles(), a.preload(), a.sysctl()},
		accounts,
		[]finding{
			a.homes(), a.passwords(), a.loginShells(), a.sshFiles(), a.sshd(ctx), a.listening(ctx), a.unownedFiles(),
			a.setuidFiles(ctx), a.capabilities(ctx), a.worldWritable(),
		},
	)
}

// packageIndex is the index of the installed packages, built on its first use.
func (a *audit) packageIndex(ctx context.Context) (*pkgdb.Index, error) {
	if !a.indexed {
		a.indexed = true

		if a.databaseErr != nil {
			a.indexErr = a.databaseErr
		} else {
			a.index, a.indexErr = pkgdb.BuildIndex(ctx, a.database.Source, pkgdb.IndexOptions{StatePrefixes: nil})
		}
	}

	return a.index, a.indexErr
}

// noAccounts is the finding of a check that needs the accounts, which could not be read.
func (a *audit) noAccounts(name string) finding {
	return unknown(name, a.accountsErr)
}

// unreadShadow is the finding of a check that needs the accounts with their passwords, and whether the check must
// stop at it: the accounts could not be read, or shadow could not, as it cannot be but by root.
func (a *audit) unreadShadow(name string) (finding, bool) {
	switch {
	case a.accounts == nil:
		return a.noAccounts(name), true
	case a.accounts.shadowErr != nil:
		return found(name, stateUnknown, a.accounts.shadowErr.Error(), asRoot, nil), true
	default:
		return finding{}, false
	}
}

// tally is the finding of a check that lists problems: ok with okSummary when there are none.
func tally(name, okSummary, one, many, hint string, problems []string) finding {
	if len(problems) == 0 {
		return found(name, stateOK, okSummary, "", nil)
	}

	return found(name, stateAttention, cli.Plural(len(problems), one, many), hint, problems)
}

// incomplete is result when the check could not read all that it checks, as unread words: unknown, rather than ok.
func incomplete(result finding, unread string) finding {
	if result.State == stateOK {
		return found(result.Name, stateUnknown, result.Summary+", but "+unread, asRoot, result.Items)
	}

	result.Summary += "; " + unread

	return result
}

// misfit tells how the path name, described by info, breaks rule, or is empty when it keeps it.
func (a *audit) misfit(name string, info fs.FileInfo, rule pathRule) string {
	uid, gid := a.sys.owner(info)

	var problems []string

	if uid != superuser && !slices.Contains(rule.owners, uid) {
		problems = append(problems, "owned by "+a.userName(uid))
	}

	// Without the accounts, no group has a name to compare.
	if len(rule.groups) > 0 && a.accounts != nil && !slices.Contains(rule.groups, a.groupName(gid)) {
		problems = append(problems, "group "+a.groupName(gid)+", not "+strings.Join(rule.groups, " or "))
	}

	if extra := granted(info.Mode(), rule.forbidden); extra != "" {
		problems = append(problems, "mode "+octal(info.Mode())+": "+extra)
	}

	if len(problems) == 0 {
		return ""
	}

	return name + ": " + strings.Join(problems, ", ")
}

// userName is the name of the account of uid, or the UID when no account has it.
func (a *audit) userName(uid uint32) string {
	if a.accounts == nil {
		return idWord(uidKind, uid)
	}

	return nameOf(a.accounts.uids, uidKind, uid)
}

// groupName is the name of the group of gid, or the GID when no group has it.
func (a *audit) groupName(gid uint32) string {
	if a.accounts == nil {
		return idWord(gidKind, gid)
	}

	return nameOf(a.accounts.gids, gidKind, gid)
}

// nameOf is the first of the names of id, or id as kind, uidKind or gidKind, words it when it has none.
func nameOf(names map[uint32][]string, kind string, id uint32) string {
	if found := names[id]; len(found) > 0 {
		return found[0]
	}

	return idWord(kind, id)
}

// idWord words id as kind, uidKind or gidKind: "UID 1000".
func idWord(kind string, id uint32) string {
	return kind + " " + strconv.FormatUint(uint64(id), 10)
}

// octal writes the permissions of mode as chmod takes them, with the setuid, setgid and sticky bits.
func octal(mode fs.FileMode) string {
	bits := uint64(mode.Perm())

	for _, special := range []struct {
		mode fs.FileMode
		bit  uint64
	}{{fs.ModeSetuid, setuidBit}, {fs.ModeSetgid, setgidBit}, {fs.ModeSticky, stickyBit}} {
		if mode&special.mode != 0 {
			bits |= special.bit
		}
	}

	text := strconv.FormatUint(bits, octalBase)

	return strings.Repeat("0", max(0, len("0000")-len(text))) + text
}

// granted words the permissions of mode among forbidden, such as "its group can write, others can read".
func granted(mode, forbidden fs.FileMode) string {
	extra := mode.Perm() & forbidden

	var parts []string

	if words := permissionWords(extra>>groupShift&othersBits, mode.IsDir()); words != "" {
		parts = append(parts, "its group can "+words)
	}

	if words := permissionWords(extra&othersBits, mode.IsDir()); words != "" {
		parts = append(parts, "others can "+words)
	}

	return strings.Join(parts, ", ")
}

// permissionWords words the three bits of permission of a class, such as "read and write".
func permissionWords(bits fs.FileMode, dir bool) string {
	var words []string

	if bits&readBit != 0 {
		words = append(words, "read")
	}

	if bits&writeBit != 0 {
		words = append(words, "write")
	}

	if bits&runBit != 0 {
		if dir {
			words = append(words, "enter")
		} else {
			words = append(words, "run")
		}
	}

	// A single word needs no "and".
	if len(words) <= 1 {
		return strings.Join(words, "")
	}

	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
