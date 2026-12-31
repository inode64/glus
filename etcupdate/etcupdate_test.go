package etcupdate_test

import (
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	commentUpdate = "# new comment\na=1\n"
	appLine       = "k=1\n"
	aLine         = "a=1\n"
	aOlder        = "/etc/._cfg0000_a.conf"
	aNewest       = "/etc/._cfg0002_a.conf"
	newLine       = "new\n"
	aConf         = "/etc/a.conf"
	newConf       = "/etc/sub/b.conf"
	masked        = "/etc/env.d/99x"
	link          = "/etc/link"
	appRC         = "/usr/lib64/app/apprc"
	sshd          = "/etc/ssh/sshd_config"
	rConf         = "/etc/r.conf"
	// oneConf is masked and protected alike, keptConf protected below a masked directory.
	oneConf  = "/etc/one.conf"
	keptDir  = "/etc/env.d/keep"
	keptConf = keptDir + "/k"
)

// tree is a system with an update of each kind, and the updater of its CONFIG_PROTECT.
func tree(t *testing.T) (string, *fsroot.Root, *etcupdate.Updater) {
	t.Helper()

	dir := t.TempDir()

	for name, content := range map[string]string{
		// Two updates: the newer changes a comment alone.
		aConf: aLine, aOlder: "a=0\n", aNewest: commentUpdate,
		// A file that does not exist yet.
		"/etc/sub/._cfg0000_b.conf": newLine,
		// What CONFIG_PROTECT_MASK covers.
		masked: "X=1\n", "/etc/env.d/._cfg0000_99x": "X=2\n",
		// A protected file, outside the protected directories.
		appRC: appLine, "/usr/lib64/app/._cfg0000_apprc": "k=2\n", "/usr/lib64/app/._cfg0000_other": "o\n",
		// What is not an update to merge.
		"/etc/.git/._cfg0000_x": "x\n", "/etc/._cfg0000_c.conf~": "c\n", "/etc/._cfg0000_c.conf.BAK": "c\n",
		"/etc/._cfg00_d": "d\n", "/opt/._cfg0000_e": "e\n", "/etc/._cfg0000_": "f\n",
		// CONFIG_PROTECT_MASK below CONFIG_PROTECT, and the other way round: the closest wins, the mask on a tie.
		"/etc/one.conf": "1\n", "/etc/._cfg0000_one.conf": "2\n",
		"/etc/env.d/keep/k": "1\n", "/etc/env.d/keep/._cfg0000_k": "2\n",
	} {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Link(t, dir, link, "target")
	vdbtest.Link(t, dir, "/etc/._cfg0000_link", "target")

	root := vdbtest.Root(t, dir)

	return dir, root, etcupdate.New(root, []string{"/etc", appRC, oneConf, keptDir},
		[]string{"/etc/env.d", oneConf})
}

func find(t *testing.T, updater *etcupdate.Updater, paths ...string) map[string]etcupdate.Update {
	t.Helper()

	updates, err := updater.Find(t.Context(), paths)
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]etcupdate.Update{}
	for _, update := range updates {
		found[update.Live] = update
	}

	return found
}

