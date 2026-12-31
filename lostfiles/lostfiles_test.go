package lostfiles_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
	"github.com/inode64/glus/lostfiles/lostfilestest"
	"github.com/inode64/glus/lostfiles/rules"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	strayPath     = "/usr/bin/stray"
	fifoPath      = "/etc/fifo"
	hostNamespace = "mnt:[1]"
	// selfNamespace is the link to the mount namespace of the scan.
	selfNamespace = "/proc/self/ns/mnt"
	// otherNamespace is a mount namespace that is not the scan's, as a container's.
	otherNamespace = "mnt:[2]"
	// daemonProc is the /proc entry of a daemon that holds files.
	daemonProc = "/proc/110"
	daemonPath = "/usr/sbin/daemond"
	// copiedPath is a lost file that processes which vouch for nothing hold open.
	copiedPath = "/usr/share/foo/leftover/sub/two"
	// serviceStat and sessionStat are /proc/PID/stat after the name of the program: tty_nr is the fifth field.
	serviceStat = "S 1 1 1 0 -1"
	sessionStat = "S 1 1 1 34816 -1"
	// readOnlyFD is the only descriptor of the services' /proc not open for writing, as its /proc/PID/fdinfo tells.
	readOnlyFD = "/proc/100/fd/6"

	openrcInit  = "openrc"
	systemdInit = "systemd"
)

type fixture struct {
	root      *fsroot.Root
	mountinfo string
}

func newFixture(t *testing.T) fixture {
	t.Helper()

	dir, mountinfo := lostfilestest.Tree(t)

	root := vdbtest.Root(t, dir)

	return fixture{root: root, mountinfo: mountinfo}
}

func (f fixture) config(t *testing.T) lostfiles.Config {
	t.Helper()

	file, err := rules.Parse("test.conf", strings.NewReader(lostfilestest.Rules))
	if err != nil {
		t.Fatal(err)
	}

	return lostfiles.Config{
		Root: f.root, Rules: []*rules.File{file}, Init: "", MountInfo: f.mountinfo, Strict: false, NoStateDirs: false,
		NoKeepDirs: false, NoKernels: false, NoTmpfiles: false, CrossMounts: false, Expand: false, DirSizes: false,
		ReportPruned: false, Force: false, InUse: false, AcceptOpen: false,
	}
}

type recorder struct {
	lost    []string
	pruned  []string
	skipped []string
	events  []lostfiles.Event
}

func (r *recorder) sink(event lostfiles.Event) error {
	r.events = append(r.events, event)

	switch event.Kind {
	case lostfiles.EventLost:
		line := event.Type.String() + " " + event.Path
		if len(event.Hints) > 0 {
			line += " [" + strings.Join(event.Hints, " ") + "]"
		}

		r.lost = append(r.lost, line)
	case lostfiles.EventPruned:
		r.pruned = append(r.pruned, event.Path+": "+event.Reason)
	case lostfiles.EventSkippedMount:
		r.skipped = append(r.skipped, event.Path+" "+event.Reason)
	case lostfiles.EventError:
		r.lost = append(r.lost, "error "+event.Path+": "+event.Err.Error())
	}

	return nil
}

func scan(t *testing.T, cfg lostfiles.Config, paths ...string) (*recorder, lostfiles.Summary) {
	t.Helper()

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	var events recorder

	summary, err := scanner.Scan(t.Context(), paths, events.sink)
	if err != nil {
		t.Fatal(err)
	}

	return &events, summary
}

