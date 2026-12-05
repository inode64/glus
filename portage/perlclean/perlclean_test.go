package perlclean_test

import (
	"debug/elf"
	"slices"
	"testing"

	"github.com/inode64/glus/portage/perlclean"
	"github.com/inode64/glus/portage/portagetest"
	"github.com/inode64/glus/portage/revdep/revdeptest"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

const (
	lib64   = "/usr/lib64/perl5/"
	vendor  = lib64 + "vendor_perl/"
	oldPerl = vendor + "5.42/"
	ioctl   = oldPerl + "asm/ioctl.ph"
	// unchanged is the checksum and the time of the files of CONTENTS, which nothing compares.
	unchanged = " 0 1"
)

// current is the Perl of the tests.
func current() perlclean.Perl {
	return perlclean.Perl{Version: "5.44", Archname: "x86_64-linux-thread-multi", Osname: "linux"}
}

func TestFindRebuildsWhatAnotherPerlInstalled(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	revdeptest.Object(t, tree.Dir, "/usr/lib64/libperl.so.5.44.0", elf.ELFCLASS64, "libperl.so.5.44")
	vdbtest.Link(t, tree.Dir, "/usr/lib64/libperl.so", "libperl.so.5.44.0")
	revdeptest.Object(t, tree.Dir, "/usr/bin/old-embed", elf.ELFCLASS64, "", "libperl.so.5.42", "libc.so.6")
	revdeptest.Object(t, tree.Dir, "/usr/bin/embed", elf.ELFCLASS64, "", "libperl.so.5.44")
	revdeptest.Object(t, tree.Dir, "/usr/lib/debug/usr/bin/embed.debug", elf.ELFCLASS64, "", "libperl.so.5.42")

	vdbtest.Install(t, tree.Dir, "dev-lang/perl-5.44.0", "0/5.44", "obj "+oldPerl+"Gone.pm"+unchanged)
	vdbtest.Install(t, tree.Dir, "dev-perl/Old-1", "0", "obj "+oldPerl+"Old.pm"+unchanged)
	vdbtest.Install(t, tree.Dir, "dev-perl/Current-1", "0", "dir "+vendor+"5.44",
		"obj "+vendor+"5.44/Current.pm"+unchanged, "obj "+vendor+"5.44/x86_64-linux-thread-multi/Current.so"+unchanged)
	vdbtest.Install(t, tree.Dir, "dev-perl/Arch-1", "2/2.1", "obj "+lib64+"5.44/x86_64-linux/Arch.pm"+unchanged)
	vdbtest.Install(t, tree.Dir, "dev-perl/Unslotted-1", "", "sym "+oldPerl+"Link.pm -> Old.pm 1")
	vdbtest.Install(t, tree.Dir, "perl-core/File-Temp-0.23", "0", "obj "+oldPerl+"File/Temp.pm"+unchanged)
	vdbtest.Install(t, tree.Dir, "perl-core/Lonely-1", "0", "obj "+vendor+"5.44/Lonely.pm"+unchanged)
	vdbtest.Install(t, tree.Dir, "virtual/perl-File-Temp-0.23", "0")
	vdbtest.Install(t, tree.Dir, "virtual/perl-Carp-1", "0")
	vdbtest.Install(t, tree.Dir, "app-misc/old-embed-1", "0", "obj /usr/bin/old-embed"+unchanged)
	vdbtest.Install(t, tree.Dir, "app-misc/embed-1", "0", "obj /usr/bin/embed"+unchanged,
		"obj /usr/lib/debug/usr/bin/embed.debug"+unchanged)

	plan, err := perlclean.Find(t.Context(), tree.Root(), current())
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"app-misc/old-embed:0", "dev-perl/Arch:2", "dev-perl/Old:0", "=dev-perl/Unslotted-1",
		"perl-core/File-Temp:0", "virtual/perl-File-Temp:0",
	}
	if !slices.Equal(plan.Rebuild, want) {
		t.Errorf("Rebuild = %q; want %q", plan.Rebuild, want)
	}

	if want := []string{"perl-core/File-Temp", "perl-core/Lonely"}; !slices.Equal(plan.PerlCore, want) {
		t.Errorf("PerlCore = %q; want %q", plan.PerlCore, want)
	}

	if want := []string{"virtual/perl-Carp", "virtual/perl-File-Temp"}; !slices.Equal(plan.Virtuals, want) {
		t.Errorf("Virtuals = %q; want %q", plan.Virtuals, want)
	}
}

func TestFindListsTheFilesLeftInTheDirectoriesOfOtherPerls(t *testing.T) {
	t.Parallel()

	tree := portagetest.New(t)
	vdbtest.Install(t, tree.Dir, "dev-lang/perl-5.44.0", "0/5.44")

	for _, name := range []string{
		oldPerl + "Hand.pm", ioctl, lib64 + "5.44/x86_64-linux/sys/ioctl.ph", lib64 + "5.44/Kept/Mine.pm",
		vendor + "5.44/Kept.pm", lib64 + "5.42/stray.ph",
	} {
		tree.File(name, "")
	}

	vdbtest.Link(t, tree.Dir, oldPerl+"Link.pm", "Hand.pm")
	// The same directories by another path count once.
	vdbtest.Link(t, tree.Dir, "/usr/lib/perl5", "../lib64/perl5")

	plan, err := perlclean.Find(t.Context(), tree.Root(), current())
	if err != nil {
		t.Fatal(err)
	}

	want := []perlclean.Leftover{
		{Path: lib64 + "5.44/x86_64-linux/sys/ioctl.ph", Known: true},
		{Path: oldPerl + "Hand.pm", Known: false},
		{Path: ioctl, Known: true},
	}
	if !slices.Equal(plan.Leftovers, want) {
		t.Errorf("Leftovers = %+v; want %+v", plan.Leftovers, want)
	}

	if len(plan.Rebuild) != 0 || len(plan.PerlCore) != 0 || len(plan.Virtuals) != 0 {
		t.Errorf("plan = %+v", plan)
	}
}