func read(t *testing.T, root *fsroot.Root, name string) string {
	t.Helper()

	content, err := root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func missing(root *fsroot.Root, name string) bool {
	_, err := root.Lstat(name)

	return errors.Is(err, os.ErrNotExist)
}

func TestFindListsTheUpdates(t *testing.T) {
	t.Parallel()

	_, _, updater := tree(t)

	updates, err := updater.Find(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}

	lives := make([]string, 0, len(updates))
	for _, update := range updates {
		lives = append(lives, update.Live)
	}

	if want := []string{aConf, masked, keptConf, link, oneConf, newConf, appRC}; !slices.Equal(lives, want) {
		t.Fatalf("updates of %q; want %q", lives, want)
	}

	first := updates[0]
	if first.New != aNewest || !slices.Equal(first.Older, []string{aOlder}) ||
		first.LiveInfo == nil || first.Masked {
		t.Errorf("update of %s: %+v", aConf, first)
	}

	for _, update := range updates {
		want := update.Live == masked || update.Live == oneConf
		if update.Masked != want {
			t.Errorf("%s masked %t; want %t", update.Live, update.Masked, want)
		}
	}

	if updates[5].LiveInfo != nil {
		t.Errorf("new file %v", updates[5].LiveInfo)
	}
}

func TestFindBelowPaths(t *testing.T) {
	t.Parallel()

	_, _, updater := tree(t)

	// Paths instead of CONFIG_PROTECT: a directory, a protected file, a missing one; overlapping ones count once.
	found := find(t, updater, "/etc/sub", "/etc/sub/", appRC, "/missing/file", "/etc/sub/b.conf")
	if len(found) != 2 || found[newConf].New != "/etc/sub/._cfg0000_b.conf" || len(found[newConf].Older) > 0 ||
		found[appRC].Live != appRC {
		t.Errorf("updates below the paths: %v", found)
	}

	// Outside CONFIG_PROTECT and its mask, an update is not masked.
	found = find(t, updater, "/opt")
	if len(found) != 1 || found["/opt/e"].Masked {
		t.Errorf("updates below /opt: %v", found)
	}
}

func TestFindStaysInTheRoot(t *testing.T) {
	t.Parallel()

	// /etc/app links to a directory that is missing below the root but exists on the host: what is there is not of
	// the system at the root.
	dir, _, updater := tree(t)
	outside := t.TempDir()
	vdbtest.File(t, outside, "/._cfg0000_app.conf", newLine)
	vdbtest.Link(t, dir, "/etc/app", outside)

	if found := find(t, updater, "/etc/app/app.conf"); len(found) > 0 {
		t.Errorf("updates through a link out of the root: %v", found)
	}
}

func TestFindSkipsWhatIsNotAFile(t *testing.T) {
	t.Parallel()

	dir, _, updater := tree(t)

	err := syscall.Mkfifo(filepath.Join(dir, "etc", "._cfg0000_fifo"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	updates, err := updater.Find(t.Context(), nil)
	if !errors.Is(err, etcupdate.ErrNotFile) || len(updates) != 7 {
		t.Errorf("Find() = %d updates, %v; want the 7 others and ErrNotFile", len(updates), err)
	}
}

func TestFindReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	dir, _, updater := tree(t)

	err := os.Chmod(filepath.Join(dir, "etc", "sub"), 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		// The directory needs its search bit back to be removed.
		_ = os.Chmod(filepath.Join(dir, "etc", "sub"), 0o700) //nolint:errcheck,gosec // Best effort.
	})

	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}

	updates, err := updater.Find(t.Context(), nil)
	if !errors.Is(err, os.ErrPermission) || len(updates) != 6 {
		t.Errorf("Find() = %d updates, %v; want the 6 it could see and the error", len(updates), err)
	}
}

func TestAutomergeTakesWhatNeedsNoReview(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	found := find(t, updater)

	for live, want := range map[string]string{
		aConf: etcupdate.ReasonTrivial, masked: etcupdate.ReasonMasked, link: etcupdate.ReasonSameLink,
		newConf: "", appRC: "", oneConf: etcupdate.ReasonMasked, keptConf: "",
	} {
		reason, err := updater.Automerge(found[live])
		if reason != want || err != nil {
			t.Errorf("Automerge(%s) = %q, %v; want %q", live, reason, err, want)
		}
	}

	if read(t, root, aConf) != commentUpdate || read(t, root, masked) != "X=2\n" {
		t.Error("the updates did not replace the files")
	}

	for _, name := range []string{aOlder, aNewest, "/etc/._cfg0000_link"} {
		if !missing(root, name) {
			t.Errorf("%s is still there", name)
		}
	}

	target, err := os.Readlink(filepath.Join(dir, "etc", "link"))
	if err != nil || target != "target" {
		t.Errorf("the link changed: %q, %v", target, err)
	}

	if missing(root, "/etc/sub/._cfg0000_b.conf") || read(t, root, appRC) != appLine {
		t.Error("an update that needs a review was merged")
	}
}

