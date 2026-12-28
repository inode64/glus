package historycmd

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// The merges that buildsLog leaves running, as glus status tells them at 1h48m20s after gcc began.
const (
	followGCC = "Merge of sys-devel/gcc-14.1.0-r2 (1 of 3), for 1h48m20s: about 11m40s left by the longest of its " +
		"last 3 merges of 14.1.0"
	followGo = "Merge of dev-lang/go-1.25.2 (2 of 3), for 1h48m10s: 1h47m49s past the longest of its last 2 merges " +
		"of older versions"
	followOld = "Unmerge of app-misc/old-1, for 1h48m0s: how long is left is unknown: no unmerge of it to go by"
)

func buildsRoot(t *testing.T) *fsroot.Root {
	t.Helper()

	root, err := fsroot.New(buildsTree(t))
	if err != nil {
		t.Fatal(err)
	}

	return root
}

func TestFollowTellsWhatRunsAndWhatIsLeft(t *testing.T) {
	t.Parallel()

	root := buildsRoot(t)
	// The command lists the two merges that run, a slot of gcc that has not begun and a package that never merged.
	listed := `These are the packages that would be merged, in order:

[ebuild     U  ] sys-devel/gcc-14.1.0-r2:14::gentoo [14.1.0-r1:14::gentoo] USE="cxx fortran" 86.435 KiB
[ebuild     U  ] dev-lang/go-1.25.2::gentoo [1.25.1::gentoo]
[ebuild  NS    ] sys-devel/gcc-15.0.0:15::gentoo  USE="cxx" 90 KiB
[binary  N     ] app-misc/new-1::gentoo

>>> Emerging (1 of 4) sys-devel/gcc-14.1.0-r2::gentoo
`
	began := time.Unix(1700600000, 0)

	const afterThem = "about 1h40m0s for 1 of 2 packages, merged one after another"

	all := []string{followGCC, followGo, followOld}

	for _, test := range []struct {
		since      time.Time
		proc       string
		left       string
		running    []string
		privileged bool
	}{
		{proc: fakeProc(t), privileged: true, since: began, running: all, left: afterThem},
		// Root sees nothing building: the merges that began failed, and are not left either.
		{proc: t.TempDir(), privileged: true, since: began, running: nil, left: afterThem},
		{proc: t.TempDir(), privileged: false, since: began, running: all, left: afterThem},
		// What began before the command is of another one, though the log tells the second only.
		{
			proc: t.TempDir(), privileged: false, since: time.Unix(1700600020, 900), running: all[1:],
			left: "about 3h20m0s for 2 of 3 packages, merged one after another",
		},
	} {
		progress, err := follow(root, builds(t, listed, test.proc, test.privileged), test.since, nil)
		if err != nil || !slices.Equal(progress.Running, test.running) || progress.Left.String() != test.left {
			t.Errorf("follow since %s, privileged %t = %q, left %q, %v", test.since, test.privileged, progress.Running,
				progress.Left, err)
		}
	}

	// A command that lists nothing leaves nothing.
	progress, err := follow(root, builds(t, "Calculating dependencies... done!\n", t.TempDir(), true), began, nil)
	if err != nil || progress.Left.Packages != 0 || len(progress.Running) != 0 || len(progress.Queue) != 0 {
		t.Errorf("follow without a list = %+v, %v", progress, err)
	}
}

func TestFollowTellsTheQueue(t *testing.T) {
	t.Parallel()

	// go, which runs, and gcc, one slot of which does, come before what has not begun.
	const listed = `[ebuild  N     ] app-misc/new-1::gentoo
[ebuild     U  ] sys-devel/gcc-14.1.0-r2:14::gentoo [14.1.0-r1:14::gentoo]
[ebuild  NS    ] sys-devel/gcc-15.0.0:15::gentoo
[ebuild     U  ] dev-lang/go-1.25.2::gentoo [1.25.1::gentoo]
`

	_, gccSoFar, _ := strings.Cut(followGCC, ", ")
	_, goSoFar, _ := strings.Cut(followGo, ", ")

	// No process shows gcc nor go, between two phases, but the command tells that it builds them.
	progress, err := follow(buildsRoot(t), builds(t, listed, t.TempDir(), true), time.Unix(1700600000, 0),
		[]string{gccName + "-14.1.0-r2", goName + "-1.25.2"})
	want := []Merge{
		{
			Package: gccName + "-14.1.0-r2", Slot: gccName + ":14", Shown: upgrades, Running: gccSoFar,
			Time: 11*time.Minute + 40*time.Second, Known: true,
		},
		// It is past what it was expected to take.
		{
			Package: goName + "-1.25.2", Slot: goName + ":0", Shown: upgrades, Running: goSoFar, Time: 0,
			Known: true,
		},
		{Package: newName + "-1", Slot: newName + ":0", Shown: isNew, Running: "", Time: 0, Known: false},
		{
			Package: gccName + "-15.0.0", Slot: gccName + ":15", Shown: "[ebuild  NS    ]", Running: "",
			Time: 100 * time.Minute, Known: true,
		},
	}

	if err != nil || !slices.Equal(progress.Queue, want) {
		t.Errorf("queue %+v, %v\nwant  %+v", progress.Queue, err, want)
	}
}

