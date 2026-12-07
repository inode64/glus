package lostfiles_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestDefaultScanJudgesTheEntriesOfRoot(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	news := []string{"file /notes.txt", "dir /stray"}

	vdbtest.File(t, dir, "/notes.txt", "left in /\n")
	vdbtest.File(t, dir, "/stray/data", "")
	// Expected by a "dir" rule, mounted, or made by the running system: not entered, and not lost.
	vdbtest.File(t, dir, "/mnt/backup/data", "")
	vdbtest.File(t, dir, "/srv/www/index.html", "")
	vdbtest.File(t, dir, "/proc/1/status", "")

	// The mount table of the fixture, and NFS on /srv.
	mountinfo := filepath.Join(t.TempDir(), "mountinfo")
	table := "22 1 0:21 / / rw - ext4 /dev/root rw\n" +
		"23 22 0:22 / " + dir + " rw - ext4 /dev/sdc1 rw\n" +
		"30 22 0:40 / " + dir + "/usr/portage rw shared:1 - nfs4 server:/portage rw\n" +
		"31 22 0:41 / " + dir + "/var/auto rw - autofs systemd-1 rw\n" +
		"33 22 0:43 / " + dir + "/srv rw - nfs4 server:/srv rw\n"

	err := os.WriteFile(mountinfo, []byte(table), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	cfg := tree.config(t)
	cfg.MountInfo = mountinfo

	extra, err := rules.Parse("top.conf", strings.NewReader("dir /mnt\n"))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Rules = append(cfg.Rules, extra)

	events, _ := scan(t, cfg)

	// The entries of / come in the order of their names, between the roots: /notes.txt and /stray after /etc.
	want := slices.Concat(lostfilestest.Lost[:1], news, lostfilestest.Lost[1:])
	if !slices.Equal(events.lost, want) {
		t.Fatalf("default scan:\n%s\nwant\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}

	if slices.ContainsFunc(events.skipped, func(line string) bool { return strings.HasPrefix(line, "/srv ") }) {
		t.Fatalf("default scan skipped /srv, which it does not read: %q", events.skipped)
	}

	// A scan of the paths it is given leaves / alone.
	events, _ = scan(t, cfg, "/usr")
	if slices.ContainsFunc(events.lost, func(line string) bool { return slices.Contains(news, line) }) {
		t.Fatalf("scan of /usr reports the entries of /: %q", events.lost)
	}
}

func TestExplainTellsWhatTheScanDoesNotReach(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()
	vdbtest.File(t, dir, "/notes.txt", "left in /\n")
	vdbtest.File(t, dir, "/stray/data", "")
	vdbtest.File(t, dir, "/mnt/backup/data", "")

	cfg := tree.config(t)

	extra, err := rules.Parse("top.conf", strings.NewReader("dir /mnt\n"))
	if err != nil {
		t.Fatal(err)
	}

	cfg.Rules = append(cfg.Rules, extra)

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Before a scan, as a default one: it judges /notes.txt and /stray, which it reports without entering, and
	// does not enter /mnt, which a "dir" rule expects.
	for name, lost := range map[string]bool{
		"/notes.txt": true, "/stray/data": true, "/mnt/backup/data": false, strayPath: true,
	} {
		explanation, explainErr := scanner.Explain(t.Context(), name)
		if explainErr != nil || explanation.Lost() != lost {
			t.Errorf("Explain(%s) before a scan: lost %t, %+v, %v", name, !lost, explanation, explainErr)
		}
	}

	// A scan of the paths it is given judges nothing else.
	var events recorder

	_, err = scanner.Scan(t.Context(), []string{"/usr"}, events.sink)
	if err != nil {
		t.Fatal(err)
	}

	for name, lost := range map[string]bool{"/notes.txt": false, "/stray/data": false, strayPath: true} {
		explanation, explainErr := scanner.Explain(t.Context(), name)
		if explainErr != nil || explanation.Lost() != lost {
			t.Errorf("Explain(%s) after a scan of /usr: lost %t, %+v, %v", name, !lost, explanation, explainErr)
		}
	}
}