func TestAutomaticNeedsTheSameMode(t *testing.T) {
	t.Parallel()

	dir, _, updater := tree(t)

	err := os.Chmod(filepath.Join(dir, "etc", "._cfg0002_a.conf"), 0o400)
	if err != nil {
		t.Fatal(err)
	}

	reason, err := updater.Automatic(find(t, updater)[aConf])
	if reason != "" || err != nil {
		t.Errorf("Automatic() of a comment and a new mode = %q, %v; want a review", reason, err)
	}

	// A link to another target needs one too.
	vdbtest.Link(t, dir, "/etc/moved", "old")
	vdbtest.Link(t, dir, "/etc/._cfg0000_moved", "new")

	reason, err = updater.Automatic(find(t, updater)["/etc/moved"])
	if reason != "" || err != nil {
		t.Errorf("Automatic() of a link to a new target = %q, %v; want a review", reason, err)
	}
}

func TestAutomaticReviewsBinaryFiles(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	vdbtest.File(t, dir, "/etc/db.bin", "user\x00edited\n")
	vdbtest.File(t, dir, "/etc/._cfg0000_db.bin", "dist\x00default\n")

	reason, err := updater.Automerge(find(t, updater)["/etc/db.bin"])
	if reason != "" || err != nil || read(t, root, "/etc/db.bin") != "user\x00edited\n" {
		t.Errorf("Automerge() of a binary file = %q, %v; want a review", reason, err)
	}
}

func TestReplaceDiscardAndMerge(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	vdbtest.File(t, dir, "/etc/real.conf", "old\n")
	vdbtest.Link(t, dir, "/etc/linked.conf", "real.conf")
	vdbtest.File(t, dir, "/etc/._cfg0000_linked.conf", newLine)

	found := find(t, updater)

	// A new file comes in whole; a regular file goes through a link into its target.
	for _, live := range []string{newConf, "/etc/linked.conf"} {
		err := updater.Replace(found[live])
		if err != nil {
			t.Fatal(err)
		}
	}

	info, err := root.Lstat("/etc/linked.conf")
	if read(t, root, newConf) != newLine || read(t, root, "/etc/real.conf") != newLine || err != nil ||
		info.Mode().Type() != os.ModeSymlink || !missing(root, "/etc/._cfg0000_linked.conf") {
		t.Errorf(
			"replaced files: %q, %q, link %v, %v",
			read(t, root, newConf),
			read(t, root, "/etc/real.conf"),
			info,
			err,
		)
	}

	// A directory is not replaced by a file.
	vdbtest.Dir(t, dir, "/etc/adir/sub")
	vdbtest.File(t, dir, "/etc/._cfg0000_adir", "file\n")

	err = updater.Replace(find(t, updater)["/etc/adir"])
	if err == nil || missing(root, "/etc/adir/sub") || missing(root, "/etc/._cfg0000_adir") {
		t.Errorf("Replace() of a directory = %v; want it refused", err)
	}

	err = updater.Discard(found[aConf])
	if err != nil || read(t, root, aConf) != aLine || !missing(root, aNewest) ||
		!missing(root, aOlder) {
		t.Errorf("Discard() = %v; want the updates gone and the file kept", err)
	}
}

