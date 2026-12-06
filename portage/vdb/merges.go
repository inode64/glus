package vdb

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
)

const (
	// quietFor is how long the directory of a merge stays unchanged before the merge counts as interrupted: Portage
	// writes it when the merge begins and when it records the files, and copying them in between takes minutes. It
	// covers an emerge that the processes of the tree do not show, as one that merges into it from outside.
	quietFor = time.Hour
	procDir  = "/proc"
	// initPID is the process that a running system always has. A user who cannot read its name, which hidepid
	// hides, does not see the processes of root either.
	initPID = "1"
)

// Merge is a directory where Portage records a package while it merges it: "-MERGING-" and the version, in the
// directory of its category. Portage removes it when the merge ends, and when it merges that version again: one
// that a merge left when it stopped stays until then.
type Merge struct {
	// Changed is when the directory last changed.
	Changed time.Time
	// Dir is the directory within the tree, such as /var/db/pkg/app-misc/-MERGING-foo-1.
	Dir string
	// CPV is the version that the merge installs.
	CPV atom.CPV
	// Installed are the versions of the same package that the database records, as version and revision.
	Installed []string
	// Interrupted tells that the merge stopped: no emerge or ebuild runs in the tree, as its /proc shows, and
	// the directory has not changed for an hour. Where the processes of root cannot be seen, none is.
	Interrupted bool
}

// Merges lists the merges whose directories the database holds, by category and version. A directory whose name
// holds no package version is left out.
func (db *DB) Merges(ctx context.Context) ([]Merge, error) {
	runs, known := portageRuns(db.root)
	now := time.Now()

	var merges []Merge

	err := db.eachPackageDir(ctx, func(category, name string) error {
		version, merging := strings.CutPrefix(name, mergingPrefix)
		if !merging {
			return nil
		}

		dir := path.Join(db.dir, category, name)
		cpv, err := atom.ParsePF(category, version)
		info, gone := db.root.Lstat(dir)

		// A name without a version is no merge of Portage, nor one that Portage removed since the listing.
		if err == nil && gone == nil {
			merges = append(merges, Merge{
				Changed: info.ModTime(), Dir: dir, CPV: cpv, Installed: db.versions(category, cpv.Name),
				Interrupted: known && !runs && now.Sub(info.ModTime()) >= quietFor,
			})
		}

		return nil
	})

	return merges, err
}

// MergeAt is the merge whose directory is dir, a path within the tree, if it is one.
func (db *DB) MergeAt(ctx context.Context, dir string) (Merge, bool, error) {
	if !strings.HasPrefix(path.Base(dir), mergingPrefix) || path.Dir(path.Dir(dir)) != db.dir {
		return Merge{}, false, nil
	}

	merges, err := db.Merges(ctx)
	if err != nil {
		return Merge{}, false, err
	}

	for _, merge := range merges {
		if merge.Dir == dir {
			return merge, true, nil
		}
	}

	return Merge{}, false, nil
}

// versions are the versions of the package category/name that the database records, as version and revision;
// none when the category cannot be read.
func (db *DB) versions(category, name string) []string {
	var versions []string

	err := db.eachPackageIn(category, func(_, entry string) error {
		cpv, err := atom.ParsePF(category, entry)
		if err == nil && cpv.Name == name && db.hasContents(category, entry) {
			versions = append(versions, cpv.VR())
		}

		return nil
	})
	if err != nil {
		return nil
	}

	return versions
}

// portageRuns tells whether an emerge or ebuild process runs, as the names of the processes in /proc of root
// tell, and whether that can be known. Portage does not rename its processes, and forks them from emerge. A tree
// that runs nothing has no processes there; one whose init cannot be read hides the processes of others, as
// hidepid does from a user.
func portageRuns(root *fsroot.Root) (bool, bool) {
	entries, err := root.ReadDir(procDir)
	if err != nil {
		return false, errors.Is(err, fs.ErrNotExist)
	}

	seen := false

	for _, entry := range entries {
		if strings.Trim(entry.Name(), "0123456789") != "" {
			continue
		}

		seen = true

		comm, unreadable := root.ReadFile(path.Join(procDir, entry.Name(), "comm"))
		if unreadable == nil && slices.Contains([]string{"emerge", "ebuild"}, strings.TrimSuffix(string(comm), "\n")) {
			return true, true
		}
	}

	if !seen {
		return false, true
	}

	_, err = root.ReadFile(path.Join(procDir, initPID, "comm"))

	return false, err == nil
}
