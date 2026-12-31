package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"iter"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

const (
	passwdFile  = "/etc/passwd"
	groupFile   = "/etc/group"
	shadowFile  = "/etc/shadow"
	gshadowFile = "/etc/gshadow"
	// removedMark is what the acct-user eclass adds to the comment of an account when its package is removed: it
	// locks the account, and leaves it and its files.
	removedMark = "user account removed"
	// defaultUIDMin is the first UID of the accounts of people, when /etc/login.defs does not set UID_MIN.
	defaultUIDMin = 1000
	passwdFields  = 7
	groupFields   = 4
	shadowFields  = 9
	gshadowFields = 4
	// desLength is the length of a hash of the traditional DES crypt, which has no "$" scheme.
	desLength = 13
)

// account is a line of /etc/passwd.
type account struct {
	name, password, gecos, home, shell string
	uid, gid                           uint32
}

// group is a line of /etc/group.
type group struct {
	name, password string
	members        []string
	gid            uint32
}

// secretLine is a line of /etc/shadow or /etc/gshadow: its name and its password, the only fields that glus audit
// reads.
type secretLine struct {
	name, password string
	line           int
}

// accounts are the accounts and groups of a system.
type accounts struct {
	// shadowErr and gshadowErr tell why shadow and gshadow could not be read; gshadow may be missing.
	shadowErr, gshadowErr error
	shellsErr             error
	// uids and gids are the names of the accounts and groups of each ID, in the order of their files.
	uids, gids map[uint32][]string
	// shells are the login shells of /etc/shells.
	shells map[string]bool
	// malformed are the lines of each file that do not follow its format, by file.
	malformed       map[string][]string
	list            []account
	groups          []group
	shadow, gshadow []secretLine
	uidMin          uint32
}

// readAccounts reads the accounts and groups of the system at root. Only an unreadable /etc/passwd or /etc/group is
// an error: without shadow, gshadow or /etc/shells, the checks that need them tell why.
func readAccounts(root *fsroot.Root) (*accounts, error) {
	passwdContent, err := root.ReadFile(passwdFile)
	if err != nil {
		return nil, err
	}

	groupContent, err := root.ReadFile(groupFile)
	if err != nil {
		return nil, err
	}

	read := &accounts{
		uids: map[uint32][]string{}, gids: map[uint32][]string{}, shells: map[string]bool{},
		malformed: map[string][]string{}, uidMin: loginDefsUIDMin(root), shadowErr: nil, gshadowErr: nil,
		shellsErr: nil, list: nil, groups: nil, shadow: nil, gshadow: nil,
	}

	read.list = parsePasswd(string(passwdContent), read.malformedIn(passwdFile))
	read.groups = parseGroups(string(groupContent), read.malformedIn(groupFile))
	read.shadow, read.shadowErr = readSecrets(root, shadowFile, shadowFields, read.malformedIn(shadowFile))
	read.gshadow, read.gshadowErr = readSecrets(root, gshadowFile, gshadowFields, read.malformedIn(gshadowFile))

	for _, user := range read.list {
		read.uids[user.uid] = append(read.uids[user.uid], user.name)
	}

	for _, entry := range read.groups {
		read.gids[entry.gid] = append(read.gids[entry.gid], entry.name)
	}

	shells, err := root.ReadFile("/etc/shells")
	read.shellsErr = err

	for _, line := range contentLines(string(shells)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			read.shells[line] = true
		}
	}

	return read, nil
}

// malformedIn records a malformed line of file.
func (a *accounts) malformedIn(file string) func(line int, why string) {
	return func(line int, why string) {
		a.malformed[file] = append(a.malformed[file], file+" line "+strconv.Itoa(line)+": "+why)
	}
}

