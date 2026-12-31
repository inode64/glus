package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/vdb"
)

// The variables of the environment of an acct-user package that tell its account, as the eclass applied them.
const (
	acctUserName      = "ACCT_USER_NAME"
	acctUserHome      = "_ACCT_USER_HOME"
	acctUserShell     = "_ACCT_USER_SHELL"
	acctUserGroups    = "_ACCT_USER_GROUPS"
	acctUserHomeOwner = "_ACCT_USER_HOME_OWNER"
	acctUserHomePerms = "_ACCT_USER_HOME_PERMS"
	acctUserNoModify  = "ACCT_USER_NO_MODIFY"
	acctGroupName     = "ACCT_GROUP_NAME"
	noHome            = "/dev/null"
)

// publicKey matches the names of a public key and of its copies, as id_rsa.pub.old and id_rsa.pub~.
var publicKey = regexp.MustCompile(`\.pub\b`)

// homes tells the accounts that log in without a home of their own that only they can write, and the homes that
// everyone can write.
func (a *audit) homes() finding {
	const name = "homes"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	var problems []string

	unread, unsure := 0, false

	for _, user := range a.accounts.list {
		if removed(user) {
			continue
		}

		problem, err := a.homeProblem(user)

		switch {
		case err == nil:
		case errors.Is(err, a.accounts.shadowErr):
			unsure = true
		default:
			unread++
		}

		if problem != "" {
			problems = append(problems, user.name+": "+problem)
		}
	}

	result := tally(name, "every account that logs in has its home, and no one else can write any home", "account",
		"accounts", "", problems)
	if unsure {
		result = incomplete(result, "the passwords of the system accounts without a home could not be read")
	}

	if unread > 0 {
		return incomplete(result, cli.Plural(unread, "home", "homes")+" could not be read")
	}

	return result
}

// homeProblem tells what is wrong with the home of user, or is empty. A home that cannot be read, as one below a
// directory that only its owner enters is for a user, or one on a server that is gone, is an error, and so is the
// password of a system account without its home.
func (a *audit) homeProblem(user account) (string, error) {
	if user.home == "" {
		if loginShell(user.shell) {
			return "no home", nil
		}

		return "", nil
	}

	info, err := a.statFollowed(user.home)
	if err != nil {
		if !fsroot.Absent(err) {
			return "", err
		}

		return a.missingHome(user)
	}

	return a.homeMisfit(user, info), nil
}

// homeMisfit tells what is wrong with the home of user, described by info, or is empty.
func (a *audit) homeMisfit(user account, info fs.FileInfo) string {
	login := loginShell(user.shell)

	switch {
	case !info.IsDir():
		if login {
			return "its home " + user.home + " is not a directory"
		}
	case info.Mode()&othersWrite != 0:
		return "everyone can write its home " + user.home
	case login && user.uid != superuser && !a.sharesRoot(user):
		if uid, _ := a.sys.owner(info); uid != user.uid {
			return "its home " + user.home + " belongs to " + a.userName(uid)
		}

		if info.Mode()&groupWrite != 0 {
			return "its group can write its home " + user.home
		}
	}

	return ""
}

// missingHome tells that user logs in without its home, which does not exist, or is empty. Nothing logs in as a system
// account with a locked password then, for the home would hold its keys: pcpqa has a shell, and a home that only the
// tests of its package create.
func (a *audit) missingHome(user account) (string, error) {
	if !loginShell(user.shell) {
		return "", nil
	}

	if user.uid < a.accounts.uidMin {
		password, known := a.accounts.password(user)

		switch {
		case !known:
			return "", a.accounts.shadowErr
		case !unlocked(password):
			return "", nil
		}
	}

	return "its home " + user.home + " does not exist", nil
}

// sharesRoot tells whether user is a system account whose home is that of root, as Gentoo sets that of operator:
// only root can write it.
func (a *audit) sharesRoot(user account) bool {
	return user.uid < a.accounts.uidMin && slices.ContainsFunc(a.accounts.list, func(other account) bool {
		return other.uid == superuser && other.home == user.home
	})
}

// statFollowed describes name with its links followed within the system, as a login follows them.
func (a *audit) statFollowed(name string) (fs.FileInfo, error) {
	resolved, err := a.root.Realpath(name)
	if err != nil {
		return nil, err
	}

	return a.root.Lstat(resolved)
}

// sshFiles tells the SSH files of each home that ssh refuses, or that let someone else log in as the account: the
// directory .ssh and the authorized keys that others can write, and the private keys that others can read.
func (a *audit) sshFiles() finding {
	const name = "ssh-files"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	// Accounts may share a home, such as root and operator: its files may belong to any of them.
	owners := map[string][]uint32{}

	var homes []string

	for _, user := range a.accounts.list {
		if user.home == "" || user.home == noHome || removed(user) {
			continue
		}

		if _, known := owners[user.home]; !known {
			homes = append(homes, user.home)
		}

		owners[user.home] = append(owners[user.home], user.uid)
	}

	var problems []string

	unread := 0

	for _, home := range homes {
		listed, err := a.sshProblems(home, owners[home])
		if err != nil {
			unread++
		}

		problems = append(problems, listed...)
	}

	result := tally(name, "only their accounts can change the SSH files of the homes", "problem", "problems",
		"sshd refuses those keys while StrictModes is on", problems)
	if unread > 0 {
		return incomplete(result, cli.Plural(unread, "directory .ssh", "directories .ssh")+" could not be read")
	}

	return result
}

