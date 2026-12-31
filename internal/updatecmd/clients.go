package updatecmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/revdepcmd"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/eclean"
	"github.com/inode64/glus/portage/vdb"
)

// clientResult is how the update of a client ended.
type clientResult int

const (
	clientUpdated clientResult = iota
	clientFailed
	// clientBroken is a client that glus revdep does not find consistent, or cannot check, as one that no longer answers:
	// the clients after it would get the same packages.
	clientBroken
)

// destinationPattern is an SSH destination that rsync can take as host:path: a host name or an address, with a
// user.
var destinationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._%+-]*(@[A-Za-z0-9][A-Za-z0-9._-]*)?$`)

// updateClients installs the binary packages of this system on its clients, one after another. A client that
// fails does not stop the others, but one that glus revdep finds broken does: the next ones would get the same
// packages.
func (j *job) updateClients() int {
	set := j.set

	slot, found := j.gccSlot()
	if !found {
		return refused
	}

	var failed, left []string

	if j.runHook(beforeClients) != 0 {
		failed = append(failed, "before_clients")
	}

	for index, destination := range set.chosen {
		if j.run.isStopped() {
			return refused
		}

		result := j.updateClient(machine{destination: destination}, slot)
		if result == clientUpdated {
			continue
		}

		failed = append(failed, destination)

		if result == clientBroken {
			left = set.chosen[index+1:]

			break
		}
	}

	if len(failed) == 0 {
		// A plan runs nothing, so it updates nothing either.
		if !j.run.dryRun && !j.run.debug {
			j.run.info("Clients updated: " + strings.Join(set.chosen, " "))
		}

		return 0
	}

	j.clientsFailed, j.clientsLeft = failed, left
	j.run.error("Clients with errors: " + strings.Join(failed, " "))

	if len(left) > 0 {
		j.run.error("Not updated, as glus revdep did not find the client before consistent: " + strings.Join(left, " "))
	}

	return refused
}

// clientSummary tells the summary the clients with errors, and those that were left out after a broken one: its list of
// commands does not, as all of them are ssh.
func (j *job) clientSummary() []string {
	if len(j.clientsFailed) == 0 {
		return nil
	}

	lines := []string{"Clients with errors: " + strings.Join(j.clientsFailed, " ")}
	if len(j.clientsLeft) > 0 {
		lines = append(lines, "Clients not updated, as glus revdep did not find the one before them consistent: "+
			strings.Join(j.clientsLeft, " "))
	}

	for index, line := range lines {
		lines[index] = j.run.colors.paint(j.run.colors.red, line)
	}

	return lines
}

// updateClient installs the binary packages of this system on a client: with the configuration of this system,
// unless the client keeps its own, and the trees mounted from this system while it installs.
func (j *job) updateClient(host machine, slot string) clientResult {
	j.run.info("Updating client " + host.destination)

	if !j.configureClient(host) {
		return clientFailed
	}

	failed := j.clientHook(host, clientPrepare) != 0

	mounted, sermo, done := j.mountClient(host)
	if !done || j.clientHook(host, clientMounted) != 0 || !j.installToolchain(host, slot) {
		j.releaseClient(host, mounted, sermo)

		return clientFailed
	}

	if !j.installWorld(host) {
		failed = true
	}

	// After a world that failed too: --keep-going may have left something half done.
	sound := j.consistent(host)

	if !j.releaseClient(host, mounted, sermo) || j.clientHook(host, clientFinish) != 0 {
		failed = true
	}

	switch {
	case !sound:
		j.run.error(host.destination + ": glus revdep does not find it consistent")

		return clientBroken
	case failed:
		return clientFailed
	default:
		return clientUpdated
	}
}

// configureClient reaches the client, and gives it the Portage configuration of this system unless it keeps its
// own, and tells whether it is ready.
func (j *job) configureClient(host machine) bool {
	if _, status := j.read(host.argv("true"), 0); status != 0 {
		j.run.error(host.destination + ": unreachable over SSH")

		return false
	}

	keeps, known := j.keepsEtc(host)

	return known && (j.set.clientsEtc != yes || keeps || j.copyEtc(host) == 0)
}

// installWorld brings Portage and world up to date on the client, and removes what nothing needs when glus.yml
// says so, and tells whether all of it went.
func (j *job) installWorld(host machine) bool {
	updated := j.clientEmerge(host, "-u1K", "portage") == 0

	// depclean after a world that failed would remove what the packages left behind still use.
	if j.clientEmerge(host, "-uKDN", "world", "--complete-graph=y", "--keep-going") != 0 {
		return false
	}

	if j.set.clientsClean == yes &&
		j.removeUnused(host, emergeProgram, concat(j.baseArgs, []string{"--with-bdeps=n"})) != 0 {
		return false
	}

	return updated
}

// keepsEtc asks the client_keeps_etc hook whether the client keeps its own Portage configuration: it does when the
// hook succeeds, and takes that of this system when it exits with 1. The second value is false when the hook
// cannot tell. The hook only reads, so a pretend run asks it too; a plan shows it, and the copy after it.
func (j *job) keepsEtc(host machine) (bool, bool) {
	program, args, found := j.hookCommand(clientKeepsEtc)
	if !found {
		return false, true
	}

	hook := host.argv(program, args...)
	answer := 1

	status := j.run.command(commandFlags{pretendSafe: true, discard: false}, hook, func(out io.Writer) int {
		answer = j.run.exec(hook, nil, out, out)
		if answer == 1 {
			return 0
		}

		return answer
	})

	switch {
	case status != 0:
		j.run.error(host.destination + ": unable to tell whether it keeps its Portage configuration")

		return false, false
	case answer == 0:
		j.run.info(host.destination + ": keeps its own Portage configuration")

		return true, true
	default:
		return false, true
	}
}

// copyEtc copies the Portage configuration of this system to the client, but what the client keeps and the
// settings of glus, which hold the clients and the secrets of the notifications.
func (j *job) copyEtc(host machine) int {
	args := []string{"rsync", "-a", "-i", "--delete-during"}
	if j.set.pretend == yes {
		args = append(args, "-n")
	}

	args = append(args, "-e", strings.Join(concat([]string{sshProgram}, sshOptions()), " "),
		"--exclude=/"+confFile, "--exclude=/"+legacyConfFile)
	for _, path := range fields(j.set.clientsEtcExclude) {
		args = append(args, "--exclude="+path)
	}

	etc := filepath.Join(etcDir(j.set.vars), "portage")

	return j.run.pretendCommand(append(args, etc+"/", host.destination+":/etc/portage/"))
}

// mountClient mounts on the client the trees below Portage's that its fstab lists and are not mounted, and
// returns them with whether it uses Sermo.
func (j *job) mountClient(host machine) ([]string, bool, bool) {
	// Mount options can contain credentials. Only request the target and type.
	list, status := j.read(
		host.argv(
			"awk",
			`NF && $1 !~ /^#/ {if (NF < 3) exit 1; print "share", $2, $3, "defaults"}`,
			lostfiles.FstabFile,
		),
		0,
	)
	if status != 0 {
		j.run.error(host.destination + ": unable to read its fstab")

		return nil, false, false
	}

	entries, err := lostfiles.ParseFstab(list)
	if err != nil {
		j.run.error(host.destination + ": " + err.Error())

		return nil, false, false
	}

	targets := sharedTrees(entries)
	if len(targets) == 0 {
		return nil, false, true
	}

	sermo := j.on(host, "command", "-v", sermoctl)
	mounted, done := j.mountOn(host, targets, sermo)

	return mounted, sermo, done
}