func TestFollowGoesByTheListOfWhatEmergeGoesOnWith(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/var/log/emerge.log", "1700000000:  >>> emerge (1 of 1) app-misc/a-1 to /\n"+
		"1700000100:  ::: completed emerge (1 of 1) app-misc/a-1 to /\n"+
		"1700600000:  *** emerge --verbose --keep-going --update world\n"+
		"1700600001:  >>> emerge (1 of 5) app-misc/bad-3.1 to /\n"+
		"1700600002:  >>> emerge (2 of 5) app-misc/bad-4.1 to /\n"+
		"1700600010:  >>> emerge (1 of 2) app-misc/b-2 to /\n")

	// emerge dropped needsbad with bad, and lists again what it goes on with; the line of a progress bar is long.
	listed := "[ebuild     U  ] app-misc/bad-3.1:3::gentoo [3.0:3::gentoo]\n" +
		"[ebuild     U  ] app-misc/bad-4.1:4::gentoo [4.0:4::gentoo]\n" +
		"[ebuild     U  ] app-misc/needsbad-2::gentoo [1::gentoo]\n" +
		"[ebuild     U  ] app-misc/b-2::gentoo [1::gentoo]\n" +
		"[ebuild     U  ] app-misc/a-2::gentoo [1::gentoo]\n" + strings.Repeat("progress\r", 1<<17) + "\n" +
		"%s"
	again := "*** Resuming merge...\n\n[ebuild     U  ] app-misc/b-2::gentoo [1::gentoo]\n" +
		"[ebuild     U  ] app-misc/a-2::gentoo [1::gentoo]\n"

	for _, test := range []struct {
		resumed string
		want    int
	}{{"", 2}, {again, 1}} {
		progress, err := follow(vdbtest.Root(t, dir), host{
			now: time.Unix(1700600050, 0), stdin: strings.NewReader(fmt.Sprintf(listed, test.resumed)),
			proc: t.TempDir(), privileged: true,
		}, time.Unix(1700600000, 0), nil)
		if err != nil || progress.Left.Packages != test.want {
			t.Errorf("%q: left %+v, %v; want %d packages", test.resumed, progress.Left, err, test.want)
		}
	}
}

func TestEstimateAddsUpTheMergesAsTheLastOfEachWas(t *testing.T) {
	t.Parallel()

	names := []string{"sys-devel/gcc-14.1.0-r3", "dev-lang/go-1.25.3", "app-misc/never-1"}
	versions := make([]atom.CPV, 0, len(names))

	for _, name := range names {
		cpv, err := atom.ParseCPV(name)
		if err != nil {
			t.Fatal(err)
		}

		versions = append(versions, cpv)
	}

	// gcc merged last from its binary package, in a minute, and go built in 10s and 21s.
	forecast, err := Estimate(buildsRoot(t), versions)
	if err != nil || forecast.String() != "about 1m16s for 2 of 3 packages, merged one after another" {
		t.Errorf("Estimate = %q, %v", forecast, err)
	}

	forecast, err = Estimate(buildsRoot(t), versions[2:])
	if err != nil || forecast.String() != "unknown: 1 package has no merge to go by" {
		t.Errorf("Estimate of a package that never merged = %q, %v", forecast, err)
	}

	forecast, err = Estimate(buildsRoot(t), versions[1:2])
	if err != nil || forecast.String() != "about 16s for 1 package, merged one after another" {
		t.Errorf("Estimate of a package = %q, %v", forecast, err)
	}

	empty, err := fsroot.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	_, err = Estimate(empty, versions)
	if err == nil {
		t.Error("Estimate without an emerge log gave no error")
	}
}
