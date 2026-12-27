package lostfiles_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	goneService  = "/etc/systemd/system/multi-user.target.wants/gone.service"
	recordedLink = "/usr/bin/recorded-link"
	kernelLink   = "/usr/src/linux"
	// fileLink leads below a file, where nothing can be.
	fileLink   = "/usr/bin/filelink"
	moduleLink = "/usr/lib/modules/6.6.1-gentoo/stale"
	hiddenLink = "/usr/share/hidden/sub/dead"
	// danglingLost is the broken link of the fixture that no package records, as a scan reports it.
	danglingLost = "broken /usr/bin/dangling"
)

// linksFixture adds to the fixture broken links that a package records or that a rule or a policy expects, and
// returns a configuration whose rules hide them.
func linksFixture(t *testing.T) (fixture, lostfiles.Config) {
	t.Helper()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Install(
		t,
		dir,
		"app-misc/links-1",
		"0",
		"sym "+recordedLink+" -> missing-target 1",
		"sym "+fileLink+" -> bash/gone 1",
		"sym /var/lock -> /run/lock 1",
	)
	vdbtest.Link(t, dir, recordedLink, "missing-target")
	vdbtest.Link(t, dir, fileLink, "bash/gone")
	// /run is empty in a tree that is not running, so the link cannot be judged there.
	vdbtest.Link(t, dir, "/var/lock", "/run/lock")
	vdbtest.Link(t, dir, goneService, "/usr/lib/systemd/system/gone.service")
	vdbtest.Link(t, dir, "/etc/systemd/system/multi-user.target.wants/kept.service", "/usr/bin/bash")
	vdbtest.Link(t, dir, kernelLink, "linux-9.9.9-gentoo")
	vdbtest.Link(t, dir, moduleLink, "/usr/src/linux-6.6.0-gentoo")
	vdbtest.Link(t, dir, hiddenLink, "missing")

	cfg := tree.config(t)

	text := "dir /etc/systemd\n/etc/systemd/system/\n" + kernelLink + "\n/usr/share/hidden/\n"

	file, err := rules.Parse("links.conf", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Rules = append(cfg.Rules, file)

	return tree, cfg
}

// broken lists the broken links that a scan reports, with their hints.
func broken(events *recorder) []string {
	var lines []string

	for _, line := range events.lost {
		if strings.HasPrefix(line, lostfiles.TypeBroken.String()+" ") {
			lines = append(lines, line)
		}
	}

	return lines
}

func TestScanReportsBrokenLinksThatAreRecordedOrExpected(t *testing.T) {
	t.Parallel()

	_, cfg := linksFixture(t)
	events, _ := scan(t, cfg)

	// A rule that names the link, or hides a directory below /etc, and a policy that hides the modules of a kernel
	// leave a broken link reported; a rule that hides a directory elsewhere does not.
	want := []string{
		"broken " + goneService + " [expected]",
		danglingLost,
		"broken " + fileLink + " [recorded]",
		"broken " + recordedLink + " [recorded]",
		"broken " + moduleLink + " [expected]",
		"broken " + kernelLink + " [expected]",
	}
	if got := broken(events); !slices.Equal(got, want) {
		t.Fatalf("broken links %q; want %q", got, want)
	}

	// The rest of the fixture reads as before.
	others := slices.DeleteFunc(slices.Clone(events.lost), func(line string) bool {
		return strings.HasSuffix(line, "]") && slices.Contains(want, line)
	})
	if !slices.Equal(others, lostfilestest.Lost) {
		t.Fatalf("lost %q", events.lost)
	}

	// A broken link is reported in the directory that names it.
	events, _ = scan(t, cfg, "/etc/systemd/system/multi-user.target.wants")
	if got := broken(events); !slices.Equal(got, want[:1]) {
		t.Fatalf("scan of the hidden directory: %q", got)
	}
}

func TestScanCannotJudgeLinksIntoFileSystemsThatAreNotMounted(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	profile := "/etc/portage/make.profile"
	unrecorded := "/usr/bin/overlay-tool"

	// /usr/portage is shared over NFS and mounted on demand, and /srv/data at boot. The fixture mounts /usr/portage;
	// without it, it is an empty directory.
	vdbtest.File(t, dir, "/etc/fstab", "server:/usr/portage /usr/portage nfs ro,noauto 0 0\n"+
		"/dev/sdb1 /srv/data ext4 defaults 0 2\n")
	vdbtest.Link(t, dir, profile, "../../usr/portage/profiles/default/linux/amd64/23.0")
	vdbtest.Link(t, dir, "/etc/data", "/srv/data/missing")
	vdbtest.Link(t, dir, unrecorded, "/usr/portage/local/tool")

	file, err := rules.Parse("portage.conf", strings.NewReader("/etc/portage/\n/etc/data\n"))
	if err != nil {
		t.Fatal(err)
	}

	cfg := tree.config(t)
	cfg.Rules = append(cfg.Rules, file)

	// The mount table of the fixture without /usr/portage.
	mountinfo := lostfilestest.MountInfo(t, "22 1 0:21 / / rw - ext4 /dev/root rw\n23 22 0:22 / "+dir+
		" rw - ext4 /dev/sdc1 rw\n")

	cfg.MountInfo = mountinfo

	// What the profile leads to cannot be told until /usr/portage is mounted; /srv/data has no such excuse.
	events, _ := scan(t, cfg)
	if got, want := broken(events), []string{"broken /etc/data [expected]", danglingLost}; !slices.Equal(got, want) {
		t.Fatalf("not mounted: broken links %q; want %q", got, want)
	}

	// No package records the link, so it is lost all the same.
	if want := lostfiles.TypeSymlink.String() + " " + unrecorded; !slices.Contains(events.lost, want) {
		t.Fatalf("not mounted: lost %q; want %q among them", events.lost, want)
	}

	cfg.MountInfo = tree.mountinfo
	events, _ = scan(t, cfg)

	want := []string{
		"broken /etc/data [expected]", "broken " + profile + " [expected]", danglingLost, "broken " + unrecorded,
	}
	if got := broken(events); !slices.Equal(got, want) {
		t.Fatalf("mounted: broken links %q; want %q", got, want)
	}
}

func TestScanCannotJudgeLinksIntoUnmountedFileSystemsThroughLinks(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	profile := "/etc/portage/make.profile"
	distfiles := "/etc/portage/distfiles"

	// fstab mounts /usr/portage and /var/cache/distfiles on demand. /var/db/repos/gentoo leads to the first, and the
	// second is a link to /srv/distfiles, where mount mounts it.
	vdbtest.File(t, dir, "/etc/fstab", "server:/usr/portage /usr/portage nfs ro,noauto 0 0\n"+
		"server:/distfiles /var/cache/distfiles nfs ro,noauto 0 0\n")
	vdbtest.Link(t, dir, "/var/db/repos/gentoo", "/usr/portage")
	vdbtest.Link(t, dir, profile, "../../var/db/repos/gentoo/profiles/default/linux/amd64/23.0")
	vdbtest.Dir(t, dir, "/srv/distfiles")
	vdbtest.Link(t, dir, "/var/cache/distfiles", "/srv/distfiles")
	vdbtest.Link(t, dir, distfiles, "/var/cache/distfiles/missing")

	file, err := rules.Parse("portage.conf", strings.NewReader("/etc/portage/\n"))
	if err != nil {
		t.Fatal(err)
	}

	cfg := tree.config(t)
	cfg.Rules = append(cfg.Rules, file)
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n23 22 0:22 / " + dir + " rw - ext4 /dev/sdc1 rw\n"

	for _, test := range []struct {
		mounts string
		want   []string
	}{
		{"", []string{danglingLost}},
		{
			"24 23 0:23 / " + filepath.Join(dir, "srv", "distfiles") + " ro - nfs server:/distfiles ro\n",
			[]string{"broken " + distfiles + " [expected]", danglingLost},
		},
	} {
		cfg.MountInfo = lostfilestest.MountInfo(t, table+test.mounts)

		events, _ := scan(t, cfg)
		if got := broken(events); !slices.Equal(got, test.want) {
			t.Errorf("mounted %q: broken links %q; want %q", test.mounts, got, test.want)
		}
	}
}

func TestScanKeepsTheMountPointsOfFileSystemsThatAreNotMounted(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	vdbtest.File(t, dir, "/etc/fstab", "/dev/sdb1 /srv/backup ext4 noauto,noatime 0 2\n"+
		`server:/copies /srv/old\040copies nfs noauto 0 0`+"\n")
	vdbtest.Dir(t, dir, "/srv/backup")
	vdbtest.Dir(t, dir, "/srv/old copies")

	events, _ := scan(t, tree.config(t), "/srv")
	if len(events.lost) != 0 {
		t.Errorf("lost %q; want nothing", events.lost)
	}
}

func TestExplainTellsBrokenLinks(t *testing.T) {
	t.Parallel()

	_, cfg := linksFixture(t)

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name         string
		lost, broken bool
	}{
		{name: goneService, lost: true, broken: true},
		{name: recordedLink, lost: true, broken: true},
		{name: moduleLink, lost: true, broken: true},
		{name: kernelLink, lost: true, broken: true},
		// Broken, but in a directory that a rule hides outside /etc, where a scan does not look.
		{name: hiddenLink, lost: false, broken: true},
		{name: "/var/lock", lost: false, broken: false},
		{name: "/etc/systemd/system/multi-user.target.wants/kept.service", lost: false, broken: false},
	} {
		explanation, err := scanner.Explain(t.Context(), test.name)
		if err != nil {
			t.Fatal(err)
		}

		if explanation.Lost() != test.lost || explanation.Broken != test.broken {
			t.Errorf("Explain(%s): lost %t, broken %t; want %t, %t", test.name, explanation.Lost(),
				explanation.Broken, test.lost, test.broken)
		}
	}
}

func TestRemoveLeavesRecordedBrokenLinks(t *testing.T) {
	t.Parallel()

	tree, cfg := linksFixture(t)
	scanner, seen := lostInfo(t, cfg)

	_, err := scanner.Remove(t.Context(), recordedLink, seen[recordedLink])
	if !errors.Is(err, lostfiles.ErrNotLost) || !exists(t, tree.root, recordedLink) {
		t.Errorf("Remove(%s) = %v; want ErrNotLost, as a package records it", recordedLink, err)
	}

	_, err = scanner.Remove(t.Context(), goneService, seen[goneService])
	if err != nil || exists(t, tree.root, goneService) {
		t.Errorf("Remove(%s) = %v; want it gone", goneService, err)
	}
}