func TestReplaceKeepsALinkToWhatIsNotAFile(t *testing.T) {
	t.Parallel()

	// A link to /dev/null keeps a configuration file out; writing the update through it would put a regular file
	// in place of the device.
	dir, root, updater := tree(t)
	vdbtest.Dir(t, dir, "/dev")

	err := syscall.Mkfifo(filepath.Join(dir, "dev", "null"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.Link(t, dir, "/etc/off.conf", "/dev/null")
	vdbtest.File(t, dir, "/etc/._cfg0000_off.conf", newLine)

	err = updater.Replace(find(t, updater)["/etc/off.conf"])

	device, statErr := root.Lstat("/dev/null")
	if !errors.Is(err, etcupdate.ErrLinkNotFile) || statErr != nil || device.Mode().Type() != os.ModeNamedPipe ||
		missing(root, "/etc/._cfg0000_off.conf") {
		t.Errorf("Replace() through a link to a device = %v, /dev/null %v %v; want it refused", err, device, statErr)
	}
}

func TestMergeKeepsTheModeOfTheCurrentFile(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	vdbtest.File(t, dir, "/etc/m.conf", twenty())
	vdbtest.File(t, dir, "/etc/._cfg0000_m.conf", itsUpdate())

	err := os.Chmod(filepath.Join(dir, "etc", "m.conf"), 0o400)
	if err != nil {
		t.Fatal(err)
	}

	change, err := updater.Read(find(t, updater)["/etc/m.conf"])
	if err != nil || !change.Mergeable || len(change.Diff.Blocks) != 3 {
		t.Fatalf("Read() = %+v, %v", change, err)
	}

	err = updater.Merge(change, []bool{false, true, false})
	if err != nil {
		t.Fatal(err)
	}

	info, err := root.Lstat("/etc/m.conf")
	if err != nil || info.Mode() != 0o400 ||
		read(t, root, "/etc/m.conf") != numbered(1, 9)+"inserted\n"+numbered(10, 20) ||
		!missing(root, "/etc/._cfg0000_m.conf") {
		t.Errorf("merged file %v, %v:\n%s", info, err, read(t, root, "/etc/m.conf"))
	}

	// A new file, a link or a choice per block that does not fit cannot be merged.
	found := find(t, updater)

	for live, take := range map[string][]bool{newConf: {true}, link: nil, appRC: {true, true}} {
		change, err = updater.Read(found[live])
		if err != nil {
			t.Fatal(err)
		}

		err = updater.Merge(change, take)
		if !errors.Is(err, etcupdate.ErrNotMergeable) {
			t.Errorf("Merge(%s) = %v; want ErrNotMergeable", live, err)
		}
	}
}

func TestNothingChangesWhatChangedSinceItWasRead(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	found := find(t, updater)

	change, err := updater.Read(found[appRC])
	if err != nil {
		t.Fatal(err)
	}

	// An edit of the current file. Its time may not change within a clock tick, but its size does.
	vdbtest.File(t, dir, appRC, "k=33\n")

	for name, action := range map[string]func() error{
		"Replace": func() error { return updater.Replace(found[appRC]) },
		"Merge":   func() error { return updater.Merge(change, []bool{true}) },
	} {
		err = action()
		if !errors.Is(err, etcupdate.ErrChanged) {
			t.Errorf("%s() after an edit = %v; want ErrChanged", name, err)
		}
	}

	// The size of a file tells an edit within the same clock tick: one put back to the time it had is still seen.
	info, err := root.Lstat(keptConf)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, dir, keptConf, "1 edited\n")

	err = os.Chtimes(filepath.Join(dir, keptConf), info.ModTime(), info.ModTime())
	if err == nil {
		err = updater.Replace(found[keptConf])
	}

	if !errors.Is(err, etcupdate.ErrChanged) {
		t.Errorf("Replace() after an edit of the same time = %v; want ErrChanged", err)
	}

	// A discard leaves the current file alone, so its edits do not matter.
	err = updater.Discard(found[appRC])
	if err != nil || read(t, root, appRC) != "k=33\n" {
		t.Errorf("Discard() after an edit = %v", err)
	}

	// A new update in place of the one that was found.
	err = os.Remove(filepath.Join(dir, "etc", "sub", "._cfg0000_b.conf"))
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, dir, "/etc/sub/._cfg0000_b.conf", "newer\n")

	err = updater.Discard(found[newConf])
	if !errors.Is(err, etcupdate.ErrChanged) || read(t, root, "/etc/sub/._cfg0000_b.conf") != "newer\n" ||
		read(t, root, appRC) != "k=33\n" {
		t.Errorf("Discard() of a replaced update = %v; want ErrChanged and nothing removed", err)
	}
}

