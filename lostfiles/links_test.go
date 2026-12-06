package lostfiles_test

import (
	"errors"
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
	moduleLink   = "/usr/lib/modules/6.6.1-gentoo/stale"
	hiddenLink   = "/usr/share/hidden/sub/dead"
	// danglingLost is the broken link of the fixture that no package records, as a scan reports it.
	danglingLost = "broken /usr/bin/dangling"
)

// linksFixture adds to the fixture broken links that a package records or that a rule or a policy expects, and
// returns a configuration whose rules hide them.
func linksFixture(t *testing.T) (fixture, lostfiles.Config) {
	t.Helper()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Install(t, dir, "app-misc/links-1", "0", "sym "+recordedLink+" -> missing-target 1",
		"sym /var/lock -> /run/lock 1")
	vdbtest.Link(t, dir, recordedLink, "missing-target")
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