func TestScanReportsLostPaths(t *testing.T) {
	t.Parallel()

	events, summary := scan(t, newFixture(t).config(t))

	if !slices.Equal(events.lost, lostfilestest.Lost) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(lostfilestest.Lost, "\n"))
	}

	wantSkipped := []string{"/usr/portage nfs4", "/var/auto autofs"}
	if !slices.Equal(events.skipped, wantSkipped) || len(events.pruned) != 0 {
		t.Fatalf("skipped = %q, pruned = %q", events.skipped, events.pruned)
	}

	if summary.Lost[lostfiles.TypeFile] != 3 || summary.Lost[lostfiles.TypeDir] != 4 || summary.Skipped != 2 ||
		summary.Errors != 0 || len(summary.Incomplete) != 0 || summary.Bytes != 3+5 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestStrictScanReportsEverythingUnrecorded(t *testing.T) {
	t.Parallel()

	cfg := newFixture(t).config(t)
	cfg.Strict = true

	events, _ := scan(t, cfg, "/usr/bin", "/usr/lib", "/var/lib", "/var/spool")

	want := []string{
		danglingLost,
		"symlink /usr/bin/eselected",
		"file /usr/bin/stray",
		"file /usr/bin/\xffname",
		"dir /usr/lib/modules",
		"file /var/lib/foo/state.db",
		"file /var/spool/foo/queued",
	}
	if !slices.Equal(events.lost, want) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

func TestScanTakesANestedPathOnce(t *testing.T) {
	t.Parallel()

	// /usr-old sorts between /usr and /usr/bin, which /usr holds all the same.
	tree := newFixture(t)
	vdbtest.Dir(t, tree.root.Dir(), "/usr-old")

	events, _ := scan(t, tree.config(t), "/usr", "/usr-old", "/usr/bin")

	if lost := slices.Compact(slices.Sorted(slices.Values(events.lost))); len(lost) != len(events.lost) {
		t.Errorf("lost, some twice:\n%s", strings.Join(events.lost, "\n"))
	}
}

func TestScanOfAPathBelowAPrunedDirectoryReportsNothing(t *testing.T) {
	t.Parallel()

	// /var/lib/foo is the state directory of app-misc/foo: what is below it is not lost, however it is scanned.
	tree := newFixture(t)
	vdbtest.File(t, tree.root.Dir(), "/var/lib/foo/cache/item", "i\n")

	events, _ := scan(t, tree.config(t), "/var/lib/foo/cache")
	if len(events.lost) > 0 {
		t.Errorf("lost below a pruned directory:\n%s", strings.Join(events.lost, "\n"))
	}
}

func TestScanEntersTheDirectoriesAboveALinkTarget(t *testing.T) {
	t.Parallel()

	// A package links to a program that it does not record: the directories that hold it are entered, and only
	// what else they hold is lost.
	tree := newFixture(t)
	vdbtest.Install(t, tree.root.Dir(), "app-misc/vendor-1", "0", "sym /usr/bin/vendor -> /opt/vendor/bin/run 1")
	vdbtest.File(t, tree.root.Dir(), "/opt/vendor/bin/run", "#!/bin/sh\n")
	vdbtest.File(t, tree.root.Dir(), "/opt/vendor/extra", "x\n")

	events, _ := scan(t, tree.config(t), "/opt")
	if want := []string{"file /opt/vendor/extra"}; !slices.Equal(events.lost, want) {
		t.Errorf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

func TestScanExplainsWhatItPrunes(t *testing.T) {
	t.Parallel()

	cfg := newFixture(t).config(t)
	cfg.ReportPruned = true
	cfg.DirSizes = true

	events, _ := scan(t, cfg, "/etc", "/usr/bin", "/usr/lib", "/usr/src", "/var/lib", "/var/spool")

	want := []string{
		"/etc/group: rule test.conf:2: /etc/group",
		"/etc/passwd: rule test.conf:1: /etc/passwd",
		"/usr/bin/eselected: link to /usr/bin/bash",
		"/usr/lib/modules/6.6.1-gentoo: modules of installed kernel 6.6.1-gentoo",
		"/usr/src/linux-6.6.1-gentoo: build tree of installed kernel 6.6.1-gentoo",
		"/var/lib/foo: state directory of app-misc/foo-1",
		"/var/spool/foo: state directory of app-misc/foo-1",
	}
	if !slices.Equal(events.pruned, want) {
		t.Fatalf("pruned:\n%s\nwant:\n%s", strings.Join(events.pruned, "\n"), strings.Join(want, "\n"))
	}

	for _, event := range events.events {
		if event.Path != "/usr/src/linux-6.6.2-gentoo" {
			continue
		}

		if event.Dir == nil || event.Dir.Bytes != 5 || event.Dir.Entries != 2 {
			t.Fatalf("build outputs summary = %+v", event.Dir)
		}
	}
}

func TestScanKeepsEveryKernelWhenBootIsNotMounted(t *testing.T) {
	t.Parallel()

	// fstab mounts /boot on demand, and the empty directory below it tells nothing of the kernels that boot.
	tree := newFixture(t)
	dir := tree.root.Dir()
	vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /boot ext2 noauto,noatime 1 2\n")

	err := os.Remove(filepath.Join(dir, "boot", "kernel-6.6.1-gentoo"))
	if err != nil {
		t.Fatal(err)
	}

	events, _ := scan(t, tree.config(t), "/usr/lib/modules")
	if len(events.lost) != 0 {
		t.Errorf("lost:\n%s\nwant nothing", strings.Join(events.lost, "\n"))
	}
}

const (
	noautoESP = "noauto"
	autofsESP = "autofs"
)

// bootConfig is that of a scan of the fixture with the file name, or the directory when it ends in "/", with the EFI
// system partition of /efi as esp tells, and without the image in /boot unless hasImage.
func bootConfig(t *testing.T, name, esp string, hasImage bool) lostfiles.Config {
	t.Helper()

	tree := newFixture(t)
	dir := tree.root.Dir()
	cfg := tree.config(t)

	if strings.HasSuffix(name, "/") {
		vdbtest.Dir(t, dir, name)
	} else {
		vdbtest.File(t, dir, name, "")
	}

	switch esp {
	case noautoESP:
		vdbtest.File(t, dir, "/etc/fstab", "/dev/sda1 /efi vfat noauto,noatime 0 2\n")
	case autofsESP:
		cfg.MountInfo = lostfilestest.MountInfo(t, "40 22 0:43 / "+dir+"/efi rw - autofs systemd-1 rw\n")
	}

	if !hasImage {
		err := os.Remove(tree.root.Host("/boot/kernel-6.6.1-gentoo"))
		if err != nil {
			t.Fatal(err)
		}
	}

	return cfg
}

// The entries of the boot loader and the unified kernel images may name their kernels in their own ways: none of the
// modules reads as lost while one does, nor when some entries cannot be read and only they may tell what boots.
func TestScanKeepsEveryKernelWithBootEntries(t *testing.T) {
	t.Parallel()

	const (
		none = "/boot/EFI/Linux/"
		old  = "dir /usr/lib/modules/5.0.0-old"
	)

	for _, test := range []struct {
		name, esp, want string
		hasImage        bool
	}{
		{name: "/boot/EFI/Linux/gentoo-5.0.0-old.efi", esp: "", want: "", hasImage: true},
		{name: "/efi/loader/entries/0123456789abcdef-5.0.0-old.conf", esp: "", want: "", hasImage: true},
		// Entries that each name the modules of a kernel tell which kernels boot, as the images do.
		{name: "/boot/EFI/Linux/gentoo-6.6.1-gentoo.efi", esp: "", want: old, hasImage: false},
		{name: "/boot/loader/entries/0123456789abcdef-6.6.1-gentoo.conf", esp: noautoESP, want: "", hasImage: true},
		{name: "/boot/EFI/EFI/Linux/gentoo-5.0.0-old.efi", esp: "", want: "", hasImage: true},
		{name: "/efi/loader/entries/rescue.conf", esp: "", want: "", hasImage: true},
		{name: "/efi/EFI/Linux/linux-6.6.1-gentoo-0123456789abcdef.efi", esp: "", want: "", hasImage: true},
		// The firmware boots the kernels beside the loaders of the EFI partition, where GRUB alone tells of none.
		{name: "/efi/EFI/Gentoo/kernel-5.0.0-old.efi", esp: "", want: "", hasImage: true},
		{name: "/boot/EFI/EFI/Gentoo/kernel-5.0.0-old.efi", esp: "", want: "", hasImage: true},
		{name: "/efi/EFI/Gentoo/vmlinuz-6.6.1-gentoo-old.efi", esp: "", want: "", hasImage: true},
		{name: "/efi/EFI/Gentoo/kernel-6.6.1-gentoo.efi", esp: "", want: old, hasImage: false},
		{name: "/efi/EFI/Gentoo/grubx64.efi", esp: "", want: old, hasImage: true},
		// The directory that bootctl install leaves empty, or the partition of GRUB, tells of no other kernel.
		{name: none, esp: "", want: old, hasImage: true},
		{name: none, esp: noautoESP, want: old, hasImage: true},
		{name: none, esp: noautoESP, want: "", hasImage: false},
		{name: none, esp: autofsESP, want: "", hasImage: false},
		{name: none, esp: "", want: old + "\ndir /usr/lib/modules/6.6.1-gentoo", hasImage: false},
	} {
		events, _ := scan(t, bootConfig(t, test.name, test.esp, test.hasImage), "/usr/lib/modules")
		if got := strings.Join(events.lost, "\n"); got != test.want {
			t.Errorf("%s, /efi %q, image %t: lost:\n%s\nwant:\n%s", test.name, test.esp, test.hasImage, got, test.want)
		}
	}

	// A directory beside the loaders that cannot be read, as this link to itself, may hold the kernels too.
	cfg := bootConfig(t, none, "", false)
	vdbtest.Link(t, cfg.Root.Dir(), "/efi/EFI/Gentoo", "Gentoo")

	events, _ := scan(t, cfg, "/usr/lib/modules")
	if len(events.lost) > 0 {
		t.Errorf("with a directory that cannot be read: lost:\n%s", strings.Join(events.lost, "\n"))
	}
}

func TestSystemdStateCountsOnlyUnderSystemd(t *testing.T) {
	t.Parallel()

	tests := []struct {
		init string
		want []string
	}{
		{init: systemdInit, want: nil},
		{init: openrcInit, want: []string{"dir /var/lib/systemd/coredump", "file /var/lib/systemd/random-seed"}},
	}
	for _, test := range tests {
		tree := newFixture(t)
		dir := tree.root.Dir()

		vdbtest.Install(t, dir, "sys-apps/systemd-261", "0", "dir /var/lib/systemd",
			"obj /var/lib/systemd/.keep_sys-apps_systemd-0 0 1")
		vdbtest.File(t, dir, "/var/lib/systemd/.keep_sys-apps_systemd-0", "")
		vdbtest.File(t, dir, "/var/lib/systemd/random-seed", "")
		vdbtest.File(t, dir, "/var/lib/systemd/coredump/core.1", "")

		cfg := tree.config(t)
		cfg.Init = test.init

		scanner, err := lostfiles.New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}

		if scanner.Info().Init != test.init {
			t.Fatalf("Info().Init = %q; want %q", scanner.Info().Init, test.init)
		}

		events, _ := scan(t, cfg, "/var/lib")
		if !slices.Equal(events.lost, test.want) {
			t.Fatalf("init %s, lost:\n%s\nwant:\n%s", test.init, strings.Join(events.lost, "\n"),
				strings.Join(test.want, "\n"))
		}
	}
}

func TestInitDetectsASystemdBoot(t *testing.T) {
	t.Parallel()

	for _, booted := range []bool{false, true} {
		tree := newFixture(t)
		dir := tree.root.Dir()

		// OpenRC is installed and /sbin/init is not systemd, as when the kernel command line names systemd.
		vdbtest.Install(t, dir, "sys-apps/openrc-0.62", "0", "obj /sbin/openrc 0 1")
		vdbtest.File(t, dir, "/sbin/init", "")

		want := openrcInit

		if booted {
			vdbtest.Dir(t, dir, "/run/systemd/system")

			want = systemdInit
		}

		scanner, err := lostfiles.New(t.Context(), tree.config(t))
		if err != nil {
			t.Fatal(err)
		}

		if scanner.Info().Init != want {
			t.Fatalf("booted by systemd %v: init %s; want %s", booted, scanner.Info().Init, want)
		}
	}
}

// tmpfilesFixture adds packages with tmpfiles.d files to the fixture tree, and what their entries create.
func tmpfilesFixture(t *testing.T) fixture {
	t.Helper()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Install(t, dir, "app-misc/bar-1", "0", "dir /usr/lib/tmpfiles.d", "obj /usr/lib/tmpfiles.d/bar.conf 0 1",
		"obj /usr/lib/tmpfiles.d/masked.conf 0 1")
	// Two packages record /var/lib/shared, so neither holds its data alone.
	vdbtest.Install(t, dir, "app-misc/baz-1", "0", "dir /var/lib/shared")
	vdbtest.Install(t, dir, "app-misc/qux-1", "0", "dir /var/lib/shared", "obj /usr/lib/tmpfiles.d/qux.conf 0 1")
	vdbtest.Install(t, dir, "sys-apps/systemd-261", "0", "obj /usr/lib/tmpfiles.d/systemd.conf 0 1")

	files := map[string]string{
		"/usr/lib/tmpfiles.d/bar.conf": "# bar\nd /var/lib/bar 0750 - - -\nd- /var/lib/shared\nf+ /var/log/bar.log\n" +
			"L /etc/bar.link - - - - /usr/bin/bash\nd %S/spec\nd /var/lib/%m\nz /var/lib/changed\nd /opt/bar/data\n" +
			"d /var/lib/both\n",
		// Entries of two packages create /var/lib/both.
		"/usr/lib/tmpfiles.d/qux.conf":     "d /var/lib/both\n",
		"/usr/lib/tmpfiles.d/masked.conf":  "d /var/lib/masked\n",
		"/usr/lib/tmpfiles.d/orphan.conf":  "d /var/lib/orphan\n",
		"/usr/lib/tmpfiles.d/systemd.conf": "f /var/log/sd.log\n",
		"/dev/null":                        "",
	}
	for _, name := range []string{
		"/var/lib/bar/state", "/var/lib/both/data", "/var/lib/shared/data", "/var/lib/spec/data", "/var/lib/masked/data",
		"/var/lib/orphan/data", "/var/lib/changed/data", "/var/log/bar.log", "/var/log/other.log", "/var/log/sd.log",
		"/opt/bar/data/file",
	} {
		files[name] = ""
	}

	for name, content := range files {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Link(t, dir, "/etc/bar.link", bashPath)
	vdbtest.Link(t, dir, "/etc/tmpfiles.d/masked.conf", "/dev/null")

	return tree
}

func TestTmpfilesEntriesOfPackagesAreExpected(t *testing.T) {
	t.Parallel()

	fixture := tmpfilesFixture(t)
	cfg := fixture.config(t)
	cfg.Init = openrcInit
	cfg.ReportPruned = true

	events, _ := scan(t, cfg, "/etc", "/opt", "/var/lib", "/var/log")

	want := []string{
		"special /etc/fifo",
		"dir /etc/tmpfiles.d",
		"file /opt/bar/data/file",
		"file /var/lib/both/data",
		"dir /var/lib/changed",
		"dir /var/lib/masked",
		"dir /var/lib/orphan",
		"file /var/lib/shared/data",
		"file /var/log/other.log",
		"file /var/log/sd.log",
	}
	if !slices.Equal(events.lost, want) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}

	for _, pruned := range []string{
		"/var/lib/bar: tmpfiles.d /usr/lib/tmpfiles.d/bar.conf:2 of app-misc/bar-1",
		"/var/lib/spec: tmpfiles.d /usr/lib/tmpfiles.d/bar.conf:6 of app-misc/bar-1",
	} {
		if !slices.Contains(events.pruned, pruned) {
			t.Fatalf("pruned does not hold %q:\n%s", pruned, strings.Join(events.pruned, "\n"))
		}
	}

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"/var/log/bar.log": "tmpfiles.d /usr/lib/tmpfiles.d/bar.conf:4 of app-misc/bar-1",
		"/opt/bar":         "parent of /opt/bar/data, tmpfiles.d /usr/lib/tmpfiles.d/bar.conf:9 of app-misc/bar-1",
		"/var/log/sd.log":  "",
	} {
		explanation, err := scanner.Explain(t.Context(), name)
		if err != nil || explanation.Expected != want {
			t.Fatalf("Explain(%q).Expected = %q, %v; want %q", name, explanation.Expected, err, want)
		}
	}

	cfg.NoTmpfiles = true

	events, _ = scan(t, cfg, "/opt", "/var/lib")
	for _, lost := range []string{"dir /opt/bar", "dir /var/lib/bar", "dir /var/lib/spec"} {
		if !slices.Contains(events.lost, lost) {
			t.Fatalf("with NoTmpfiles, lost does not hold %q:\n%s", lost, strings.Join(events.lost, "\n"))
		}
	}
}

func TestExpandReportsTheContentsOfLostDirectories(t *testing.T) {
	t.Parallel()

	cfg := newFixture(t).config(t)
	cfg.Expand = true

	events, _ := scan(t, cfg, "/usr/share")

	want := []string{
		"file /usr/share/foo/._cfg0000_a b.txt [config_protect_pending]",
		"dir /usr/share/foo/leftover",
		"file /usr/share/foo/leftover/one",
		"dir /usr/share/foo/leftover/sub",
		"file /usr/share/foo/leftover/sub/two",
	}
	if !slices.Equal(events.lost, want) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

func TestScanRefusesToRunDuringAMerge(t *testing.T) {
	t.Parallel()

	fixture := newFixture(t)
	vdbtest.Dir(t, fixture.root.Dir(), "/var/db/pkg/app-misc/-MERGING-bar-1")

	scanner, err := lostfiles.New(t.Context(), fixture.config(t))
	if err != nil {
		t.Fatal(err)
	}

	var events recorder

	_, err = scanner.Scan(t.Context(), nil, events.sink)
	if !errors.Is(err, lostfiles.ErrBusy) || !strings.Contains(err.Error(), "-MERGING-bar-1") {
		t.Fatalf("Scan() error = %v; want ErrBusy", err)
	}

	cfg := fixture.config(t)
	cfg.Force = true

	_, summary := scan(t, cfg, "/etc")
	if len(summary.Incomplete) != 0 {
		t.Fatalf("forced scan incomplete: %q", summary.Incomplete)
	}
}

func TestScanNoticesADatabaseChange(t *testing.T) {
	t.Parallel()

	fixture := newFixture(t)

	scanner, err := lostfiles.New(t.Context(), fixture.config(t))
	if err != nil {
		t.Fatal(err)
	}

	installed := false

	summary, err := scanner.Scan(t.Context(), []string{"/etc"}, func(lostfiles.Event) error {
		if !installed {
			vdbtest.Install(t, fixture.root.Dir(), "app-misc/new-1", "0", "dir /opt")

			installed = true
		}

		return nil
	})
	if err != nil || len(summary.Incomplete) != 1 || !strings.Contains(summary.Incomplete[0], "changed") {
		t.Fatalf("Scan() = %+v, %v; want an incomplete scan", summary, err)
	}
}

func TestScanCanceledBetweenEntries(t *testing.T) {
	t.Parallel()

	tree, cfg := linksFixture(t)
	for _, name := range []string{"one", "two"} {
		vdbtest.File(t, tree.root.Dir(), "/etc/flat/"+name, "")
		vdbtest.Link(t, tree.root.Dir(), "/etc/systemd/system/flat/"+name, "missing")
	}

	vdbtest.File(t, tree.root.Dir(), "/etc/single/one", "")

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{"/etc/flat", "/etc/systemd/system/flat", "/etc/single"} {
		ctx, cancel := context.WithCancel(t.Context())

		var paths []string

		summary, err := scanner.Scan(ctx, []string{dir}, func(event lostfiles.Event) error {
			paths = append(paths, event.Path)

			cancel()

			return nil
		})

		cancel()

		if !errors.Is(err, context.Canceled) || !slices.Equal(paths, []string{dir + "/one"}) ||
			!slices.Equal(summary.Incomplete, []string{"interrupted"}) {
			t.Errorf("Scan(%s) paths %v, incomplete %v, error %v", dir, paths, summary.Incomplete, err)
		}
	}
}

func TestScanStops(t *testing.T) {
	t.Parallel()

	fixture := newFixture(t)

	scanner, err := lostfiles.New(t.Context(), fixture.config(t))
	if err != nil {
		t.Fatal(err)
	}

	stop := errors.New("stop") //nolint:err113 // A one-off error identifies the sink's failure.

	_, err = scanner.Scan(t.Context(), nil, func(lostfiles.Event) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("Scan() error = %v; want the sink error", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = scanner.Scan(ctx, nil, func(lostfiles.Event) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan() error = %v; want context.Canceled", err)
	}
}

// modulesDir holds the modules of the installed kernel of the fixture.
const modulesDir = "/usr/lib/modules/6.6.1-gentoo"

func TestExplain(t *testing.T) {
	t.Parallel()

	fixture := newFixture(t)

	scanner, err := lostfiles.New(t.Context(), fixture.config(t))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct{ name, want string }{
		{name: "/bin/bash", want: "/usr/bin/bash owners=app-shells/bash-5.2_p37"},
		{name: "/etc/group", want: "/etc/group rule=/etc/group"},
		{name: "/var/lib/foo/state.db", want: "/var/lib/foo/state.db pruned=/var/lib/foo"},
		// The scan does not report the directory either, only what it holds.
		{name: modulesDir, want: modulesDir + " pruned=" + modulesDir},
		// Nor a link to a recorded file, as eselect makes them, unless strict.
		{name: "/usr/bin/eselected", want: "/usr/bin/eselected pruned=/usr/bin/eselected"},
		{name: "/usr/portage/profiles", want: "/usr/portage/profiles mount=/usr/portage nfs4"},
		{name: strayPath, want: strayPath},
		{name: "/var/cache", want: "/var/cache rule=dir /var/cache"},
		{name: "/usr/lib/modules/5.0.0-old/x", want: "/usr/lib/modules/5.0.0-old/x missing"},
	}
	for _, test := range tests {
		explanation, err := scanner.Explain(t.Context(), test.name)
		if err != nil {
			t.Fatal(err)
		}

		if got := describe(explanation); got != test.want {
			t.Fatalf("Explain(%q) = %q; want %q", test.name, got, test.want)
		}
	}

	info := scanner.Info()
	if !info.MergedUsr || !info.MountsKnown || info.Init != "" || info.Stats.Packages != 5 || info.RulesDigest == "" {
		t.Fatalf("Info() = %+v", info)
	}

	if len(scanner.Rules().Rules()) != 5 {
		t.Fatalf("Rules() = %+v", scanner.Rules().Rules())
	}
}

func describe(explanation lostfiles.Explanation) string {
	parts := []string{explanation.Path}

	for _, owner := range explanation.Owners {
		parts = append(parts, "owners="+owner.Package.String())
	}

	if explanation.Covered {
		prefix := ""
		if explanation.Rule.Known {
			prefix = "dir "
		}

		parts = append(parts, "rule="+prefix+explanation.Rule.Pattern)
	}

	if explanation.Pruned != "" {
		parts = append(parts, "pruned="+explanation.PrunedAt)
	}

	if explanation.Mount != "" {
		parts = append(parts, "mount="+explanation.Mount+" "+explanation.MountType)
	}

	if !explanation.Exists {
		parts = append(parts, "missing")
	}

	return strings.Join(parts, " ")
}

func TestInUseTellsWhoHoldsLostPaths(t *testing.T) {
	t.Parallel()

	fixture := newFixture(t)
	dir := fixture.root.Dir()

	// Process 100 runs bash, holds a lost file open and works in a lost directory; 200 runs in a container and 300
	// is a kernel thread.
	for name, target := range map[string]string{
		selfNamespace:      hostNamespace,
		"/proc/100/ns/mnt": hostNamespace,
		"/proc/100/exe":    "/usr/bin/bash (deleted)",
		"/proc/100/cwd":    "/usr/share/foo/leftover/sub",
		"/proc/100/fd/3":   strayPath,
		"/proc/100/fd/4":   "socket:[42]",
		"/proc/200/ns/mnt": otherNamespace,
		"/proc/200/exe":    bashPath,
		"/proc/200/fd/3":   "/var/cache/old/x",
		"/proc/300/ns/mnt": hostNamespace,
	} {
		vdbtest.Link(t, dir, name, target)
	}

	vdbtest.File(t, dir, "/proc/100/comm", "daemon\n")
	vdbtest.File(t, dir, "/proc/100/cmdline", "bash\x00-c\x00/usr/bin/bash\x00secret\x00")
	vdbtest.File(t, dir, "/proc/100/maps", "7f00-7f01 r-xp 00000000 08:01 12   /usr/share/foo/leftover/lib (deleted)\n")

	cfg := fixture.config(t)
	cfg.InUse = true

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	held := map[string]string{}

	_, err = scanner.Scan(t.Context(), nil, func(event lostfiles.Event) error {
		if len(event.OpenBy) > 0 {
			holder := event.OpenBy[0]
			held[event.Path] = fmt.Sprintf("%d %s %s %s %v %v", holder.PID, holder.Comm, holder.Exe, holder.Script,
				holder.Packages, event.Hints)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	want := "100 daemon /usr/bin/bash (deleted) /usr/bin/bash [app-shells/bash-5.2_p37] [in_use]"
	if len(held) != 2 || held[strayPath] != want || held["/usr/share/foo/leftover"] != want {
		t.Fatalf("held = %q; want stray and leftover held by %q", held, want)
	}

	explanation, err := scanner.Explain(t.Context(), strayPath)
	if err != nil || len(explanation.OpenBy) != 1 || explanation.OpenBy[0].PID != 100 {
		t.Fatalf("Explain() = %+v, %v", explanation.OpenBy, err)
	}
}

// services builds /proc for the tests of AcceptOpen and returns a configuration that turns it on.
//
// 100 is a service of app-misc/daemon: it writes a lost file, a file in a lost directory, a data file and a
// recorded one, and it reads, runs code and works in paths that stay lost. 200 is a shell running a script copied
// by hand, 300 the daemon run from a terminal, 400 a shell running a script of app-misc/foo, 500 a service in a
// container, 600 the scan itself and 700 a service that no package installed.
func services(t *testing.T) lostfiles.Config {
	t.Helper()

	fixture := newFixture(t)
	dir := fixture.root.Dir()

	vdbtest.Install(t, dir, "app-misc/daemon-1", "0", "obj "+daemonPath+" 0 1")
	vdbtest.Link(t, dir, "/proc/self", "600")

	for name, target := range serviceLinks() {
		vdbtest.Link(t, dir, name, target)

		if strings.Contains(name, "/fd/") {
			// O_LARGEFILE with O_RDONLY, or with O_WRONLY and O_APPEND.
			flags := map[bool]string{true: "0100000", false: "0102001"}[name == readOnlyFD]
			vdbtest.File(t, dir, strings.Replace(name, "/fd/", "/fdinfo/", 1), "pos:\t0\nflags:\t"+flags+"\n")
		}
	}

	for name, content := range map[string]string{
		"/proc/100/comm":    "daemond\n",
		"/proc/100/stat":    "100 (daemond (main)) " + serviceStat,
		"/proc/100/cmdline": "daemond\x00--state\x00/var/cache/old/data\x00",
		"/proc/100/maps": "7f00-7f01 rw-s 00000000 08:01 12   /var/cache/old/data\n" +
			"7f01-7f02 r--p 00000000 08:01 13   /usr/bin/\xffname\n" +
			"7f02-7f03 r-xp 00001000 08:01 13   /usr/bin/\xffname\n" +
			"7f03-7f04 r--s 00000000 08:01 14   " + copiedPath + "\n",
		"/proc/200/stat":    "200 (bash) " + serviceStat,
		"/proc/200/cmdline": "bash\x00" + copiedPath + "\x00",
		"/proc/300/stat":    "300 (daemond) " + sessionStat,
		"/proc/400/comm":    "sh\n",
		"/proc/400/stat":    "400 (sh) " + serviceStat,
		"/proc/400/cmdline": "sh\x00/usr/share/foo/a b.txt\x00",
		"/proc/500/stat":    "500 (daemond) " + serviceStat,
		"/proc/600/stat":    "600 (glus) " + serviceStat,
		"/proc/700/stat":    "700 (toold) " + serviceStat,
	} {
		vdbtest.File(t, dir, name, content)
	}

	cfg := fixture.config(t)
	cfg.AcceptOpen = true

	return cfg
}

// serviceLinks are the links of the /proc that services builds.
func serviceLinks() map[string]string {
	return map[string]string{
		"/proc/100/ns/mnt": hostNamespace,
		"/proc/100/exe":    daemonPath,
		"/proc/100/cwd":    "/usr/lib/modules/5.0.0-old",
		"/proc/100/fd/3":   strayPath,
		"/proc/100/fd/4":   "/usr/share/foo/leftover/one",
		"/proc/100/fd/5":   bashPath,
		readOnlyFD:         "/usr/lib/modules/5.0.0-old/y.ko",
		"/proc/200/ns/mnt": hostNamespace,
		"/proc/200/exe":    bashPath,
		"/proc/200/fd/3":   copiedPath,
		"/proc/300/ns/mnt": hostNamespace,
		"/proc/300/exe":    daemonPath,
		"/proc/300/fd/3":   "/usr/share/foo/._cfg0000_a b.txt",
		"/proc/400/ns/mnt": hostNamespace,
		"/proc/400/exe":    bashPath,
		"/proc/400/fd/1":   fifoPath,
		"/proc/500/ns/mnt": otherNamespace,
		"/proc/500/exe":    daemonPath,
		"/proc/500/fd/3":   "/usr/lib/modules/5.0.0-old/y.ko",
		"/proc/600/ns/mnt": hostNamespace,
		"/proc/600/exe":    daemonPath,
		"/proc/600/fd/1":   copiedPath,
		"/proc/700/ns/mnt": hostNamespace,
		"/proc/700/exe":    "/usr/local/sbin/toold",
		"/proc/700/fd/3":   copiedPath,
	}
}

func TestAcceptOpenTakesWhatServicesHoldAsRecorded(t *testing.T) {
	t.Parallel()

	events, _ := scan(t, services(t))

	want := []string{
		danglingLost,
		"file /usr/bin/\xffname",
		"dir /usr/lib/modules/5.0.0-old",
		"file /usr/share/foo/._cfg0000_a b.txt [config_protect_pending]",
		"dir /usr/share/foo/leftover/sub",
		"dir /usr/src/linux-6.6.2-gentoo [kernel_build_outputs]",
	}
	if !slices.Equal(events.lost, want) {
		t.Fatalf("lost:\n%s\nwant:\n%s", strings.Join(events.lost, "\n"), strings.Join(want, "\n"))
	}
}

func TestAcceptOpenExplainsWhichServiceHoldsAPath(t *testing.T) {
	t.Parallel()

	scanner, err := lostfiles.New(t.Context(), services(t))
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		strayPath: "held open by app-misc/daemon-1 (daemond, pid 100)",
		fifoPath:  "held open by app-misc/foo-1 (sh, pid 400)",
		bashPath:  "",
		leftover:  "parent of /usr/share/foo/leftover/one, held open by app-misc/daemon-1 (daemond, pid 100)",
	} {
		explanation, err := scanner.Explain(t.Context(), name)
		if err != nil || explanation.Expected != want || len(explanation.OpenBy) != 0 {
			t.Errorf("Explain(%s) = %q, %v, %v; want %q", name, explanation.Expected, explanation.OpenBy, err, want)
		}
	}
}

func TestAcceptOpenFindsAScriptFromTheWorkingDirectory(t *testing.T) {
	t.Parallel()

	// bash runs the lost file that it holds, named from its working directory: code copied by hand, which the
	// package of bash does not vouch for.
	cfg := services(t)
	dir := cfg.Root.Dir()

	for name, target := range map[string]string{
		"/proc/800/ns/mnt": hostNamespace, "/proc/800/exe": bashPath, "/proc/800/cwd": filepath.Dir(copiedPath),
		"/proc/800/fd/3": copiedPath,
	} {
		vdbtest.Link(t, dir, name, target)
	}

	vdbtest.File(t, dir, "/proc/800/fdinfo/3", "pos:\t0\nflags:\t0102001\n")
	vdbtest.File(t, dir, "/proc/800/stat", "800 (bash) "+serviceStat)
	vdbtest.File(t, dir, "/proc/800/cmdline", "bash\x00"+filepath.Base(copiedPath)+"\x00")

	scanner, err := lostfiles.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	explanation, err := scanner.Explain(t.Context(), copiedPath)
	if err != nil || explanation.Expected != "" {
		t.Errorf("Explain(%s) = %q, %v", copiedPath, explanation.Expected, err)
	}
}

func TestStrictTurnsAcceptOpenOff(t *testing.T) {
	t.Parallel()

	cfg := services(t)
	cfg.Strict = true

	events, _ := scan(t, cfg, "/usr/bin")
	if !slices.Contains(events.lost, "file "+strayPath) {
		t.Fatalf("lost = %q; want %s", events.lost, strayPath)
	}
}

// Trigger: a tmpfiles.d file or a unit of a package, or fstab, that cannot be read, as by a user or on a damaged disk:
// what it creates, or where it mounts, read as lost, and the scan did not say that it knew less.
func TestScanTellsTheConfigurationThatItCannotRead(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	for _, name := range []string{
		"/usr/lib/tmpfiles.d/conf.conf", "/usr/lib/systemd/system/conf.service", "/etc/tmpfiles.d", "/etc/fstab",
	} {
		tree := newFixture(t)
		dir := tree.root.Dir()

		vdbtest.Install(t, dir, "app-misc/conf-1", "0", "obj /usr/lib/tmpfiles.d/conf.conf 0 1",
			"obj /usr/lib/systemd/system/conf.service 0 1")
		vdbtest.File(t, dir, "/usr/lib/tmpfiles.d/conf.conf", "d /var/lib/conf\n")
		vdbtest.File(t, dir, "/usr/lib/systemd/system/conf.service", "[Service]\nStateDirectory=unit\n")
		vdbtest.File(t, dir, "/etc/tmpfiles.d/own.conf", "")
		vdbtest.File(t, dir, "/etc/fstab", "")

		cfg := tree.config(t)
		cfg.Init = systemdInit

		if _, summary := scan(t, cfg, "/usr/bin"); len(summary.Incomplete) > 0 {
			t.Errorf("all readable: incomplete %q", summary.Incomplete)
		}

		lock(t, tree.root.Host(name))

		_, summary := scan(t, cfg, "/usr/bin")

		want := []string{"cannot read " + name + ": what it expects reads as lost"}
		if !slices.Equal(summary.Incomplete, want) {
			t.Errorf("incomplete %q; want %q", summary.Incomplete, want)
		}

		scanner, seen := lostInfo(t, cfg)

		_, err := scanner.Remove(t.Context(), strayPath, seen[strayPath])
		if !errors.Is(err, lostfiles.ErrUnchecked) || !exists(t, tree.root, strayPath) {
			t.Errorf("%s unreadable: Remove(%s) = %v; want ErrUnchecked and the file kept", name, strayPath, err)
		}
	}
}

// Trigger: a PATH of the command line below a directory that the user cannot read, or through links in a loop: it was
// dropped as one that does not exist, so the scan of nothing was complete and clean, with exit status 0.
func TestScanTellsAPathThatItCannotReach(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.File(t, dir, "/opt/locked/app/file", "")
	vdbtest.Link(t, dir, "/opt/loop", "loop")

	lock(t, tree.root.Host("/opt/locked"))

	for _, name := range []string{"/opt/locked/app", "/opt/loop"} {
		_, summary := scan(t, tree.config(t), name)
		if want := []string{"1 paths could not be read"}; !slices.Equal(summary.Incomplete, want) {
			t.Errorf("scan of %s: incomplete %q; want %q", name, summary.Incomplete, want)
		}
	}

	if _, summary := scan(t, tree.config(t), "/none"); len(summary.Incomplete) > 0 {
		t.Errorf("scan of a missing path: incomplete %q; want nothing", summary.Incomplete)
	}
}

// Trigger: fstab mounts /boot without noauto, but it is not mounted: the root file system of another machine mounted
// for --root without its /boot, or a /boot unmounted by hand. The empty directory tells nothing of the kernels.
func TestScanKeepsEveryKernelWhenTheBootOfFstabIsNotMounted(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	vdbtest.File(t, tree.root.Dir(), "/etc/fstab", "/dev/sda1 /boot ext4 noatime 1 2\n")

	err := os.Remove(tree.root.Host("/boot/kernel-6.6.1-gentoo"))
	if err != nil {
		t.Fatal(err)
	}

	events, _ := scan(t, tree.config(t), "/usr/lib/modules")
	if len(events.lost) != 0 {
		t.Errorf("lost %q; want nothing", events.lost)
	}
}

// Trigger: /boot holds an image without a release in its name, as the vmlinuz that "make install" writes without
// installkernel, or a bzImage copied by hand: any of the kernels with modules may be the one that it boots.
func TestScanKeepsEveryKernelWithAnImageThatTellsNoRelease(t *testing.T) {
	t.Parallel()

	for _, image := range []string{"vmlinuz", "bzImage", "kernel.old", "vmlinuz-custom2", "kernel8.img"} {
		tree := newFixture(t)
		vdbtest.File(t, tree.root.Dir(), "/boot/"+image, "")

		events, _ := scan(t, tree.config(t), "/usr/lib/modules")
		if len(events.lost) != 0 {
			t.Errorf("/boot/%s: lost %q; want nothing", image, events.lost)
		}
	}

	// The image of a kernel whose modules are gone, a link and a configuration tell of no other kernel.
	tree := newFixture(t)
	vdbtest.File(t, tree.root.Dir(), "/boot/vmlinuz-5.4.1-gentoo", "")
	vdbtest.File(t, tree.root.Dir(), "/boot/config-custom", "")
	vdbtest.Link(t, tree.root.Dir(), "/boot/vmlinuz", "kernel-6.6.1-gentoo")

	events, _ := scan(t, tree.config(t), "/usr/lib/modules")
	if want := []string{"dir /usr/lib/modules/5.0.0-old"}; !slices.Equal(events.lost, want) {
		t.Errorf("lost %q; want %q", events.lost, want)
	}
}

// Trigger: a kernel copied to /boot by hand under a shorter name than its release, as kernel-6.6.2 for 6.6.2-gentoo, or
// without the hyphen: the modules of a kernel that boots, other than the running one, read as lost.
func TestScanKeepsEveryKernelWithAnImageThatTellsPartOfItsRelease(t *testing.T) {
	t.Parallel()

	const modules = "dir /usr/lib/modules/6.6.2-gentoo"

	for image, kept := range map[string]bool{
		"kernel-6.6.2": true, "vmlinuz-6.6.2.old": true, "bzImage-6.6": true, "kernel6.6.2-gentoo": true,
		"kernel-6.6.23": false, "kernel-6.6.2-gentoo": true, "kernel-5.4": false,
	} {
		tree := newFixture(t)
		vdbtest.File(t, tree.root.Dir(), "/usr/lib/modules/6.6.2-gentoo/modules.dep", "")
		vdbtest.File(t, tree.root.Dir(), "/boot/"+image, "")

		events, _ := scan(t, tree.config(t), "/usr/lib/modules")
		if slices.Contains(events.lost, modules) == kept {
			t.Errorf("/boot/%s: lost %q; want the modules of 6.6.2-gentoo kept: %t", image, events.lost, kept)
		}
	}
}

// Trigger: a file system that fstab mounts at boot is not mounted, as the disk of a nofail entry that is missing, or
// any of the tree of --root: its mount point, an empty directory that no package records, read as lost.
func TestScanKeepsTheMountPointsThatFstabMountsAtBoot(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.File(t, dir, "/etc/fstab", "/dev/sdb1 /var/vmail ext4 nofail 0 2\n/dev/sdb2 /data xfs defaults 0 0\n")
	vdbtest.Dir(t, dir, "/var/vmail")
	vdbtest.Dir(t, dir, "/data")

	events, _ := scan(t, tree.config(t))
	for _, line := range events.lost {
		if strings.HasSuffix(line, "/var/vmail") || strings.HasSuffix(line, "/data") {
			t.Errorf("%q is a mount point of fstab", line)
		}
	}
}

// Trigger: a line of type C of tmpfiles.d copies a directory, from its argument or from /usr/share/factory:
// systemd-tmpfiles creates everything that it holds, and only the directory itself was expected. What was put there
// besides is still lost.
func TestScanExpectsWhatTmpfilesCopies(t *testing.T) {
	t.Parallel()

	tree := newFixture(t)
	dir := tree.root.Dir()

	vdbtest.Install(t, dir, "app-misc/copy-1", "0", "obj /usr/lib/tmpfiles.d/copy.conf 0 1",
		"obj /usr/share/copy/skel dir/sub/file 0 1", "obj /usr/share/factory/etc/copy/file 0 1")

	for name, content := range map[string]string{
		"/usr/lib/tmpfiles.d/copy.conf": "C /etc/copied 0755 - - - /usr/share/copy/skel dir\nC! /etc/copy - - - -\n" +
			"C /etc/copied.conf - - - - /usr/share/copy/missing\n",
		"/usr/share/copy/skel dir/sub/file": "", "/usr/share/factory/etc/copy/file": "",
		"/etc/copied/sub/file": "", "/etc/copied/sub/own": "", "/etc/copy/file": "", "/etc/copied.conf": "",
	} {
		vdbtest.File(t, dir, name, content)
	}

	vdbtest.Link(t, dir, "/usr/share/copy/skel dir/link", "/usr/bin/bash")
	vdbtest.Link(t, dir, "/etc/copied/link", "/usr/bin/bash")

	events, _ := scan(t, tree.config(t), "/etc")
	if want := []string{"file /etc/copied/sub/own", "special /etc/fifo"}; !slices.Equal(events.lost, want) {
		t.Errorf("lost %q; want %q", events.lost, want)
	}
}
