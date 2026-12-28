package historycmd

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	upgrades = "[ebuild     U  ]"
	isNew    = "[ebuild  N     ]"
	newName  = "app-misc/new"
)

// pretended is what emerge -pv lists: a slot, a package without one, a sub-slot alone and a binary package with its
// build ID.
const pretended = `These are the packages that would be merged, in order:

Calculating dependencies ... done!

[ebuild     U  ] sys-devel/gcc-14.1.0-r2:14/14.1::gentoo [14.1.0-r1:14/14.1::gentoo] USE="cxx fortran" 86.435 KiB
[ebuild  N     ] app-misc/new-1::gentoo  0 KiB
[ebuild   R    ] dev-libs/icu-78.3:0/78.3::gentoo  USE="-static" 0 KiB
[binary     U  ] dev-lang/go-1.26.0-4::gentoo [1.25.1::gentoo] 0 KiB
[blocks b      ] <app-misc/old-2 ("<app-misc/old-2" is soft blocking app-misc/new-1)

Total: 4 packages (2 upgrades, 1 new, 1 reinstall, 1 binary), Size of downloads: 86.435 KiB
`

func TestQueueTellsTheSlotAndTheTimeOfEachMerge(t *testing.T) {
	t.Parallel()

	got, err := Queue(buildsRoot(t), strings.NewReader(pretended))
	want := []Merge{
		{
			Package: gccName + "-14.1.0-r2", Slot: gccName + ":14", Shown: upgrades, Running: "",
			Time: 100 * time.Minute, Known: true,
		},
		{
			Package: newName + "-1", Slot: newName + ":0", Shown: isNew, Running: "", Time: 0,
			Known: false,
		},
		{
			Package: "dev-libs/icu-78.3", Slot: "dev-libs/icu:0", Shown: "[ebuild   R    ]", Running: "", Time: 0,
			Known: false,
		},
		// go only merged built from its ebuild.
		{
			Package: "dev-lang/go-1.26.0", Slot: "dev-lang/go:0", Shown: "[binary     U  ]", Running: "", Time: 0,
			Known: false,
		},
	}

	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Queue = %+v, %v\nwant %+v", got, err, want)
	}

	if total := Total(got).String(); total != "about 1h40m0s for 1 of 4 packages, merged one after another" {
		t.Errorf("Total = %q", total)
	}
}

// A new system has no emerge log yet, and its merges show all the same.
func TestQueueWithoutALogTellsNoTimes(t *testing.T) {
	t.Parallel()

	got, err := Queue(vdbtest.Root(t, t.TempDir()), strings.NewReader("[ebuild  N     ] app-misc/new-1:2::gentoo\n"))
	want := []Merge{
		{
			Package: newName + "-1", Slot: newName + ":2", Shown: isNew, Running: "", Time: 0,
			Known: false,
		},
	}

	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Queue = %+v, %v; want %+v", got, err, want)
	}
}
