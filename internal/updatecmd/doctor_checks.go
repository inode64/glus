package updatecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/internal/stale"
	"github.com/inode64/glus/pkgdb"
	"github.com/inode64/glus/portage/atom"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/eclean"
	"github.com/inode64/glus/portage/update"
	"github.com/inode64/glus/portage/vdb"
)

const (
	preservedLibs = "/var/lib/portage/preserved_libs_registry"
	// timestampFile is the file of a repository that tells when it was synced.
	timestampFile = "metadata/timestamp.chk"
	// noSettings is the summary of a check that needs the variables of Portage, which could not be read.
	noSettings = "could not read Portage settings"
)

func found(name, state, summary, hint string, items []string) finding {
	return finding{Name: name, State: state, Summary: summary, Hint: hint, Items: items}
}

// unknown is the finding of a check that err kept from an answer.
func unknown(name string, err error) finding {
	return found(name, stateUnknown, err.Error(), "", nil)
}

func (d *doctor) updateHooks() finding {
	search := searchPath(d.env)
	exists := func(name string) bool { return commandExists(name, search) }

	var invalidHooks []string

	configured := false

	for _, hook := range d.set.hooks() {
		value := d.set.vars[hook]
		if value == "" || d.debian && slices.Contains(clientHooks(), hook) {
			continue
		}

		configured = true

		// A parse error can include the whole command, including private arguments.
		if validHook(hook, value, exists) != "" {
			invalidHooks = append(invalidHooks, hookKey(hook))
		}
	}

	if !configured {
		return found(hooksKey, stateSkipped, "no update hooks configured", "", nil)
	}

	if len(invalidHooks) != 0 {
		return found(hooksKey, stateAttention, "glus update rejects "+cli.Plural(len(invalidHooks), "hook", "hooks"),
			"glus update --plan", invalidHooks)
	}

	return found(hooksKey, stateOK, "update hooks passed validation", "", nil)
}

// foreignKernel is the finding of a check of the kernel in a container.
func foreignKernel(name string) finding {
	return found(name, stateSkipped, "a container runs the kernel of its host", "", nil)
}

// unready is the finding of a check that needs the Portage tree and its packages, and whether the check must stop
// at it: the tree is not mounted, or the packages could not be read.
func (d *doctor) unready(name string) (finding, bool) {
	if d.away != "" {
		return notMounted(name, d.away), true
	}

	if d.checker == nil {
		return unknown(name, d.checkErr), true
	}

	return finding{}, false
}