func TestUnchangedLooksAtTimeModeAndContent(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	found := find(t, updater)

	change, err := updater.Read(found[appRC])
	if err != nil {
		t.Fatal(err)
	}

	// An edit of the same size within the same clock tick: only the content tells it, which a merge reads.
	info, err := root.Lstat(appRC)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, dir, appRC, "k=9\n")

	err = os.Chtimes(filepath.Join(dir, appRC), info.ModTime(), info.ModTime())
	if err == nil {
		err = updater.Merge(change, []bool{true})
	}

	if !errors.Is(err, etcupdate.ErrChanged) || read(t, root, appRC) != "k=9\n" {
		t.Errorf("Merge() after an edit of the same size and time = %v; want ErrChanged", err)
	}

	// A new time, or a new mode, of the same content.
	later := info.ModTime().Add(time.Minute)

	err = os.Chtimes(filepath.Join(dir, keptConf), later, later)
	if err == nil {
		err = updater.Replace(found[keptConf])
	}

	if !errors.Is(err, etcupdate.ErrChanged) {
		t.Errorf("Replace() of a file with a new time = %v; want ErrChanged", err)
	}

	err = os.Chmod(filepath.Join(dir, oneConf), 0o400)
	if err == nil {
		err = updater.Replace(found[oneConf])
	}

	if !errors.Is(err, etcupdate.ErrChanged) || read(t, root, oneConf) != "1\n" {
		t.Errorf("Replace() of a file with a new mode = %v; want ErrChanged", err)
	}
}

func TestFindTheUpdatesOfDpkg(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for name, content := range map[string]string{
		aConf: aLine, aConf + ".dpkg-dist": "a=2\n",
		sshd: "Port 22\n", sshd + ".ucf-dist": "Port 2222\n",
		rConf + ".ucf-new": newLine, "/etc/n.conf.dpkg-new": newLine,
		// What is not an update to merge: copies of replaced files, a hidden directory, a path outside /etc.
		"/etc/o.conf.dpkg-old": "o\n", "/etc/o.conf.ucf-old": "o\n", "/etc/.git/x.dpkg-dist": "x\n",
		"/usr/share/x.dpkg-dist": "x\n", "/etc/.dpkg-dist": "x\n",
	} {
		vdbtest.File(t, dir, name, content)
	}

	root := vdbtest.Root(t, dir)

	const installed = "Package: openssh-server\nStatus: install ok installed\n\n"

	for _, test := range []struct {
		status string
		want   []string
	}{
		{status: installed, want: []string{aConf, "/etc/n.conf", rConf, sshd}},
		// While dpkg has not configured a package, what it unpacked is its own.
		{status: installed + "Package: nano\nStatus: install ok unpacked\n", want: []string{aConf, rConf, sshd}},
	} {
		packages, err := dpkg.ReadStatus(strings.NewReader(test.status))
		if err != nil {
			t.Fatal(err)
		}

		updates := find(t, etcupdate.NewDpkg(root, packages))
		if got := slices.Sorted(maps.Keys(updates)); !slices.Equal(got, test.want) {
			t.Errorf("Find() = %q; want %q", got, test.want)
		}

		if update := updates[aConf]; update.New != aConf+".dpkg-dist" || update.Masked || update.LiveInfo == nil {
			t.Errorf("update of %s = %+v", aConf, update)
		}
	}
}

// aclName is the extended attribute that holds the access control list of a file.
const aclName = "system.posix_acl_access"

// readers is the list that setfacl -m u:4242:r gives a file of mode 0600: the owner reads and writes, the user 4242
// reads, the group and the others do nothing, and the mask, which the mode shows in place of the group, is r--.
const readers = "\x02\x00\x00\x00" +
	"\x01\x00\x06\x00\xff\xff\xff\xff" +
	"\x02\x00\x04\x00\x92\x10\x00\x00" +
	"\x04\x00\x00\x00\xff\xff\xff\xff" +
	"\x10\x00\x04\x00\xff\xff\xff\xff" +
	"\x20\x00\x00\x00\xff\xff\xff\xff"

