package updatecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/stale"
	"github.com/inode64/glus/portage/atom"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/vdb"
)

const (
	preservedLibs   = "/var/lib/portage/preserved_libs_registry"
	defaultPkgdir   = "/var/cache/binpkgs"
	timeOfDayLayout = "2006-01-02 15:04"
)

// binaryExtensions are the files of binary packages: .gpkg.tar first, as it ends in .tar.
var binaryExtensions = []string{".gpkg.tar", ".tbz2", ".xpak"} //nolint:gochecknoglobals // Fixed.

// buildID is the build of a binary package that FEATURES=binpkg-multi-instance appends to its name.
var buildID = regexp.MustCompile(`-\d+$`)

func found(name, state, summary, hint string, items []string) finding {
	return finding{Name: name, State: state, Summary: summary, Hint: hint, Items: items}
}

// profile tells a deprecated profile, which Portage no longer updates: its deprecated file names the profile that
// replaces it.
func (d *doctor) profile() finding {
	const name = "profile"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	dir, err := portageconfig.ProfileDir(d.root)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
	}

	profile := dir
	if _, below, cut := strings.Cut(dir, "/profiles/"); cut {
		profile = below
	}

	content, err := d.root.ReadFile(path.Join(dir, "deprecated"))
	if errors.Is(err, fs.ErrNotExist) {
		return found(name, stateOK, profile, "", nil)
	}

	if err != nil {
		return found(name, stateUnknown, profile+": "+err.Error(), "", nil)
	}

	replacement, _, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")

	return found(name, stateAttention, profile+" is deprecated", "eselect profile set "+replacement, nil)
}

// tree tells how long ago the main repository was synced, as its metadata/timestamp.chk says.
func (d *doctor) tree(ctx context.Context) finding {
	const name = "tree"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	main := d.main
	if main == nil {
		return found(name, stateUnknown, d.mainProblem, "", nil)
	}

	stamp := path.Join(main.Location, "metadata", "timestamp.chk")

	content, err := d.root.ReadFile(stamp)
	if err != nil {
		return found(name, stateSkipped, "no "+stamp, "", nil)
	}

	line, _, _ := strings.Cut(string(content), "\n")

	synced, err := time.Parse(time.RFC1123Z, strings.TrimSpace(line))
	if err != nil {
		return found(name, stateUnknown, stamp+": "+err.Error(), "", nil)
	}

	// The time of the host, which its administrator reads.
	local := synced.Local() //nolint:gosmopolitan // Not a translation.

	summary := main.Name + " synced " + local.Format(timeOfDayLayout) + ", " + ago(time.Since(synced))
	if time.Since(synced) > staleAge {
		hint := "glus sync"

		// glus update does not sync a shared tree either.
		fsType, _ := runOutput(ctx, d.env, "findmnt", "--noheadings", "--output", "FSTYPE", "--first-only",
			"--target", main.Location)
		if networkFS(strings.TrimSpace(fsType)) {
			hint = "the host that shares it syncs it"
		}

		return found(name, stateAttention, summary, hint, nil)
	}

	return found(name, stateOK, summary, "", nil)
}

// lastUpdate tells how the last glus update ended, and when the last one succeeded.
func (d *doctor) lastUpdate() finding {
	const name = "update"

	runs, err := readRuns(d.logDir, d.locked)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
	}

	var last, success *runRecord

	for index := range runs {
		// A run in pretend mode, or of some packages, does not tell how up to date the system is.
		if runs[index].command == updateCommand && runs[index].state != stateRunning && !runs[index].partial {
			last = &runs[index]
			if last.state == "success" {
				success = last
			}
		}
	}

	if last == nil {
		return found(name, stateSkipped, "no run of glus update in "+d.logDir, "", nil)
	}

	if success == nil || last != success {
		return found(name, stateAttention, "the last one, started "+last.localTime()+", ended "+last.state+
			" (exit "+last.status+")", "glus logs update", nil)
	}

	switch {
	case time.Since(success.started) > staleAge:
		return found(name, stateAttention, "the last one started "+success.localTime()+", "+
			ago(time.Since(success.started)), "glus update", nil)
	default:
		return found(name, stateOK, "the last one succeeded, started "+success.localTime(), "", nil)
	}
}