// sshProblems are those of the directory .ssh of home, whose accounts are owners, and why it could not be read. sshd
// follows the links of the directory and of the keys: those of their targets are the ones that count.
func (a *audit) sshProblems(home string, owners []uint32) ([]string, error) {
	dir := path.Join(home, ".ssh")

	info, err := a.statFollowed(dir)

	switch {
	// A home that is a file holds nothing.
	case fsroot.Absent(err):
		return nil, nil
	case err != nil:
		return nil, err
	case !info.IsDir():
		return nil, nil
	}

	public := pathRule{owners: owners, groups: nil, forbidden: writeBits}

	problems := []string{a.misfit(dir, info, public)}

	entries, err := a.root.ReadDir(dir)
	if err != nil {
		return slices.DeleteFunc(problems, func(problem string) bool { return problem == "" }), err
	}

	var readErr error

	for _, entry := range entries {
		rule, checked := sshFileRule(entry.Name(), public)
		if !checked {
			continue
		}

		file := path.Join(dir, entry.Name())

		info, err := a.statFollowed(file)
		switch {
		case err == nil && info.Mode().IsRegular():
			problems = append(problems, a.misfit(file, info, rule))
		case err != nil && !fsroot.Absent(err) && readErr == nil:
			readErr = err
		}
	}

	return slices.DeleteFunc(problems, func(problem string) bool { return problem == "" }), readErr
}

func sshFileRule(name string, public pathRule) (pathRule, bool) {
	switch {
	case name == "authorized_keys" || name == "authorized_keys2":
		return public, true
	case strings.HasPrefix(name, "id_") && !publicKey.MatchString(name):
		public.forbidden = keyBits

		return public, true
	default:
		return public, false
	}
}

// packagedAccounts compares the accounts and groups of the installed acct-user and acct-group packages with those
// of the system: the eclass sets their home, shell and groups when it installs them, and creates their home.
func (a *audit) packagedAccounts(ctx context.Context) finding {
	const name = "packaged-accounts"

	if a.accounts == nil {
		return a.noAccounts(name)
	}

	index, err := a.packageIndex(ctx)
	if err != nil {
		return unknown(name, err)
	}

	portage := a.database.Portage
	if portage == nil {
		return found(name, stateSkipped, "no database of Portage", "", nil)
	}

	var problems []string

	count, unreadHomes, unreadPackages := 0, 0, 0

	for position, neutral := range index.Packages() {
		category, _, _ := strings.Cut(neutral.Name, "/")
		if category != "acct-user" && category != "acct-group" {
			continue
		}

		pkg, err := vdb.FromNeutral(neutral)
		if err != nil {
			continue
		}

		problem, homeErr, pErr := a.checkPackagedAccount(category, portage, index, position, pkg)
		if homeErr != nil {
			unreadHomes++
		}

		if pErr != nil {
			unreadPackages++
		}

		count++

		problems = append(problems, problem...)
	}

	return packagedSummary(name, count, unreadHomes, unreadPackages, problems)
}

func (a *audit) checkPackagedAccount(
	category string, portage *vdb.DB, index *pkgdb.Index, position int, pkg vdb.Package,
) ([]string, error, error) {
	if category == "acct-user" {
		return a.packagedUser(portage, index, position, pkg)
	}

	problem, err := a.packagedGroup(portage, pkg)

	return problem, nil, err
}

func packagedSummary(name string, count, unreadHomes, unreadPackages int, problems []string) finding {
	result := tally(name, cli.Plural(count, "account package", "account packages")+" applied as installed",
		"problem", "problems", "emerge --oneshot the package to apply them again", problems)

	var unread []string
	if unreadHomes > 0 {
		unread = append(unread, cli.Plural(unreadHomes, "home", "homes")+" could not be read")
	}

	if unreadPackages > 0 {
		unread = append(unread, cli.Plural(unreadPackages, "package", "packages")+" could not be read")
	}

	if len(unread) > 0 {
		return incomplete(result, strings.Join(unread, "; "))
	}

	return result
}