// clientMount are trees mounted on a client, or on this system for the cutMount of a job.
type clientMount struct {
	host    machine
	mounted []string
	sermo   bool
}

// releaseClient unmounts what mountClient mounted, and tells whether all of it went. A signal refuses the unmounts:
// what it leaves mounted waits for the end of the run, which runs commands again.
func (j *job) releaseClient(host machine, mounted []string, sermo bool) bool {
	left := j.releaseOn(host, mounted, sermo)

	switch {
	case len(left) > 0 && j.run.isStopped():
		j.clientMounts = append(j.clientMounts, clientMount{host: host, mounted: left, sermo: sermo})
	case len(left) > 0:
		j.run.error(host.destination + ": still mounted: " + strings.Join(left, " "))

		for _, target := range left {
			j.unmountFailed = append(j.unmountFailed, host.destination+":"+target)
		}
	}

	return len(left) == 0
}

// installToolchain installs on the client the C library and the slot of GCC that this system builds with. The
// packages of this system ask for their versions of symbols (GLIBC_2.x, GLIBCXX_3.4.N of libstdc++), and nothing
// depends on them: world could install a program before them, or leave them out with --keep-going. The slot is
// enough: GCC puts the libraries of its newest slot first, whichever compiler the client selects.
func (j *job) installToolchain(host machine, slot string) bool {
	if j.clientEmerge(host, "-u1K", "--keep-going", "sys-libs/glibc", "sys-devel/gcc:"+slot) == 0 {
		return true
	}

	j.run.error(host.destination + ": without the C library and GCC " + slot + " that this host builds with, " +
		"nothing else is installed")

	return false
}