// contentLines are the lines of a file, numbered from 1 by their index plus one.
func contentLines(content string) []string {
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

// entries are the entries of an account file, by their line numbers, split into their count fields. A blank line,
// and the "+" and "-" lines of NIS, are no entry; a malformed line goes to malformed, with why.
func entries(content string, count int, malformed func(int, string)) iter.Seq2[int, []string] {
	return func(yield func(int, []string) bool) {
		for index, line := range contentLines(content) {
			if line == "" || line[0] == '+' || line[0] == '-' {
				continue
			}

			parts := strings.Split(line, ":")

			switch {
			case len(parts) != count:
				malformed(index+1, strconv.Itoa(len(parts))+" fields, not "+strconv.Itoa(count))
			case parts[0] == "":
				malformed(index+1, "no name")
			case !yield(index+1, parts):
				return
			}
		}
	}
}

// parseID reads a UID or a GID.
func parseID(text string) (uint32, bool) {
	value, err := strconv.ParseUint(text, 10, 32)

	return uint32(value), err == nil
}

func parsePasswd(content string, malformed func(int, string)) []account {
	var list []account

	for number, parts := range entries(content, passwdFields, malformed) {
		uid, uidOK := parseID(parts[2])
		gid, gidOK := parseID(parts[3])

		if !uidOK || !gidOK {
			malformed(number, parts[0]+" has no numeric UID or GID")

			continue
		}

		list = append(list, account{
			name: parts[0], password: parts[1], gecos: parts[4], home: parts[5], shell: parts[6], uid: uid,
			gid: gid,
		})
	}

	return list
}

func parseGroups(content string, malformed func(int, string)) []group {
	var list []group

	for number, parts := range entries(content, groupFields, malformed) {
		gid, gidOK := parseID(parts[2])
		if !gidOK {
			malformed(number, parts[0]+" has no numeric GID")

			continue
		}

		var members []string

		for member := range strings.SplitSeq(parts[3], ",") {
			if member != "" {
				members = append(members, member)
			}
		}

		list = append(list, group{name: parts[0], password: parts[1], members: members, gid: gid})
	}

	return list
}

// readSecrets reads shadow or gshadow, whose lines have count fields.
func readSecrets(root *fsroot.Root, name string, count int, malformed func(int, string)) ([]secretLine, error) {
	content, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}

	var list []secretLine

	for number, parts := range entries(string(content), count, malformed) {
		list = append(list, secretLine{name: parts[0], password: parts[1], line: number})
	}

	return list, nil
}

// loginDefsUIDMin is UID_MIN of /etc/login.defs, the first UID of the accounts of people.
func loginDefsUIDMin(root *fsroot.Root) uint32 {
	content, err := root.ReadFile("/etc/login.defs")
	if err != nil {
		return defaultUIDMin
	}

	for _, line := range contentLines(string(content)) {
		if words := strings.Fields(line); len(words) == 2 && words[0] == "UID_MIN" {
			if uidMin, isID := parseID(words[1]); isID {
				return uidMin
			}
		}
	}

	return defaultUIDMin
}

// byName is the account name, if there is one.
func (a *accounts) byName(name string) (account, bool) {
	index := slices.IndexFunc(a.list, func(user account) bool { return user.name == name })
	if index < 0 {
		return account{}, false
	}

	return a.list[index], true
}

// secretOf is the line of name in list, if there is one.
func secretOf(list []secretLine, name string) (secretLine, bool) {
	index := slices.IndexFunc(list, func(entry secretLine) bool { return entry.name == name })
	if index < 0 {
		return secretLine{}, false
	}

	return list[index], true
}

// member tells whether the account name is a member of the group groupName by the list of /etc/group.
func (a *accounts) member(name, groupName string) bool {
	return slices.ContainsFunc(a.groups, func(entry group) bool {
		return entry.name == groupName && slices.Contains(entry.members, name)
	})
}

// password is the password that logs user in, from shadow when passwd holds "x", and whether it could be read.
func (a *accounts) password(user account) (string, bool) {
	if user.password != "x" {
		return user.password, true
	}

	if a.shadowErr != nil {
		return "", false
	}

	entry, found := secretOf(a.shadow, user.name)
	if !found {
		// Without a line in shadow, no password logs the account in.
		return "*", true
	}

	return entry.password, true
}

// unlocked tells whether a password logs in: an empty one does without asking; "!" and "*" lock it.
func unlocked(password string) bool {
	return !strings.HasPrefix(password, "!") && !strings.HasPrefix(password, "*")
}

// removed tells whether the acct-user eclass marked user as removed with its package.
func removed(user account) bool {
	return strings.Contains(user.gecos, removedMark)
}

// defaultShell is the shell that login runs for an account whose entry of passwd names none.
const defaultShell = "/bin/sh"