// shared is a tree whose /etc/a.conf holds live and lets another user read it by a list, with update pending, whose
// mode is the one that the list shows.
func shared(t *testing.T, live, update string) (string, *etcupdate.Updater) {
	t.Helper()

	dir := t.TempDir()
	vdbtest.File(t, dir, aConf, live)
	vdbtest.File(t, dir, aOlder, update)

	name := filepath.Join(dir, aConf)

	err := unix.Setxattr(name, aclName, []byte(readers), 0)
	if errors.Is(err, unix.ENOTSUP) {
		t.Skip("the file system of the test takes no access control lists")
	}

	err = errors.Join(err, unix.Chmod(filepath.Join(dir, aOlder), 0o640))
	if err != nil {
		t.Fatal(err)
	}

	return dir, etcupdate.New(vdbtest.Root(t, dir), []string{path.Dir(aConf)}, nil)
}

// list is the access control list of the file name of the tree at dir, or empty.
func list(t *testing.T, dir, name string) string {
	t.Helper()

	buffer := make([]byte, 1024)

	size, err := unix.Getxattr(filepath.Join(dir, name), aclName, buffer)
	if errors.Is(err, unix.ENODATA) {
		return ""
	}

	if err != nil {
		t.Fatal(err)
	}

	return string(buffer[:size])
}

// The current file has an access control list, whose mask the mode shows as that of the group: a merge that copied
// the mode alone would let the group read a file that it could not, and keep out the user of the list.
func TestMergeKeepsAccessControlList(t *testing.T) {
	t.Parallel()

	dir, updater := shared(t, "a=1\nb=1\n", "a=2\nb=1\n")

	change, err := updater.Read(find(t, updater)[aConf])
	if err != nil {
		t.Fatal(err)
	}

	err = updater.Merge(change, []bool{true})
	if err != nil {
		t.Fatal(err)
	}

	if got := list(t, dir, aConf); got != readers {
		t.Errorf("the merged file has the list %q, not that of the file, %q", got, readers)
	}
}

// The current file has an access control list and the update changes comments alone, with the mode that the list
// shows: to replace it without a review would drop the permissions that the administrator set.
func TestAccessControlListNeedsReview(t *testing.T) {
	t.Parallel()

	_, updater := shared(t, "a=1\n", "# comment\na=1\n")

	reason, err := updater.Automatic(find(t, updater)[aConf])
	if err != nil || reason != "" {
		t.Errorf("got %q, %v; want a review", reason, err)
	}
}

// The current file is a link whose target is gone: etc-update moves the update to where the link leads.
func TestReplaceThroughDanglingLink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/etc/real/other", "")
	vdbtest.Link(t, dir, link, "real/target")
	vdbtest.File(t, dir, "/etc/._cfg0000_link", newLine)

	updater := etcupdate.New(vdbtest.Root(t, dir), []string{path.Dir(aConf)}, nil)

	err := updater.Replace(find(t, updater)[link])
	if err != nil {
		t.Fatal(err)
	}

	content, err := vdbtest.Root(t, dir).ReadFile("/etc/real/target")
	if err != nil || string(content) != newLine {
		t.Errorf("the target of the link holds %q, %v", content, err)
	}
}