// news tells the unread news of the configured repositories.
func (d *doctor) news() finding {
	unread := len(unreadNews(d.root))
	if unread == 0 {
		return found("news", stateOK, "none unread", "", nil)
	}

	return found("news", stateAttention, strconv.Itoa(unread)+" unread", "eselect news read", nil)
}

// etcUpdates tells the configuration files with updates that Portage set aside.
func (d *doctor) etcUpdates(ctx context.Context) finding {
	const name = "etc-update"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	if d.checker == nil {
		return found(name, stateUnknown, d.checkErr.Error(), "", nil)
	}

	cfg := d.checker.Config()

	updates, err := etcupdate.New(d.root, cfg.ConfigProtect(), cfg.ConfigProtectMask()).Find(ctx, nil)
	if err != nil && len(updates) == 0 {
		// Each directory that could not be read has its line.
		unread := strings.Split(err.Error(), "\n")

		return found(name, stateUnknown, cli.Plural(len(unread), "directory", "directories")+" could not be read",
			"run it as root", unread)
	}

	if len(updates) == 0 {
		return found(name, stateOK, "no configuration updates pending", "", nil)
	}

	files := make([]string, 0, len(updates))
	for _, item := range updates {
		files = append(files, item.Live)
	}

	return found(
		name,
		stateAttention,
		cli.Plural(len(files), "file", "files")+" with updates pending",
		"glus etc-update",
		files,
	)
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

	if err == nil {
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
			items = append(items, file+" ("+cpv+")")
		}
	}

	if len(items) == 0 {
		return found(name, stateOK, "none", "", nil)
	}

	slices.Sort(items)

	return found(name, stateAttention, cli.Plural(len(items), "file", "files")+" kept", "emerge @preserved-rebuild",
		items)
}

// merges tells the merges that stopped and left their directory in the package database: Portage removes one only
// when it merges that version again, and until then the files that it copied are no package's.
func (d *doctor) merges(ctx context.Context) finding {
	const name = "merges"

	database, err := vdb.Open(d.root)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
	}

	merges, err := database.Merges(ctx)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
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

		items = append(items, merge.CPV.String()+", left "+merge.Changed.Format(timeOfDayLayout)+"; "+installed)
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

// noEbuild tells the installed packages that no repository has any more: nothing updates them.
func (d *doctor) noEbuild(ctx context.Context) finding {
	const name = "no-ebuild"

	if d.away != "" {
		return notMounted(name, d.away)
	}

	if d.checker == nil {
		return found(name, stateUnknown, d.checkErr.Error(), "", nil)
	}

	results, err := d.checker.Check(ctx, nil, false)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
	}

	var items []string

	for _, result := range results {
		// Unread metadata may hide the ebuild.
		if result.NoEbuild && !result.Unread && result.Installed != nil {
			items = append(items, result.Installed.CPV.String())
		}
	}

	if len(items) == 0 {
		return found(name, stateOK, "every installed package has its ebuild", "", nil)
	}

	return found(
		name,
		stateAttention,
		cli.Plural(len(items), "package", "packages")+" without ebuild, which nothing updates",
		"replace or remove them",
		items,
	)
}

