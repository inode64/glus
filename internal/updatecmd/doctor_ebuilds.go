package updatecmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/parallel"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/repo"
)

var errNoBuildUser = errors.New("missing build account")

// Root can read an ebuild that a build running with userpriv cannot.
type buildUser struct {
	groups map[uint32]bool
	name   string
	uid    uint32
}

func (d *doctor) buildUser() (buildUser, error) {
	const defaultName = "portage"

	passwd, err := d.root.ReadFile(passwdFile)
	if err != nil {
		return buildUser{}, err
	}

	groups, err := d.root.ReadFile(groupFile)
	if err != nil {
		return buildUser{}, err
	}

	name := cmp.Or(d.portage["PORTAGE_USERNAME"], defaultName)
	groupName := cmp.Or(d.portage["PORTAGE_GRPNAME"], defaultName)
	ignore := func(int, string) {}

	for _, user := range parsePasswd(string(passwd), ignore) {
		if user.name != name {
			continue
		}

		ids := map[uint32]bool{user.gid: true}

		for _, entry := range parseGroups(string(groups), ignore) {
			if entry.name == groupName || slices.Contains(entry.members, name) {
				ids[entry.gid] = true
			}
		}

		return buildUser{groups: ids, name: name, uid: user.uid}, nil
	}

	return buildUser{}, fmt.Errorf("%w: %s in %s", errNoBuildUser, name, passwdFile)
}

// The owner bits take precedence even when the group or others have more access.
func (user buildUser) denied(sys *system, name string, info fs.FileInfo) string {
	uid, gid := sys.owner(info)
	bits := info.Mode().Perm()

	switch {
	case uid == user.uid:
		bits >>= groupShift + groupShift
	case user.groups[gid]:
		bits >>= groupShift
	}

	need, action := fs.FileMode(readBit), "read"
	if info.IsDir() {
		need, action = runBit, "enter"
	}

	if bits&need != 0 || user.uid == superuser {
		return ""
	}

	return name + " (mode " + octal(info.Mode()) + "): " + user.name + " cannot " + action
}

type ebuildScan struct {
	denied, unread []string
	files          int
}

func (d *doctor) ebuildPermissions(ctx context.Context) finding {
	const name = "ebuild-permissions"

	if d.portage == nil {
		return found(name, stateUnknown, "could not read Portage settings", "", nil)
	}

	if !slices.Contains(strings.Fields(d.portage[featuresVar]), "userpriv") {
		return found(name, stateSkipped, "root builds: no userpriv in FEATURES", "", nil)
	}

	locations, err := repo.Locations(d.root, d.portage)
	if err != nil {
		return unknown(name, err)
	}

	if len(locations) == 0 {
		return unknown(name, repo.ErrNoRepositories)
	}

	var away string

	locations = slices.DeleteFunc(locations, func(location string) bool {
		tree := heldBy(d.unmounted, d.root.RealDir(location))
		away = cmp.Or(away, tree)

		return tree != ""
	})
	if len(locations) == 0 {
		return notMounted(name, away)
	}

	user, err := d.buildUser()
	if err != nil {
		return unknown(name, err)
	}

	var scan ebuildScan

	categories := repo.Categories(d.root, locations)
	for _, location := range locations {
		scan.repository(ctx, d, user, location, categories)
	}

	err = ctx.Err()
	if err != nil {
		return unknown(name, err)
	}

	return scan.finding(name, user.name, away)
}

func (scan *ebuildScan) finding(name, username, away string) finding {
	if scan.files == 0 && len(scan.denied) == 0 && len(scan.unread) == 0 {
		return found(name, stateUnknown, "no ebuilds found in the configured repositories", "", nil)
	}

	// Several overlays may lie below one directory that keeps the build user out.
	slices.Sort(scan.denied)
	scan.denied = slices.Compact(scan.denied)

	summary := username + " can read " + cli.Plural(scan.files, "ebuild", "ebuilds")
	result := tally(name, summary, "inaccessible path", "inaccessible paths",
		"check read access to ebuilds and search access to their directories", scan.denied)

	if away != "" {
		result.Summary += "; skipped unmounted " + away
	}

	if len(scan.unread) > 0 {
		if result.State == stateOK {
			result.State = stateUnknown
		}

		result.Summary += "; incomplete scan"
		result.Items = append(result.Items, scan.unread...)
	}

	return result
}

// Only category/package/*.ebuild belongs to the repository. An old PORTDIR can also hold
// distfiles, binary packages and entire overlays, each with its own mount policy.
func (scan *ebuildScan) repository(
	ctx context.Context,
	exam *doctor,
	user buildUser,
	location string,
	categories map[string]bool,
) {
	dir := scan.resolve(exam, user, location)
	if dir == "" {
		return
	}

	entries, err := exam.root.ReadDir(dir)
	if err != nil {
		scan.unread = append(scan.unread, err.Error())

		return
	}

	results := make([]ebuildScan, len(entries))
	parallel.Each(ctx, parallel.Readers, len(entries), func(index int) {
		entry := entries[index]

		if entry.IsDir() && categories[entry.Name()] {
			results[index].category(ctx, exam, user, path.Join(dir, entry.Name()))
		}
	})

	for _, result := range results {
		scan.files += result.files
		scan.denied = append(scan.denied, result.denied...)
		scan.unread = append(scan.unread, result.unread...)
	}
}

func (scan *ebuildScan) category(ctx context.Context, exam *doctor, user buildUser, dir string) {
	for _, pkg := range scan.entries(exam, user, dir) {
		if ctx.Err() != nil {
			return
		}

		if !pkg.IsDir() || !atom.ValidName(pkg.Name()) {
			continue
		}

		scan.packageFiles(exam, user, dir, pkg.Name())
	}
}

func (scan *ebuildScan) packageFiles(exam *doctor, user buildUser, dir, pkg string) {
	base := path.Join(dir, pkg)
	for _, entry := range scan.entries(exam, user, base) {
		pf, ok := strings.CutSuffix(entry.Name(), ".ebuild")
		if !ok || entry.IsDir() {
			continue
		}

		cpv, err := atom.ParsePF(path.Base(dir), pf)
		if err != nil || cpv.Name != pkg {
			continue
		}

		name := path.Join(base, entry.Name())
		if entry.Type()&fs.ModeSymlink != 0 {
			if scan.resolve(exam, user, name) != "" {
				scan.files++
			}
		} else if scan.accessible(exam, user, name) {
			scan.files++
		}
	}
}

func (scan *ebuildScan) entries(exam *doctor, user buildUser, dir string) []fs.DirEntry {
	if !scan.accessible(exam, user, dir) {
		return nil
	}

	entries, err := exam.root.ReadDir(dir)
	if err != nil {
		scan.unread = append(scan.unread, err.Error())
	}

	return entries
}

// A link may lead through directories outside the repository. Checking the target mode alone
// would miss a directory that only root can enter.
func (scan *ebuildScan) resolve(exam *doctor, user buildUser, name string) string {
	resolved, err := exam.root.Realpath(name)
	if err != nil {
		scan.unread = append(scan.unread, err.Error())

		return ""
	}

	for item := range fsroot.Up(resolved) {
		if !scan.accessible(exam, user, item) {
			return ""
		}
	}

	return resolved
}

func (scan *ebuildScan) accessible(exam *doctor, user buildUser, name string) bool {
	info, err := exam.root.Stat(name)
	if err != nil {
		scan.unread = append(scan.unread, err.Error())

		return false
	}

	if problem := user.denied(exam.sys, name, info); problem != "" {
		scan.denied = append(scan.denied, problem)

		return false
	}

	return true
}
