package updatecmd

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/portage/portagetest"
)

const (
	oldNews    = "2020-01-01-old"
	plasmaNews = "2026-10-15-plasma68-retires-x11"
	extraNews  = "2026-11-01-extra-moves"
)

// newsFixture is a system with an unread news item of gentoo, and a sync that brings one of gentoo, with its
// title, and one of another repository, without its text. The unread items of a repository that is gone count
// for nothing.
func newsFixture(t *testing.T, command string) *fixture {
	t.Helper()

	tree := portagetest.New(t)
	tree.Repo("extra", "/var/db/repos/extra", portagetest.Main)
	tree.File(filepath.Join(portagetest.MainLocation, "metadata", "news", plasmaNews, plasmaNews+".en.txt"),
		"Title: Plasma 6.8 retires X11\nAuthor: Someone <someone@example.com>\nPosted: 2026-10-15\n\n"+
			"Title: not a header\n")
	tree.File(filepath.Join(newsDir, "news-gentoo.unread"), oldNews+"\n")
	tree.File(filepath.Join(newsDir, "news-removed.unread"), "2012-06-17-re-adding-overlay\n")

	fix := commandFixture(t, command, "")
	fix.sys.root = tree.Dir
	fix.behave(t, "emaint", `[ "$1 $2" != "-a sync" ] || {
	printf '%s\n' `+plasmaNews+` >>"`+filepath.Join(tree.Dir, newsDir, "news-gentoo.unread")+`"
	printf '%s\n' `+extraNews+` >"`+filepath.Join(tree.Dir, newsDir, "news-extra.unread")+`"
}`)

	return fix
}

func TestTheSummaryTellsTheNewsThatTheRunBrings(t *testing.T) {
	t.Parallel()

	fix := newsFixture(t, syncCommand)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertContains(t, got.stdout, "\nNew Gentoo news:\n  "+plasmaNews+": Plasma 6.8 retires X11\n  "+extraNews+": "+
		extraNews+" (extra)\nUnread Gentoo news: 3 (eselect news read)\n")
	assertLacks(t, got.stdout, oldNews, "re-adding", "not a header")
}

func TestTheNewsOfASharedTreeKeepTheirTitles(t *testing.T) {
	t.Parallel()

	// The run mounts the tree, which another host shares: the news are read before it is unmounted.
	fix := newsFixture(t, syncCommand)
	news := filepath.Join(fix.sys.root, portagetest.MainLocation, "metadata", "news")
	fix.behave(t, "findmnt", `case "$*" in *'--output TARGET'*) printf '%s\n' `+portagetest.MainLocation+` ;; esac`)
	fix.behave(t, umountFn, `mv "`+news+`" "`+news+`.away"`)

	mv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}

	fix.link(t, "bin/mv", mv)

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertContains(t, fix.read(t, "calls"), "\n"+umountFn+" "+portagetest.MainLocation+"\n")
	assertContains(t, got.stdout, "\n  "+plasmaNews+": Plasma 6.8 retires X11\n")
}

func TestTheSummaryCountsTheUnreadNews(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		command string
		args    []string
		want    bool
	}{
		{command: updateCommand, args: []string{noSync, noSec}, want: true},
		{command: maintainCommand, args: nil, want: true},
		// glus clean neither syncs nor merges.
		{command: cleanCommand, args: nil, want: false},
	} {
		fix := newsFixture(t, test.command)

		got := fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...)
		assertStatus(t, got, 0)
		assertLacks(t, got.stdout, "New Gentoo news")

		if told := strings.Contains(got.stdout, "\nUnread Gentoo news: 1 (eselect news read)\n"); told != test.want {
			t.Errorf("%s: told %v:\n%s", test.command, told, got.stdout)
		}
	}
}

func TestASystemWithoutNewsSaysNothingOfThem(t *testing.T) {
	t.Parallel()

	fix := commandFixture(t, syncCommand, "")
	fix.sys.root = portagetest.New(t).Dir

	got := fix.run(t, colorOff, quietFlag)
	assertStatus(t, got, 0)
	assertLacks(t, got.stdout, "news")
}