// binaryPackages tells the installed packages without a binary package, when the system makes them, for itself
// or for its clients: what --buildpkg-exclude leaves out does not count.
func (d *doctor) binaryPackages() finding {
	const name = "binpkgs"

	if !buildsPackages(d.portage["FEATURES"]) && d.set.clients == "" {
		return found(name, stateSkipped, "no binary packages made: no buildpkg in FEATURES, and no clients", "", nil)
	}

	if d.away != "" {
		return notMounted(name, d.away)
	}

	if d.checker == nil {
		return found(name, stateUnknown, d.checkErr.Error(), "", nil)
	}

	pkgdir := d.portage["PKGDIR"]
	if pkgdir == "" {
		pkgdir = filepath.Join(d.sys.root, defaultPkgdir)
	}

	// Shared on its own: below the mount point are no binary packages, or old ones.
	if tree := heldBy(d.unmounted, pkgdir); tree != "" {
		return notMounted(name, tree)
	}

	built, err := binaryCPVs(pkgdir)
	if err != nil {
		return found(name, stateUnknown, err.Error(), "", nil)
	}

	excluded := buildExclusions(d.portage["EMERGE_DEFAULT_OPTS"])

	var items []string

	for _, pkg := range d.checker.Installed() {
		match := atom.Match{CPV: pkg.CPV, Slot: pkg.Slot, Repo: pkg.Repo}
		if !built[pkg.CPV.String()] && !slices.ContainsFunc(excluded, func(dep atom.Dep) bool {
			return dep.Matches(match)
		}) {
			items = append(items, "="+pkg.CPV.String())
		}
	}

	if len(items) == 0 {
		return found(name, stateOK, "every installed package has its binary package in "+pkgdir, "", nil)
	}

	summary := cli.Plural(len(items), "package", "packages") + " without binary package in " + pkgdir

	return found(name, stateAttention, summary, "emerge --oneshot --buildpkg with them", items)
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

		for _, extension := range binaryExtensions {
			if stem, cut := strings.CutSuffix(entry.Name(), extension); cut {
				cpvs[category+"/"+stem] = true
				cpvs[category+"/"+buildID.ReplaceAllString(stem, "")] = true

				break
			}
		}

		return nil
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // WalkDir names the path.
	}

	return cpvs, nil
}

// buildExclusions are the atoms of --buildpkg-exclude in the options of emerge. emerge splits the options as the
// shell does, gives the option the one word that follows it, or the text after its "=", and splits that on blanks:
// several atoms are quoted, as in --buildpkg-exclude 'virtual/* sys-kernel/*-sources'. Unbalanced quotes stop
// emerge, which then excludes nothing.
func buildExclusions(options string) []atom.Dep {
	words, err := shellWords(options)
	if err != nil {
		return nil
	}

	var deps []atom.Dep

	for index, word := range words {
		value, attached := strings.CutPrefix(word, "--buildpkg-exclude=")
		if !attached {
			if word != "--buildpkg-exclude" || index+1 == len(words) {
				continue
			}

			value = words[index+1]
		}

		for name := range strings.FieldsSeq(value) {
			dep, err := atom.ParseDep(name, atom.DepOptions{Wildcards: true, Blockers: false})
			if err == nil {
				deps = append(deps, dep)
			}
		}
	}

	return deps
}

// restart tells the services and processes that run replaced files.
func (d *doctor) restart() finding {
	services, others := staleWords(d.sys.root)
	if len(services)+len(others) == 0 {
		return found("restart", stateOK, "no process runs replaced files", "", nil)
	}

	var summary string

	switch {
	case len(others) == 0:
		summary = cli.Plural(len(services), "service runs", "services run")
	case len(services) == 0:
		summary = cli.Plural(len(others), "process runs", "processes run")
	default:
		summary = cli.Plural(len(services), "service", "services") + " and " +
			cli.Plural(len(others), "other process", "other processes") + " run"
	}

	return found("restart", stateAttention, summary+" replaced files", "restart them",
		slices.Concat(services, others))
}

// kernel tells a newer kernel to boot, and a running kernel whose modules are gone.
func (d *doctor) kernel() finding {
	kernel := stale.ReadKernel(d.sys.root)
	if kernel.Running == "" {
		return found("kernel", stateUnknown, "the running kernel cannot be read", "", nil)
	}

	if lines := kernelSummary(kernel); len(lines) > 0 {
		return found("kernel", stateAttention, strings.Join(lines, "; "), "reboot", nil)
	}

	return found("kernel", stateOK, kernel.Running+" runs, the newest installed", "", nil)
}

// freeSpace tells the filesystems of the builds with less free space than min_free_gb.
func (d *doctor) freeSpace() finding {
	const name = "free-space"

	if d.set.minFreeGB == 0 {
		return found(name, stateSkipped, "min_free_gb is 0", "", nil)
	}

	free, low, problems := spaceOf(d.sys, d.portage, buildsPackages(d.portage["FEATURES"]), d.set.minFreeGB,
		d.unmounted)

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