// loginShell tells whether shell lets its account log in; an empty one is defaultShell.
func loginShell(shell string) bool {
	// sync, halt and shutdown are the shells of the accounts that run those programs when they log in.
	switch path.Base(cmp.Or(shell, defaultShell)) {
	case "nologin", "false", "true", syncCommand, "halt", "shutdown":
		return false
	default:
		return true
	}
}

// duplicates are the problems of names or IDs that several lines share, as "what: the names".
func duplicates[K comparable](keys []K, names []string, what func(K) string) []string {
	seen := map[K][]string{}

	var order []K

	for index, key := range keys {
		if _, known := seen[key]; !known {
			order = append(order, key)
		}

		seen[key] = append(seen[key], names[index])
	}

	var problems []string

	for _, key := range order {
		if shared := seen[key]; len(shared) > 1 {
			problems = append(problems, what(key)+": "+strings.Join(shared, ", "))
		}
	}

	return problems
}

// passwd tells the malformed lines of /etc/passwd and the names and UIDs that several accounts share.
func (a *audit) passwd() finding {
	const name = "passwd"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	problems := slices.Clone(a.accounts.malformed[passwdFile])
	names := make([]string, 0, len(a.accounts.list))
	uids := make([]uint32, 0, len(a.accounts.list))

	for _, user := range a.accounts.list {
		names, uids = append(names, user.name), append(uids, user.uid)
	}

	problems = append(problems, duplicates(names, names, func(name string) string { return "name " + name })...)
	problems = append(problems, duplicates(uids, names, func(uid uint32) string { return idWord(uidKind, uid) })...)

	return tally(name, cli.Plural(len(a.accounts.list), "account", "accounts")+", each with its own name and UID",
		"problem", "problems", "the accounts of a shared UID own each other's files", problems)
}

// groups tells the malformed lines of /etc/group, the names and GIDs that several groups share, and the members
// that have no account.
func (a *audit) groups() finding {
	const name = "group"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	problems := slices.Clone(a.accounts.malformed[groupFile])
	names := make([]string, 0, len(a.accounts.groups))
	gids := make([]uint32, 0, len(a.accounts.groups))

	for _, entry := range a.accounts.groups {
		names, gids = append(names, entry.name), append(gids, entry.gid)

		for _, member := range entry.members {
			if _, found := a.accounts.byName(member); !found {
				problems = append(problems, "group "+entry.name+": member "+member+" has no account")
			}
		}
	}

	problems = append(problems, duplicates(names, names, func(name string) string { return "name " + name })...)
	problems = append(problems, duplicates(gids, names, func(gid uint32) string { return idWord(gidKind, gid) })...)

	return tally(name, cli.Plural(len(a.accounts.groups), "group", "groups")+", each with its own name and GID",
		"problem", "problems", "grpck -r lists them too", problems)
}

// shadow tells whether shadow and gshadow hold a line for each account and group, and nothing else, and whether
// passwd or group hold a password that everyone can read.
func (a *audit) shadow() finding {
	const name = "shadow"

	if unread, stop := a.unreadShadow(name); stop {
		return unread
	}

	problems := slices.Clone(a.accounts.malformed[shadowFile])

	for _, user := range a.accounts.list {
		_, inShadow := secretOf(a.accounts.shadow, user.name)

		switch {
		case user.password != "x" && user.password != "*" && user.password != "!":
			problems = append(problems, user.name+": its password is in "+passwdFile+", which everyone reads")
		case !inShadow:
			problems = append(problems, user.name+": no line in "+shadowFile)
		}
	}

	problems = append(problems, strays(a.accounts.shadow, shadowFile, func(name string) bool {
		_, found := a.accounts.byName(name)

		return found
	})...)
	groupProblems, gshadowErr := a.groupSecrets()
	problems = append(problems, groupProblems...)

	result := tally(name, "a line in "+shadowFile+" for each account, and in "+gshadowFile+" for each group",
		"problem", "problems", "pwck -r and grpck -r list them too", problems)
	if gshadowErr != nil {
		return incomplete(result, gshadowErr.Error())
	}

	return result
}