// clientEmerge runs emerge with args on the client, which installs binary packages only.
func (j *job) clientEmerge(host machine, args ...string) int {
	return j.run.pretendCommand(host.argv(emergeProgram, concat(j.baseArgs, j.pretendArgs, args)...))
}

// consistent tells whether glus revdep, which the client must have, finds every library that the files of the
// client link to. A plan, which runs nothing, has nothing to find.
func (j *job) consistent(host machine) bool {
	var report bytes.Buffer

	args := host.argv("glus", "revdep", "--list")
	status := j.run.command(commandFlags{pretendSafe: true, discard: false}, args, func(out io.Writer) int {
		both := io.MultiWriter(out, &report)

		return j.run.exec(args, nil, both, both)
	})

	return j.run.dryRun || j.run.debug || status == 0 && strings.Contains(report.String(), revdepcmd.Consistent)
}

// clientHook runs a hook of glus.yml on the client. The hooks change the client, so a pretend run skips them.
func (j *job) clientHook(host machine, name string) int {
	program, args, found := j.hookCommand(name)
	if !found {
		return 0
	}

	return j.run.command(commandFlags{}, host.argv(program, args...), nil)
}

// hookCommand is the program of a hook of glus.yml and its arguments; found is false when the hook is not set, or
// not valid, which validate reported.
func (j *job) hookCommand(name string) (string, []string, bool) {
	args, err := splitHook(j.set.vars[name])
	if err != nil || len(args) == 0 {
		return "", nil, false
	}

	return args[0], args[1:], true
}

// gccSlot is the slot of the GCC that this system builds with, from gcc-config -c.
func (j *job) gccSlot() (string, bool) {
	profile, status := j.run.output([]string{j.sys.gccConfig, "-c"}, j.run.errOut)
	if status != 0 {
		return "", false
	}

	slot := profile[strings.LastIndexByte(profile, '-')+1:]
	if slot == "" || strings.Trim(slot, "0123456789") != "" {
		j.run.error("Unable to tell the GCC that this host builds with: gcc-config -c gives \"" + profile + "\"")

		return "", false
	}

	return slot, true
}

// clientPackages are the packages, as category/name, that the clients of glus.yml have installed, every one of
// them, whichever the run updates. read is false when a client cannot tell.
func (j *job) clientPackages() ([]string, bool) {
	if j.clientsRead {
		return j.theirs, true
	}

	var theirs []string

	for _, destination := range fields(j.set.clients) {
		host := machine{destination: destination}

		// A category or a package may be a link to a directory elsewhere, which find follows with -L.
		list, status := j.read(
			host.argv("find", "-L", vdb.DatabaseDir+"/", "-mindepth", "2", "-maxdepth", "2", "-type", "d"), 0,
		)
		packages := installedIn(list)

		// Every client has packages: one that names none did not tell them. A plan asks no client.
		if status != 0 || len(packages) == 0 && !j.run.dryRun && !j.run.debug {
			j.run.error(destination + ": unable to tell its installed packages")

			return nil, false
		}

		theirs = append(theirs, packages...)
	}

	slices.Sort(theirs)
	j.theirs, j.clientsRead = slices.Compact(theirs), true

	return j.theirs, true
}

// installedIn are the packages, as category/name, of list, a directory of the installed-package database a line.
func installedIn(list string) []string {
	var packages []string

	for line := range strings.Lines(list) {
		cpv, err := parseInstalled(strings.TrimSpace(line))
		if err == nil {
			packages = append(packages, cpv.CP())
		}
	}

	return packages
}

// parseInstalled reads a directory of the installed-package database, as /var/db/pkg/category/name-version.
func parseInstalled(dir string) (atom.CPV, error) {
	category := filepath.Base(filepath.Dir(dir))

	return atom.ParsePF(category, filepath.Base(dir))
}