// profile tells a deprecated profile, which Portage no longer updates: its deprecated file names the profile that
// replaces it. As Portage, it looks too at those that a profile of the administrator, or of an overlay, inherits.
func (d *doctor) profile() finding {
	const name = "profile"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	dir, err := portageconfig.ProfileDir(d.root)
	if err != nil {
		return unknown(name, err)
	}

	profile := portageconfig.ProfileName(dir)
	// The last one that Portage looks at is make.profile, whatever holds it.
	entries := []string{dir}

	if d.checker != nil {
		entries = append(d.checker.Config().EntryProfiles(), dir)
	}

	for _, entry := range entries {
		content, err := d.root.ReadFile(path.Join(entry, "deprecated"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return found(name, stateUnknown, profile+": "+err.Error(), "", nil)
		}

		replacement, _, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
		if entry != dir {
			return found(name, stateAttention, profile+" inherits "+portageconfig.ProfileName(entry)+
				", which is deprecated", "inherit "+replacement+" instead", nil)
		}

		return found(name, stateAttention, profile+" is deprecated", "eselect profile set "+replacement, nil)
	}

	return found(name, stateOK, profile, "", nil)
}

// tree tells how long ago the main repository was synced, as its metadata/timestamp.chk says.
func (d *doctor) tree() finding {
	const name = "tree"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	main := d.main
	if main == nil {
		return found(name, stateUnknown, d.mainProblem, "", nil)
	}

	stamp := path.Join(main.Location, timestampFile)

	content, err := d.root.ReadFile(stamp)
	if errors.Is(err, fs.ErrNotExist) {
		return found(name, stateSkipped, "no "+stamp, "", nil)
	}

	if err != nil {
		return unknown(name, err)
	}

	synced, err := syncTime(content)
	if err != nil {
		return found(name, stateUnknown, stamp+": "+err.Error(), "", nil)
	}

	// The time of the host, which its administrator reads.
	local := synced.Local() //nolint:gosmopolitan // Not a translation.

	summary := main.Name + " synced " + local.Format(cli.DateForm) + ", " + ago(time.Since(synced))
	if time.Since(synced) > staleAge {
		hint := syncHint

		// glus update does not sync a shared tree either.
		fsType, err := treeType(d.root, d.sys.mountInfo, main.Location, nil)
		if err != nil {
			return found(name, stateUnknown, err.Error(), "", nil)
		}

		if networkFS(fsType) {
			hint = "the host that shares it syncs it"
		}

		return found(name, stateAttention, summary, hint, nil)
	}

	return found(name, stateOK, summary, "", nil)
}

// syncTime is when a repository was synced, as content, its timestampFile, says.
func syncTime(content []byte) (time.Time, error) {
	line, _, _ := strings.Cut(string(content), "\n")

	synced, err := time.Parse(time.RFC1123Z, strings.TrimSpace(line))
	if err != nil {
		return time.Time{}, err //nolint:wrapcheck // The callers name the file.
	}

	return synced, nil
}

func (d *doctor) runs() ([]runRecord, error) {
	// Without the lock, a run in progress would count as one that was killed.
	if d.lockErr != nil {
		return nil, d.lockErr
	}

	return readRuns(d.logDir, d.locked)
}

// lastUpdate tells how the last glus update ended, and when the last one succeeded, or when emerge updated the system
// after it: some systems are updated by hand, or by the host that builds their packages.
func (d *doctor) lastUpdate() finding {
	const name = "update"

	runs, err := d.runs()
	if err != nil {
		return unknown(name, err)
	}

	last, success := lastRuns(runs, updateCommand)
	if last != nil && last.problem != nil {
		return unknown(name, last.problem)
	}

	if updated, found := d.emergeUpdate(last); found {
		return updated
	}

	if last == nil {
		return found(name, stateSkipped, "no run of glus update in "+d.logDir, "", nil)
	}

	if last != success {
		return found(name, stateAttention, "the last one, started "+last.localTime()+", ended "+last.state+
			" (exit "+last.status+")", logsCommand+" "+updateCommand, nil)
	}

	switch {
	case time.Since(last.started) > staleAge:
		return found(name, stateAttention, "the last one started "+last.localTime()+", "+
			ago(time.Since(last.started)), updateHint, nil)
	default:
		return found(name, stateOK, "the last one succeeded, started "+last.localTime(), "", nil)
	}
}

// lastRuns are the last run of command that ended and the last one that may have succeeded, or nil.
// An unreadable summary can hide a more recent success. Pretend and partial runs do not count.
func lastRuns(runs []runRecord, command string) (*runRecord, *runRecord) {
	var last *runRecord

	for index := range slices.Backward(runs) {
		run := &runs[index]
		if run.command != command || run.state == stateRunning || run.partial {
			continue
		}

		if last == nil {
			last = run
		}

		if run.problem != nil || run.state == "success" {
			return last, run
		}
	}

	return last, nil
}

// emergeUpdate tells when emerge updated the system after last, the last glus update or nil, and whether it did.
func (d *doctor) emergeUpdate(last *runRecord) (finding, bool) {
	const name = "update"

	if d.debian {
		return finding{}, false
	}

	updated, err := historycmd.LastUpdate(d.root)

	switch {
	case err != nil && last == nil:
		return unknown(name, err), true
	case err != nil || updated.IsZero() || last != nil && !updated.After(last.ended()):
		return finding{}, false
	}

	since := time.Since(updated)
	when := "with emerge, started " + localTime(updated) + ", " + ago(since)

	if since <= staleAge {
		return found(name, stateOK, "the last one succeeded, "+when, "", nil), true
	}

	// Without a run of glus update, another way updates this system.
	hint := ""
	if last != nil {
		hint = updateHint
	}

	return found(name, stateAttention, "the last one, "+when, hint, nil), true
}

// news tells the unread news of the configured repositories.
func (d *doctor) news() finding {
	const name = "news"

	news := unreadNews(d.root)

	switch {
	case len(news.items) > 0:
		return found(name, stateAttention, strconv.Itoa(len(news.items))+" unread", "eselect news read", nil)
	case news.problem != nil:
		return unknown(name, news.problem)
	default:
		return found(name, stateOK, "none unread", "", nil)
	}
}

// etcUpdates tells the configuration files with updates that Portage set aside.
func (d *doctor) etcUpdates(ctx context.Context) finding {
	const name = "etc-update"

	if result, unready := d.unready(name); unready {
		return result
	}

	cfg := d.checker.Config()

	return pendingUpdates(ctx, name, etcupdate.New(d.root, cfg.ConfigProtect(), cfg.ConfigProtectMask()))
}

// pendingUpdates tells the configuration files with the updates that updater finds.
func pendingUpdates(ctx context.Context, name string, updater *etcupdate.Updater) finding {
	updates, err := updater.Find(ctx, nil)
	if err != nil && len(updates) == 0 {
		// Each directory that could not be read has its line.
		unread := strings.Split(err.Error(), "\n")

		return found(name, stateUnknown, cli.Plural(len(unread), "directory", "directories")+" could not be read",
			asRoot, unread)
	}

	files := make([]string, 0, len(updates))
	for _, item := range updates {
		files = append(files, item.Live)
	}

	return tally(name, "no configuration updates pending", "file with updates pending", "files with updates pending",
		"glus etc-update", files)
}

// preservedLibs tells the libraries that Portage keeps after their package replaced them, for the programs that
// still link them.
func (d *doctor) preservedLibs() finding {
	const name = "preserved-libs"

	content, err := d.root.ReadFile(preservedLibs)
	if errors.Is(err, fs.ErrNotExist) {
		return found(name, stateOK, "none", "", nil)
	}

	// Each package as "category/name:slot", with its version, its counter and the files kept.
	var registry map[string][]json.RawMessage

	// Portage takes an empty file, which its lock leaves, for a registry without entries.
	if err == nil && len(content) > 0 {
		err = json.Unmarshal(content, &registry)
	}

	if err != nil {
		return found(name, stateUnknown, preservedLibs+": "+err.Error(), "", nil)
	}

	var items []string

	for _, entry := range registry {
		var (
			cpv   string
			files []string
		)

		if len(entry) < 3 || json.Unmarshal(entry[0], &cpv) != nil || json.Unmarshal(entry[2], &files) != nil {
			continue
		}

		for _, file := range files {
			// Portage forgets a file that is gone the next time that it reads the registry.
			_, err := d.root.Stat(file)
			if !fsroot.Absent(err) {
				items = append(items, file+" ("+cpv+")")
			}
		}
	}

	slices.Sort(items)

	return tally(name, "none", "file kept", "files kept", "emerge @preserved-rebuild", items)
}

// merges tells the merges that stopped and left their directory in the package database: Portage removes one only
// when it merges that version again, and until then the files that it copied are no package's.
func (d *doctor) merges(ctx context.Context) finding {
	const name = "merges"

	database, err := vdb.Open(d.root)
	if err != nil {
		return unknown(name, err)
	}

	merges, err := database.Merges(ctx)
	if err != nil {
		return unknown(name, err)
	}

	var items []string

	for _, merge := range merges {
		if !merge.Interrupted {
			continue
		}

		installed := "not installed"
		if len(merge.Installed) > 0 {
			installed = strings.Join(merge.Installed, ", ") + " installed"
		}

		items = append(items, merge.CPV.String()+", left "+merge.Changed.Format(cli.DateForm)+"; "+installed)
	}

	switch {
	case len(items) > 0:
		return found(name, stateAttention, cli.Plural(len(items), "merge", "merges")+" interrupted",
			"emerge again those wanted, and remove the others with glus lostfiles --interactive /var/db/pkg",
			items)
	case len(merges) > 0:
		return found(name, stateOK, cli.Plural(len(merges), "merge", "merges")+" in progress", "", nil)
	default:
		return found(name, stateOK, "none interrupted", "", nil)
	}
}

// Both findings need the same comparison, including the same view of the repositories.
func (d *doctor) packageChecks(ctx context.Context) []finding {
	const missing, masks = "no-ebuild", "masked"

	if result, unready := d.unready(missing); unready {
		other := result
		other.Name = masks

		return []finding{result, other}
	}

	results, err := d.checker.Check(ctx, nil, false)
	if err != nil {
		return []finding{unknown(missing, err), unknown(masks, err)}
	}

	return []finding{d.noEbuild(missing, results), masked(masks, results)}
}

// noEbuild tells the installed packages that no repository has any more: nothing updates them. The sources of a kernel
// in use are left out: the tree drops them within weeks, and external modules need them until another kernel runs.
func (d *doctor) noEbuild(name string, results []update.Result) finding {
	gone, unread := missingEbuilds(results)
	items, unreadErr := d.withoutKernelSources(gone)

	metadata := "the metadata of the ebuilds of " + cli.Plural(len(unread), "package", "packages") +
		" could not be read"

	switch {
	case len(items) == 0 && len(unread) > 0:
		if unreadErr != nil {
			metadata += "; " + unreadErr.Error()
		}

		return found(name, stateUnknown, metadata, "", unread)
	case len(items) == 0 && unreadErr != nil:
		return unknown(name, unreadErr)
	case len(items) == 0 && len(gone) > 0:
		return found(name, stateOK, "only the sources of the running kernel or of the newest one have none", "", nil)
	}

	result := tally(name, "every installed package has its ebuild", "package without ebuild, which nothing updates",
		"packages without ebuild, which nothing updates", "replace or remove them", items)
	if len(unread) > 0 {
		result = incomplete(result, metadata+": "+unread[0])
	}

	if len(unread) > 0 || errors.Is(unreadErr, vdb.ErrMalformed) {
		result.Hint = "replace or remove only the listed packages"
	}

	if unreadErr != nil {
		return incomplete(result, "whether a kernel in use needs them could not be told: "+unreadErr.Error())
	}

	return result
}

func missingEbuilds(results []update.Result) ([]vdb.Package, []string) {
	var (
		gone   []vdb.Package
		unread []string
	)

	for _, result := range results {
		switch {
		case !result.NoEbuild || result.Installed == nil:
		// Unread metadata may hide the ebuild.
		case result.Unread:
			unread = append(unread, result.Installed.CPV.String())
		default:
			gone = append(gone, *result.Installed)
		}
	}

	return gone, unread
}

// withoutKernelSources are the names of packages, but for those that installed the source tree of the running kernel or
// of the newest one, which the next boot starts. An error comes with those that the kernels which could be read leave,
// as when only root enters /boot: they have no ebuild all the same.
func (d *doctor) withoutKernelSources(packages []vdb.Package) ([]string, error) {
	if len(packages) == 0 {
		return nil, nil
	}

	kernel := stale.ReadKernel(d.sys.root)
	list, unread := kernels.Find(d.root)

	var trees []string

	for _, item := range list {
		if item.Sources != "" && (item.Release == kernel.Running || item.Release == kernel.Newest) {
			trees = append(trees, item.Sources)
		}
	}

	database, err := vdb.Open(d.root)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, pkg := range packages {
		used := false

		skipped, err := database.Contents(pkg, func(entry pkgdb.Entry) error {
			// Only the tree itself: the sources of a kernel are tens of thousands of files.
			parent, name := path.Split(entry.Path)
			used = used || path.Clean(parent) == kernels.SourcesDir &&
				slices.Contains(trees, path.Join(d.root.RealDir(parent), name))

			return nil
		})
		switch {
		case err != nil:
			return nil, err
		case used:
			continue
		case skipped == 0:
			names = append(names, pkg.CPV.String())
		case unread == nil:
			// A damaged record may hide the path of a source tree that is still needed.
			unread = fmt.Errorf("%s: %w", pkg.CPV.String(), vdb.ErrMalformed)
		}
	}

	return names, unread
}

// masked tells the installed packages that a package.mask masks, as the repository does with those it is about to
// remove: emerge installs them no more, and replaces them where another version is visible. A package without
// ebuild is left to no-ebuild.
func masked(name string, results []update.Result) finding {
	var items []string

	for _, result := range results {
		if result.Installed == nil || result.NoEbuild {
			continue
		}

		for _, mask := range result.InstalledMasks {
			if mask.Kind == portageconfig.MaskPackage {
				items = append(items, "="+result.Installed.CPV.String()+" "+mask.Detail+maskedEnd(result))
			}
		}
	}

	return tally(name, "no installed package is masked by a package.mask",
		"installed package masked by a package.mask", "installed packages masked by a package.mask",
		"glus emerge -v tells why; replace or remove those that no version replaces", items)
}

// maskedEnd tells what emerge would do with the masked package of result, unless unread metadata may hide it.
func maskedEnd(result update.Result) string {
	switch {
	case result.Unread:
		return ""
	case result.Best == nil:
		return ": no version replaces it"
	default:
		return ": emerge installs " + result.Best.CPV.String()
	}
}

// binaryPackages tells the installed packages without a binary package, when the system makes them, for itself
// or for its clients: what --buildpkg-exclude leaves out does not count.
func (d *doctor) binaryPackages() finding {
	const name = "binpkgs"

	if d.portage == nil {
		return found(name, stateUnknown, noSettings, "", nil)
	}

	builds := buildsPackages(d.portage[featuresVar]) || d.set.clients != ""
	if !builds && d.set.binary == no {
		return found(name, stateSkipped,
			"no binary packages made or used: no buildpkg in FEATURES, no clients, and binary is false", "", nil)
	}

	if result, unready := d.unready(name); unready {
		return result
	}

	pkgdir := d.portage[pkgdirVar]
	if pkgdir == "" {
		pkgdir = filepath.Join(d.sys.root, defaultPkgdir)
	}

	// Shared on its own: below the mount point are no binary packages, or old ones.
	if tree := heldBy(d.unmounted, pkgdir); tree != "" {
		return notMounted(name, tree)
	}

	// As glus update, binary: auto uses the binary packages when PKGDIR has its index.
	if !builds && (d.set.binary == auto || d.set.binary == autoOnly) && !packagesIndexed(pkgdir) {
		return found(name, stateSkipped, "binary is "+d.set.binary+", and "+pkgdir+" has no index", "", nil)
	}

	built, err := binaryCPVs(pkgdir)
	if err != nil {
		return unknown(name, err)
	}

	// A host that only installs them builds itself what --usepkg-exclude leaves out.
	option, hint := "--buildpkg-exclude", "emerge --oneshot --buildpkg with them"
	if !builds {
		option, hint = "--usepkg-exclude", "the host that makes the binary packages builds them"
	}

	items := d.withoutBinary(built, emergeExclusions(d.portage[emergeOptsVar], option))

	return tally(name, "every installed package has its binary package in "+pkgdir,
		"package without binary package in "+pkgdir, "packages without binary package in "+pkgdir, hint, items)
}

// withoutBinary names the installed packages without a binary package among built that no atom of excluded
// matches, each with the versions that have one.
func (d *doctor) withoutBinary(built map[string]bool, excluded []atom.Dep) []string {
	versions := binaryVersions(built)

	var items []string

	for _, pkg := range d.checker.Installed() {
		match := pkg.Match()
		if built[pkg.CPV.String()] || slices.ContainsFunc(excluded, func(dep atom.Dep) bool {
			return dep.Matches(match)
		}) {
			continue
		}

		item := "=" + pkg.CPV.String()
		if others := versions[pkg.CPV.CP()]; len(others) > 0 {
			item += " (binary packages of " + strings.Join(others, ", ") + ")"
		}

		items = append(items, item)
	}

	return items
}

// binaryVersions are the versions of the binary packages of each package, as category/name, oldest first.
func binaryVersions(built map[string]bool) map[string][]string {
	byCP := map[string][]atom.CPV{}

	for name := range built {
		// The names with the build of binpkg-multi-instance parse as other packages, which nothing asks for.
		cpv, err := atom.ParseCPV(name)
		if err == nil {
			byCP[cpv.CP()] = append(byCP[cpv.CP()], cpv)
		}
	}

	versions := make(map[string][]string, len(byCP))

	for cp, cpvs := range byCP {
		slices.SortFunc(cpvs, atom.CPV.Compare)

		for _, cpv := range cpvs {
			versions[cp] = append(versions[cp], cpv.VR())
		}
	}

	return versions
}

// binaryCPVs are the versions of the binary packages in pkgdir, as category/name-version: in category/, or in
// category/name/ with their build, as FEATURES=binpkg-multi-instance keeps them.
func binaryCPVs(pkgdir string) (map[string]bool, error) {
	cpvs := map[string]bool{}

	// Portage follows a PKGDIR that is a link, as to another disk; WalkDir does not follow the one it starts from.
	pkgdir, err := filepath.EvalSymlinks(pkgdir)
	if err != nil {
		return nil, fmt.Errorf("PKGDIR: %w", err)
	}

	err = filepath.WalkDir(pkgdir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		relative, _ := filepath.Rel(pkgdir, file) //nolint:errcheck // file is below pkgdir.

		category, _, nested := strings.Cut(relative, string(filepath.Separator))
		if !nested {
			return nil
		}

		if stem, binary := eclean.BinaryStem(entry.Name()); binary {
			cpvs[category+"/"+stem] = true
			cpvs[category+"/"+atom.WithoutBuildID(stem)] = true
		}

		return nil
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // WalkDir names the path.
	}

	return cpvs, nil
}

// emergeExclusions are the atoms of the option, such as --buildpkg-exclude, in the options of emerge. emerge splits
// the options as the shell does, gives the option the one word that follows it, or the text after its "=", and
// splits that on blanks: several atoms are quoted, as in --buildpkg-exclude 'virtual/* sys-kernel/*-sources'.
// Unbalanced quotes stop emerge, which then excludes nothing.
func emergeExclusions(options, option string) []atom.Dep {
	words, err := shellWords(options)
	if err != nil {
		return nil
	}

	var deps []atom.Dep

	for index, word := range words {
		value, attached := strings.CutPrefix(word, option+"=")
		if !attached {
			if word != option || index+1 == len(words) {
				continue
			}

			value = words[index+1]
		}

		deps = append(deps, wildcardAtoms(value)...)
	}

	return deps
}

// wildcardAtoms are the atoms of value, which may have wildcards as those that emerge takes to exclude packages;
// what is not an atom is left out.
func wildcardAtoms(value string) []atom.Dep {
	var deps []atom.Dep

	for name := range strings.FieldsSeq(value) {
		dep, err := atom.ParseDep(name, atom.DepOptions{Wildcards: true, Blockers: false})
		if err == nil {
			deps = append(deps, dep)
		}
	}

	return deps
}

// restart tells the services and processes that run replaced files.
func (d *doctor) restart() finding {
	const name = "restart"

	unread, err := stale.Unreadable(d.sys.root)
	if err != nil {
		return unknown(name, err)
	}

	services, others, count := staleWords(d.sys.root)

	result := found(name, stateOK, "no process runs replaced files", "", nil)
	if len(services)+count > 0 {
		result = staleFinding(name, services, others, count)
	}

	if unread > 0 {
		return incomplete(result, cli.Plural(unread, "process", "processes")+" could not be read")
	}

	return result
}

// staleFinding is the finding of the services and the other processes that run replaced files, by their words, with the
// count of these processes.
func staleFinding(name string, services, others []string, count int) finding {
	var summary string

	switch {
	case count == 0:
		summary = cli.Plural(len(services), "service runs", "services run")
	case len(services) == 0:
		summary = cli.Plural(count, "process runs", "processes run")
	default:
		summary = cli.Plural(len(services), "service", "services") + " and " +
			cli.Plural(count, "other process", "other processes") + " run"
	}

	return found(name, stateAttention, summary+" replaced files", "restart them",
		slices.Concat(services, others))
}

// kernel tells a newer kernel to boot, a running kernel whose modules are gone, and on Debian and Ubuntu, the
// reboot that packages ask for.
func (d *doctor) kernel() finding {
	const name = "kernel"

	var required []string
	if d.debian {
		required = rebootRequired(d.root)
	}

	// A container runs the kernel of its host: only the reboot that its packages ask for, a restart, is its own.
	if distro.Container(d.root) {
		if len(required) > 0 {
			return found(name, stateAttention, strings.Join(required, "; "), "restart the container", nil)
		}

		return foreignKernel(name)
	}

	kernel := stale.ReadKernel(d.sys.root)
	if kernel.Running == "" {
		return found(name, stateUnknown, "the running kernel cannot be read", "", nil)
	}

	if lines := append(kernelSummary(kernel), required...); len(lines) > 0 {
		return found(name, stateAttention, strings.Join(lines, "; "), "reboot", nil)
	}

	return found(name, stateOK, kernel.Running+" runs, the newest installed", "", nil)
}

// modules tells the packages that built kernel modules out of the kernel's tree and hold none for the newest
// kernel: it would boot without them.
func (d *doctor) modules(ctx context.Context) finding {
	const name = "modules"

	if distro.Container(d.root) {
		return foreignKernel(name)
	}

	database, err := vdb.Open(d.root)
	if err != nil {
		return unknown(name, err)
	}

	list, err := kernels.ExternalModules(ctx, d.root, database)
	if err != nil {
		return unknown(name, err)
	}

	kernel := stale.ReadKernel(d.sys.root)

	switch {
	case len(list) == 0:
		return found(name, stateOK, "no package builds kernel modules", "", nil)
	case kernel.Newest == "":
		return found(name, stateUnknown, "the newest kernel cannot be told", "", nil)
	}

	hint := "emerge @module-rebuild"
	if kernel.Pending() {
		hint += " before the reboot"
	}

	var lacking []string
	for _, item := range kernels.Lacking(list, kernel.Newest) {
		lacking = append(lacking, item.String())
	}

	return tally(name, cli.Plural(len(list), "package builds", "packages build")+" kernel modules for "+kernel.Newest,
		"package without the modules of "+kernel.Newest, "packages without the modules of "+kernel.Newest, hint,
		lacking)
}

// freeSpace tells the filesystems of the builds with less free space than min_free_gb.
func (d *doctor) freeSpace() finding {
	const name = "free-space"

	if d.set.minFreeGB == 0 {
		return found(name, stateSkipped, "min_free_gb is 0", "", nil)
	}

	if d.portage == nil && !d.debian {
		return found(name, stateUnknown, noSettings, "", nil)
	}

	dirs, packages := buildDirs(), buildsPackages(d.portage[featuresVar])
	if d.debian {
		dirs = aptDirs()
	}

	free, low, problems := spaceOf(d.sys, dirs, d.portage, packages, d.set.minFreeGB, d.unmounted)

	switch {
	case len(low) > 0:
		return found(name, stateAttention, "below min_free_gb, "+strconv.Itoa(d.set.minFreeGB)+" GiB",
			"free some space", low)
	case len(problems) > 0:
		return found(name, stateUnknown, strings.Join(problems, "; "), "", nil)
	default:
		return found(name, stateOK, strings.Join(free, ", "), "", nil)
	}
}