// groupSecrets are the passwords of groups in group, and the problems of gshadow, which a system may not have: a
// password in group counts with it or without it.
func (a *audit) groupSecrets() ([]string, error) {
	var problems []string

	for _, entry := range a.accounts.groups {
		if entry.password != "x" && entry.password != "*" && entry.password != "!" && entry.password != "" {
			problems = append(problems, "group "+entry.name+": its password is in "+groupFile+", which everyone reads")
		}
	}

	switch {
	case errors.Is(a.accounts.gshadowErr, fs.ErrNotExist):
		return problems, nil
	case a.accounts.gshadowErr != nil:
		return problems, a.accounts.gshadowErr
	}

	problems = append(problems, a.accounts.malformed[gshadowFile]...)

	for _, entry := range a.accounts.groups {
		if _, found := secretOf(a.accounts.gshadow, entry.name); !found {
			problems = append(problems, "group "+entry.name+": no line in "+gshadowFile)
		}
	}

	return append(problems, strays(a.accounts.gshadow, gshadowFile, func(name string) bool {
		return slices.ContainsFunc(a.accounts.groups, func(entry group) bool { return entry.name == name })
	})...), nil
}

// strays are the lines of list, read from file, of a name that exists tells no account or group has, and those of
// a name that several lines share.
func strays(list []secretLine, file string, exists func(string) bool) []string {
	var problems []string

	names := make([]string, 0, len(list))

	for _, entry := range list {
		names = append(names, entry.name)

		if !exists(entry.name) {
			problems = append(problems, file+" line "+strconv.Itoa(entry.line)+": "+entry.name+" does not exist")
		}
	}

	return append(problems, duplicates(names, names, func(name string) string {
		return file + ": name " + name
	})...)
}

// superusers tells the accounts besides root with root's UID, which are root under another name and password.
func (a *audit) superusers() finding {
	const name = "superusers"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	var problems []string

	root, found := a.accounts.byName("root")

	switch {
	case !found:
		problems = append(problems, "no root account")
	case root.uid != superuser:
		problems = append(problems, "root has UID "+strconv.FormatUint(uint64(root.uid), 10)+", not 0")
	}

	for _, user := range a.accounts.list {
		if user.uid == superuser && user.name != "root" {
			problems = append(problems, user.name+" has UID 0, as root")
		}
	}

	return tally(name, "only root has UID 0", "problem", "problems", "only root may have UID 0", problems)
}

// primaryGroups tells the accounts whose primary group does not exist.
func (a *audit) primaryGroups() finding {
	const name = "primary-groups"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	var problems []string

	for _, user := range a.accounts.list {
		if len(a.accounts.gids[user.gid]) == 0 {
			problems = append(problems, user.name+": GID "+strconv.FormatUint(uint64(user.gid), 10)+" has no group")
		}
	}

	return tally(name, "the primary group of every account exists", "account", "accounts", "", problems)
}

// removedAccounts tells the accounts that the acct-user eclass locked when it removed their packages, with the
// files they still own and whatever still lets them log in.
func (a *audit) removedAccounts(ctx context.Context) finding {
	const name = "removed-accounts"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	var problems []string

	for _, user := range a.accounts.list {
		if !removed(user) {
			continue
		}

		_, date, _ := strings.Cut(user.gecos, removedMark)
		problem := user.name + " (UID " + strconv.FormatUint(uint64(user.uid), 10) + "): removed " +
			strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(date), "@"))

		if password, known := a.accounts.password(user); known && unlocked(password) {
			problem += ", not locked"
		}

		if loginShell(user.shell) {
			problem += ", with the login shell " + cmp.Or(user.shell, defaultShell)
		}

		if a.walked != nil && a.walked.owned[user.uid] > 0 {
			problem += ", owns " + cli.Plural(a.walked.owned[user.uid], "file", "files")
		}

		if a.installed(ctx, "acct-user/"+user.name) {
			problem += ", though acct-user/" + user.name + " is installed"
		}

		problems = append(problems, problem)
	}

	return tally(name, "none", "account", "accounts", "userdel NAME removes one, once nothing needs its files",
		problems)
}

// installed tells whether a version of the package "category/name" is installed.
func (a *audit) installed(ctx context.Context, packageName string) bool {
	index, err := a.packageIndex(ctx)
	if err != nil {
		return false
	}

	return index.Installed(packageName)
}