// cleanBinaries removes the binary packages that no installed version needs, but those of the packages that only
// the clients have: without them, there would be nothing to update or install them with.
func (j *job) cleanBinaries() int {
	if len(fields(j.set.clients)) == 0 {
		return j.eclean("packages")
	}

	theirs, read := j.clientPackages()
	if !read {
		j.run.error("Binary packages kept: the packages of every client are needed to keep theirs")

		return refused
	}

	// A plan reads no client.
	if len(theirs) == 0 {
		return j.eclean("packages")
	}

	exclusions, err := j.writeExclusions(theirs)
	if err != nil {
		j.run.error("Binary packages kept: " + err.Error())

		return refused
	}

	defer func() {
		removeErr := os.Remove(exclusions)
		if removeErr != nil {
			j.run.warn("Unable to remove " + exclusions + ": " + removeErr.Error())
		}
	}()

	return j.eclean("-e", exclusions, "packages")
}

// writeExclusions writes to a temporary file, which the caller removes, the exclusions that keep the binary packages
// of theirs, the packages of the clients, that this system does not have.
func (j *job) writeExclusions(theirs []string) (string, error) {
	ours, err := j.installedHere()
	if err != nil {
		return "", err
	}

	only := slices.DeleteFunc(slices.Clone(theirs), func(cp string) bool { return slices.Contains(ours, cp) })

	text, err := j.ecleanExclusions(only)
	if err != nil {
		return "", err
	}

	exclusions, err := os.CreateTemp("", "glus-eclean-*")
	if err != nil {
		return "", fmt.Errorf("exclusions: %w", err)
	}

	_, err = exclusions.WriteString(text)
	if closeErr := exclusions.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return "", errors.Join(fmt.Errorf("exclusions: %w", err), os.Remove(exclusions.Name()))
	}

	return exclusions.Name(), nil
}

// ecleanExclusions is the exclusion file of glus eclean packages that keeps the packages only: the exclusions of
// the system first, which glus eclean no longer reads with -e.
func (j *job) ecleanExclusions(only []string) (string, error) {
	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return "", fmt.Errorf("open the system: %w", err)
	}

	text, err := eclean.SystemExclusionText(root, "packages")
	if err != nil {
		return "", fmt.Errorf("read the exclusions: %w", err)
	}

	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}

	return text + strings.Join(append(only, ""), "\n"), nil
}

// installedHere are the packages, as category/name, that this system has installed.
func (j *job) installedHere() ([]string, error) {
	packages, err := installedPackages(j.sys.root)
	if err != nil {
		return nil, err
	}

	ours := make([]string, 0, len(packages))
	for _, pkg := range packages {
		ours = append(ours, pkg.CPV.CP())
	}

	slices.Sort(ours)

	return slices.Compact(ours), nil
}

// chooseClients are the clients that names choose, in the order of glus.yml, every one without names. A name
// chooses a client by its destination, without the user, by the first label of its host or as a regular
// expression that matches one of those whole, without telling case apart.
func chooseClients(clients, names []string) ([]string, []string) {
	if len(names) == 0 {
		return clients, nil
	}

	chosen := map[string]bool{}

	var problems []string

	for _, name := range names {
		pattern, err := regexp.Compile("(?i)^(?:" + name + ")$")

		matched := false

		for _, client := range clients {
			if choosesClient(name, pattern, err, client) {
				chosen[client], matched = true, true
			}
		}

		if !matched {
			problems = append(problems, name+": no client of GLUS_CLIENTS matches it ("+strings.Join(clients, " ")+")")
		}
	}

	return slices.DeleteFunc(slices.Clone(clients), func(client string) bool { return !chosen[client] }), problems
}

func choosesClient(name string, pattern *regexp.Regexp, patternErr error, client string) bool {
	_, hostName, found := strings.Cut(client, "@")
	if !found {
		hostName = client
	}

	short, _, _ := strings.Cut(hostName, ".")

	for _, candidate := range []string{client, hostName, short} {
		if strings.EqualFold(candidate, name) || patternErr == nil && pattern.MatchString(candidate) {
			return true
		}
	}

	return false
}

// read runs args as a command of the run, with their output in its log only, and returns that output. A plan
// shows them and runs nothing, so it reads nothing. empty is the status with which args tell that they found
// nothing, which is not a failure; 0 when there is none.
func (j *job) read(args []string, empty int) (string, int) {
	var out bytes.Buffer

	status := j.run.command(commandFlags{pretendSafe: true, discard: true}, args, func(log io.Writer) int {
		status := j.run.exec(args, nil, io.MultiWriter(log, &out), log)
		if empty != 0 && status == empty {
			return 0
		}

		return status
	})

	return strings.TrimRight(out.String(), "\n"), status
}