// A package went from ucf to a conffile of dpkg, or an old update was never reviewed: the newest update is the one
// with the latest time, and not the last by name, as the names of Portage are numbered and those of dpkg and ucf not.
func TestTheNewestUpdateOfDpkgIsTheLatest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, aConf, aLine)

	written := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)

	for index, name := range []string{aConf + ".ucf-dist", aConf + ".dpkg-dist"} {
		vdbtest.File(t, dir, name, newLine)

		at := written.AddDate(index, 0, 0)

		err := os.Chtimes(filepath.Join(dir, name), at, at)
		if err != nil {
			t.Fatal(err)
		}
	}

	update := find(t, etcupdate.NewDpkg(vdbtest.Root(t, dir), nil))[aConf]
	if update.New != aConf+".dpkg-dist" || !slices.Equal(update.Older, []string{aConf + ".ucf-dist"}) {
		t.Errorf("the newest is %s, and %q go with it", update.New, update.Older)
	}
}

func TestChangedOlderUpdate(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"accept", "discard", "merge", "automatic"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()

			dir, root, updater := tree(t)
			update := find(t, updater)[aConf]

			change, err := updater.Read(update)
			if err != nil {
				t.Fatal(err)
			}

			vdbtest.File(t, dir, aOlder, "edited during review\n")

			switch action {
			case "accept":
				err = updater.Replace(update)
			case "discard":
				err = updater.Discard(update)
			case "merge":
				err = updater.Merge(change, []bool{true})
			case "automatic":
				_, err = updater.Automerge(update)
			}

			if !errors.Is(err, etcupdate.ErrChanged) {
				t.Fatalf("after editing an older update got %v, want ErrChanged", err)
			}

			if read(t, root, aConf) != aLine || read(t, root, aOlder) != "edited during review\n" ||
				read(t, root, aNewest) != commentUpdate {
				t.Error("the file and all its updates must stay as they were")
			}
		})
	}
}

func TestMergeChecksBothFiles(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	update := find(t, updater)[appRC]

	change, err := updater.Read(update)
	if err != nil {
		t.Fatal(err)
	}

	vdbtest.File(t, dir, update.New, "k=8\n")
	when := update.NewInfo.ModTime()

	err = os.Chtimes(root.Host(update.New), when, when)
	if err != nil {
		t.Fatal(err)
	}

	err = updater.Merge(change, []bool{true})
	if !errors.Is(err, etcupdate.ErrChanged) || read(t, root, appRC) != appLine ||
		read(t, root, update.New) != "k=8\n" {
		t.Errorf("Merge() after editing the update without changing its size or time = %v, want ErrChanged", err)
	}
}

func TestChangedLinkTarget(t *testing.T) {
	t.Parallel()

	for _, exists := range []bool{true, false} {
		dir := t.TempDir()
		root := vdbtest.Root(t, dir)
		updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

		vdbtest.Link(t, dir, aConf, rConf)
		vdbtest.File(t, dir, aNewest, newLine)

		if exists {
			vdbtest.File(t, dir, rConf, aLine)
		}

		update := find(t, updater)[aConf]
		vdbtest.File(t, dir, rConf, "local edit\n")

		err := updater.Replace(update)
		if !errors.Is(err, etcupdate.ErrChanged) || read(t, root, aConf) != "local edit\n" ||
			read(t, root, aNewest) != newLine {
			t.Errorf("Replace() after editing the link target (existed %t) = %v, want ErrChanged", exists, err)
		}
	}
}

func TestLinkToPendingUpdate(t *testing.T) {
	t.Parallel()

	for _, apply := range []func(*etcupdate.Updater, etcupdate.Update) error{
		(*etcupdate.Updater).Replace, (*etcupdate.Updater).Discard,
	} {
		for _, target := range []string{aOlder, aNewest} {
			dir := t.TempDir()
			root := vdbtest.Root(t, dir)
			updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

			vdbtest.File(t, dir, aOlder, aLine)
			vdbtest.File(t, dir, aNewest, newLine)
			vdbtest.Link(t, dir, aConf, target)

			err := apply(updater, find(t, updater)[aConf])
			if err == nil || read(t, root, aOlder) != aLine || read(t, root, aNewest) != newLine {
				t.Errorf("removal of the link target %s = %v, want it refused", target, err)
			}
		}
	}
}