// passwords tells the accounts that log in without a password, or with a hash that is quick to break.
func (a *audit) passwords() finding {
	const name = "passwords"

	if unread, stop := a.unreadShadow(name); stop {
		return unread
	}

	var problems []string

	for _, user := range a.accounts.list {
		password, _ := a.accounts.password(user)

		switch {
		case password == "":
			problems = append(problems, user.name+": no password")
		case !unlocked(password):
		case weakHash(password) != "":
			problems = append(problems, user.name+": hashed with "+weakHash(password))
		}
	}

	return tally(name, "every account has a strong password or none that logs in", "account", "accounts",
		"set a new password, or lock the account with passwd -l NAME", problems)
}

// weakHash names the scheme of a hash that is quick to break, or is empty for a strong one.
func weakHash(hash string) string {
	switch {
	case strings.HasPrefix(hash, "$1$"), strings.HasPrefix(hash, "$md5"):
		return "MD5"
	case strings.HasPrefix(hash, "$3$"):
		return "NT"
	case strings.HasPrefix(hash, "$sha1$"):
		return "SHA-1"
	case strings.HasPrefix(hash, "_"), len(hash) == desLength && !strings.HasPrefix(hash, "$"):
		return "DES"
	default:
		return ""
	}
}

// loginShells tells the accounts whose login shell is missing or not in /etc/shells, and the system accounts that
// log in with a password.
func (a *audit) loginShells() finding {
	const name = "login-shells"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	var problems []string
	if errors.Is(a.accounts.shellsErr, fs.ErrNotExist) {
		problems = append(problems, a.accounts.shellsErr.Error())
	}

	unreadPasswords := false
	unreadShells := 0

	for _, user := range a.accounts.list {
		if removed(user) || !loginShell(user.shell) {
			continue
		}

		userProblems, shellUnread, passwordUnread := a.checkLoginAccount(user)
		problems = append(problems, userProblems...)

		if shellUnread {
			unreadShells++
		}

		unreadPasswords = unreadPasswords || passwordUnread
	}

	result := tally(name, "every login shell is a program of /etc/shells", "problem", "problems", "", problems)
	if reason := loginShellUnread(a.accounts.shellsErr, unreadShells, unreadPasswords); reason != "" {
		return incomplete(result, reason)
	}

	return result
}

func (a *audit) checkLoginAccount(user account) ([]string, bool, bool) {
	var problems []string

	shellProblem, shellUnread := a.checkUserShell(user)
	if shellProblem != "" {
		problems = append(problems, shellProblem)
	}

	problem, known := a.systemLogin(user)
	if problem != "" {
		problems = append(problems, problem)
	}

	return problems, shellUnread, !known
}

func loginShellUnread(shellsErr error, unreadShells int, unreadPasswords bool) string {
	var reasons []string
	if shellsErr != nil && !errors.Is(shellsErr, fs.ErrNotExist) {
		reasons = append(reasons, shellsErr.Error())
	}

	if unreadShells > 0 {
		reasons = append(reasons, cli.Plural(unreadShells, "shell", "shells")+" could not be read")
	}

	if unreadPasswords {
		reasons = append(reasons, "the passwords of the system accounts that log in could not be read")
	}

	return strings.Join(reasons, "; ")
}

func (a *audit) checkUserShell(user account) (string, bool) {
	shell := cmp.Or(user.shell, defaultShell)
	ok, err := a.runnable(shell)

	switch {
	case err != nil:
		return "", true
	case !ok:
		return user.name + ": its shell " + shell + " is not a program", false
	case a.accounts.shellsErr == nil && !a.accounts.shells[shell]:
		return user.name + ": its shell " + shell + " is not in /etc/shells", false
	default:
		return "", false
	}
}

// systemLogin tells that user, who has a login shell, is a system account that logs in with a password, or is empty,
// and whether its password could be read.
func (a *audit) systemLogin(user account) (string, bool) {
	if user.uid == superuser || user.uid >= a.accounts.uidMin {
		return "", true
	}

	password, known := a.accounts.password(user)
	if known && unlocked(password) {
		return user.name + ": a system account with a login shell and an unlocked password", true
	}

	return "", known
}

// runnable tells whether name is a file that its owner can run, its links followed within the system, with an error
// when name cannot be read.
func (a *audit) runnable(name string) (bool, error) {
	info, err := a.statFollowed(name)
	if fsroot.Absent(err) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	return info.Mode().IsRegular() && info.Mode()&runBits != 0, nil
}