// packagedUser are the differences between the account of the acct-user package pkg, at position in index, and
// that of the system, with errors when its home or package environment could not be read.
func (a *audit) packagedUser(
	portage *vdb.DB, index *pkgdb.Index, position int, pkg vdb.Package,
) ([]string, error, error) {
	env, err := portage.Environment(pkg, acctUserName, acctUserHome, acctUserShell, acctUserGroups,
		acctUserHomeOwner, acctUserHomePerms, acctUserNoModify)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	name := env[acctUserName]
	if name == "" {
		name = pkg.CPV.Name
	}

	user, found := a.accounts.byName(name)

	switch {
	case !found:
		return []string{name + ": no account, though " + pkg.CPV.String() + " is installed"}, nil, nil
	case removed(user):
		return []string{name + ": marked as removed, though " + pkg.CPV.String() + " is installed"}, nil, nil
	case env[acctUserNoModify] != "":
		// The eclass leaves such an account as it finds it.
		return nil, nil, nil
	}

	var problems []string

	for _, field := range []struct{ what, have, want string }{
		{"home", user.home, env[acctUserHome]}, {"shell", user.shell, env[acctUserShell]},
	} {
		if field.want != "" && field.want != "-1" && field.have != field.want {
			problems = append(problems, name+": "+field.what+" "+field.have+", "+pkg.CPV.String()+" sets "+field.want)
		}
	}

	problems = append(problems, a.packagedGroups(user, pkg, strings.Fields(env[acctUserGroups]))...)

	if env[acctUserHome] == user.home && user.home != noHome && user.home != "" {
		var home []string

		home, err = a.packagedHome(index, position, user, pkg, env)

		return append(problems, home...), err, nil
	}

	return problems, nil, nil
}

// packagedGroups are the differences between the groups of user and groups, those that pkg gives it: the first is
// its primary group.
func (a *audit) packagedGroups(user account, pkg vdb.Package, groups []string) []string {
	if len(groups) == 0 {
		return nil
	}

	var problems []string

	if primary := a.groupName(user.gid); primary != groups[0] {
		problems = append(problems, user.name+": primary group "+primary+", "+pkg.CPV.String()+" sets "+groups[0])
	}

	var missing []string

	for _, name := range groups[1:] {
		if !a.accounts.member(user.name, name) {
			missing = append(missing, name)
		}
	}

	if len(missing) > 0 {
		problems = append(problems, user.name+": not in "+strings.Join(missing, ", ")+", where "+pkg.CPV.String()+
			" puts it")
	}

	return problems
}

// packagedHome are the differences between the home of user and the one that pkg, at position in index, installs,
// that let someone else change it or read it: another owner than root, a group that can write it, and permissions
// for everyone else that the package does not give. A home that root owns instead, such as /var/www, is safer than
// one its service can write. Only a home that no other package records counts, for another package may give it
// other ones, as the services that share /var/spool/mail do.
func (a *audit) packagedHome(index *pkgdb.Index, position int, user account, pkg vdb.Package,
	env map[string]string,
) ([]string, error) {
	info, err := a.root.Lstat(user.home)

	switch {
	case fsroot.Absent(err):
		return []string{user.name + ": its home " + user.home + " does not exist, though " + pkg.CPV.String() +
			" installs it"}, nil
	case err != nil:
		return nil, err
	}

	owner, recorded := index.Lookup(pkgdb.Canonical(a.root, user.home))
	if !recorded || owner.Package != position || !info.IsDir() {
		return nil, nil
	}

	wantUser, wantGroup := a.homeOwner(user, env[acctUserHomeOwner])
	uid, gid := a.sys.owner(info)

	var problems []string

	if uid != superuser && a.userName(uid) != wantUser {
		problems = append(problems, "belongs to "+a.userName(uid)+", not "+wantUser)
	}

	if gid != superuser && info.Mode()&groupWrite != 0 && a.groupName(gid) != wantGroup {
		problems = append(problems, "its group "+a.groupName(gid)+" can write it, not "+cmp.Or(wantGroup, "?"))
	}

	perms, err := strconv.ParseUint(env[acctUserHomePerms], octalBase, 32)
	if extra := info.Mode().Perm() &^ fs.FileMode(perms) & othersBits; err == nil && extra != 0 {
		problems = append(problems, "mode "+octal(info.Mode())+": others can "+permissionWords(extra, true))
	}

	if len(problems) == 0 {
		return nil, nil
	}

	return []string{user.name + ": its home " + user.home + " " + strings.Join(problems, ", ") + ", unlike " +
		pkg.CPV.String()}, nil
}

// homeOwner is the user and group that own the home of user, by the "user:group" that the package sets, as the
// eclass reads it: without a group, or without either, the user's primary group, and without a user, user.
func (a *audit) homeOwner(user account, spec string) (string, string) {
	owner, group, hasGroup := strings.Cut(spec, ":")
	if owner == "" {
		owner = user.name
	}

	if hasGroup && group != "" {
		return owner, group
	}

	named, found := a.accounts.byName(owner)
	if !found {
		return owner, ""
	}

	return owner, a.groupName(named.gid)
}

// packagedGroup tells whether the group of the acct-group package pkg exists: the one its environment names, or
// the package's name.
func (a *audit) packagedGroup(portage *vdb.DB, pkg vdb.Package) ([]string, error) {
	env, err := portage.Environment(pkg, acctGroupName)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	name := env[acctGroupName]
	if name == "" {
		name = pkg.CPV.Name
	}

	if slices.ContainsFunc(a.accounts.groups, func(entry group) bool { return entry.name == name }) {
		return nil, nil
	}

	return []string{"group " + name + ": none, though " + pkg.CPV.String() + " is installed"}, nil
}