func TestHardLinkedUpdate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)
	updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

	vdbtest.File(t, dir, aConf, aLine)

	err := os.Link(root.Host(aConf), root.Host(aNewest))
	if err != nil {
		t.Fatal(err)
	}

	reason, err := updater.Automerge(find(t, updater)[aConf])
	if err != nil || reason != etcupdate.ReasonTrivial || !missing(root, aNewest) || read(t, root, aConf) != aLine {
		t.Errorf("Automerge() = %q, %v, want only the current name left", reason, err)
	}
}

func TestOlderUpdateOfDpkgBecomesNewer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)
	updater := etcupdate.NewDpkg(root, nil)

	vdbtest.File(t, dir, aConf, aLine)
	vdbtest.File(t, dir, aConf+".dpkg-dist", newLine)
	vdbtest.File(t, dir, aConf+".ucf-dist", newLine)

	update := find(t, updater)[aConf]
	older := update.Older[0]
	later := update.NewInfo.ModTime().Add(time.Hour)

	err := os.Chtimes(root.Host(older), later, later)
	if err != nil {
		t.Fatal(err)
	}

	err = updater.Discard(update)
	if !errors.Is(err, etcupdate.ErrChanged) || missing(root, older) || missing(root, update.New) {
		t.Errorf("Discard() after the older update became the newest = %v, want ErrChanged", err)
	}
}

func TestOlderUpdateIsNotAFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := vdbtest.Root(t, dir)
	updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

	vdbtest.File(t, dir, aNewest, newLine)

	err := syscall.Mkfifo(root.Host(aOlder), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	updates, err := updater.Find(t.Context(), nil)
	if !errors.Is(err, etcupdate.ErrNotFile) || len(updates) != 0 {
		t.Errorf("Find() returned %d updates, %v, want the group skipped and ErrNotFile", len(updates), err)
	}
}

func TestDiscardWhenTheFileNowLinksToTheUpdate(t *testing.T) {
	t.Parallel()

	dir, root, updater := tree(t)
	update := find(t, updater)[newConf]
	vdbtest.Link(t, dir, newConf, path.Base(update.New))

	err := updater.Discard(update)
	if err == nil || missing(root, update.New) {
		t.Errorf("Discard() after the file became a link to its update = %v, want the target kept", err)
	}
}

func TestPendingLinkInChain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := vdbtest.Root(t, dir)
	updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

	vdbtest.File(t, dir, rConf, aLine)
	vdbtest.Link(t, dir, aOlder, rConf)
	vdbtest.Link(t, dir, aConf, path.Base(aOlder))
	vdbtest.File(t, dir, aNewest, newLine)

	err := updater.Replace(find(t, updater)[aConf])
	if err == nil || missing(root, aOlder) || missing(root, aNewest) || read(t, root, aConf) != aLine {
		t.Errorf("Replace() through an older link = %v, want both updates kept", err)
	}
}

func TestReplaceChecksTheLinkThatWillRemain(t *testing.T) {
	t.Parallel()

	for _, keepOld := range []bool{false, true} {
		dir := t.TempDir()
		root := vdbtest.Root(t, dir)
		updater := etcupdate.New(root, []string{path.Dir(aConf)}, nil)

		vdbtest.File(t, dir, aOlder, aLine)
		vdbtest.File(t, dir, rConf, newLine)

		current, incoming := aOlder, rConf
		if keepOld {
			current, incoming = rConf, aOlder
		}

		vdbtest.Link(t, dir, aConf, path.Base(current))
		vdbtest.Link(t, dir, aNewest, path.Base(incoming))

		err := updater.Replace(find(t, updater)[aConf])
		if keepOld {
			if err == nil || missing(root, aNewest) || missing(root, aOlder) || read(t, root, aConf) != newLine {
				t.Errorf("Replace() would remove the new link's target: %v", err)
			}
		} else if err != nil || !missing(root, aNewest) || !missing(root, aOlder) || read(t, root, aConf) != newLine {
			t.Errorf("Replace() of the old link: %v", err)
		}
	}
}
