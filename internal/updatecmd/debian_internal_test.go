package updatecmd

import (
	"slices"
	"testing"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/internal/cli"
)

// newDebianFixture is a fixture of a Debian system, whose glus.yml, in the directory of glus's settings there,
// holds conf.
func newDebianFixture(t *testing.T, conf string) *fixture {
	t.Helper()

	fix := newFixture(t, "")
	fix.sys.release = distro.Parse("ID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n")
	fix.write(t, "etc/glus/"+confFile, conf)

	return fix
}

func TestDebianRefusesTheOptionsOfPortage(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for _, args := range [][]string{
		{"--world"}, {"-Sb", onlyMode}, {"--exclude=sys-kernel/*"}, {"--rebuild", "dev-ruby"},
	} {
		got := fix.run(t, args...)
		assertStatus(t, got, cli.ExitUsage)
		assertContains(t, got.stderr, " is only for Gentoo")
	}
}

func TestDebianIgnoresTheSettingsOfGentoo(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "mount: false\nbinary: "+onlyMode+"\nclients: a b\nsync: false\n"+
		"hooks:\n  before_clients: /bin/true\n  before_sync: /bin/true\nhealthchecks:\n  webapps: "+pingURL+"\n"+
		"environment:\n  EMERGE_OPTS: -v\n")

	got := fix.run(t, "--help")
	assertStatus(t, got, cli.ExitOK)

	for _, name := range []string{
		"binary", "before_clients of the hooks", "clients", "EMERGE_OPTS of the environment", "mount",
		"webapps of the healthchecks",
	} {
		assertContains(t, got.stderr, "etc/glus/glus.yml: "+name+" is only for Gentoo, and is ignored")
	}

	assertLacks(t, got.stderr, "sync is only", "before_sync of the hooks")
	assertContains(t, got.stdout, "APT OPTIONS:", "(default: false)", `GLUS_BEFORE_SYNC: "/bin/true"`)
	assertLacks(t, got.stdout, "--world", "GLUS_BEFORE_CLIENTS", "PORTAGE_TMPDIR")
}

func TestDebianDescribesTheCommandsOfApt(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")

	for command, about := range map[string]string{
		syncCommand: "Update apt's package lists", cleanCommand: "keeping their configuration files",
		maintainCommand: "configure what dpkg left",
	} {
		fix.command = command

		got := fix.run(t, "--help")
		assertStatus(t, got, cli.ExitOK)
		assertContains(t, got.stdout, about)
		assertLacks(t, got.stdout, "--mount", "--binary", "Portage")
	}
}

// aptCall is how the runs call apt-get, before its arguments.
const aptCall = aptGetFn + " -q -o DPkg::Lock::Timeout=600 "

func TestDebianSyncUpdatesThePackageLists(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "hooks:\n  before_sync: "+hookFn+" before\n  after_sync: "+hookFn+" after\n")
	fix.command = syncCommand
	fix.fake(t, hookFn)
	fix.behave(t, aptGetFn, `env >>"$FAKES/environment"`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	want := []string{hookFn + " before", aptCall + "update", hookFn + " after"}
	if got := fix.calls(t, aptGetFn, hookFn, emergeFn, "emaint"); !slices.Equal(got, want) {
		t.Fatalf("calls = %q; want %q", got, want)
	}

	assertContains(t, fix.read(t, "environment"), "DEBIAN_FRONTEND=noninteractive\n", "UCF_FORCE_CONFFOLD=1\n",
		"NEEDRESTART_MODE=l\n")
}

func TestDebianSyncTriesAgainAfterAFailure(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "fetch_attempts: 3\n")
	fix.command = syncCommand
	// The mirror answers the second time.
	fix.behave(t, aptGetFn, `[ -e "$FAKES/answered" ] && exit 0; : >"$FAKES/answered"
echo "E: Some index files failed to download."; exit 100`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	if got := fix.calls(t, aptGetFn); len(got) != 2 {
		t.Fatalf("apt-get ran %q; want twice", got)
	}
}

func TestDebianCleanRemovesUnusedPackagesAndArchives(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		args []string
		want []string
	}{
		{args: nil, want: []string{aptCall + "-y autoremove", aptCall + "clean"}},
		{args: []string{pretendFlag}, want: []string{aptCall + "-s autoremove"}},
	} {
		fix := newDebianFixture(t, "")
		fix.command = cleanCommand

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, emergeFn, glusFn); !slices.Equal(got, test.want) {
			t.Errorf("glus clean %q ran %q; want %q", test.args, got, test.want)
		}
	}
}

func TestDebianCleanWaitsForTheLockOfDpkg(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		output string
		calls  int
		status int
	}{
		// unattended-upgrades holds the lock the first time.
		{output: "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812", calls: 3, status: 0},
		// A failure that waiting does not mend is not tried again.
		{output: "E: Unmet dependencies.", calls: 1, status: 100},
	} {
		fix := newDebianFixture(t, "")
		fix.command = cleanCommand
		fix.behave(t, aptGetFn, `[ -e "$FAKES/held" ] && exit 0; : >"$FAKES/held"; echo '`+test.output+`'; exit 100`)

		assertStatus(t, fix.run(t, colorOff, quietFlag), test.status)

		if got := fix.calls(t, aptGetFn); len(got) != test.calls {
			t.Errorf("after %q, apt-get ran %q; want %d calls", test.output, got, test.calls)
		}
	}
}

func TestDebianUpdateUpgradesWithApt(t *testing.T) {
	t.Parallel()

	const (
		upgrade = aptCall + "-y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold "
		dpkg    = dpkgFn + " --force-confdef --force-confold --configure -a"
	)

	for _, test := range []struct {
		conf string
		args []string
		want []string
	}{
		{
			conf: "", args: nil,
			want: []string{aptCall + "update", dpkg, upgrade + "dist-upgrade", aptCall + "check"},
		},
		{
			conf: "clean: true\nqcheck: true\nhooks:\n  before_compile: " + hookFn + " before\n" +
				"  after_compile: " + hookFn + " after\n",
			args: []string{"--no-sync"},
			want: []string{
				hookFn + " before", dpkg, upgrade + "dist-upgrade", aptCall + "-y autoremove", aptCall + "check",
				glusFn + " qcheck", hookFn + " after", aptCall + "clean",
			},
		},
		{conf: "clean: true\n", args: []string{pretendFlag}, want: []string{
			dpkgFn + " --no-act --force-confdef --force-confold --configure -a", aptCall + "-s dist-upgrade",
			aptCall + "-s autoremove",
		}},
		{conf: "", args: []string{fetchFlag}, want: []string{aptCall + "update", aptCall + "-d -y dist-upgrade"}},
		{conf: "", args: []string{"--no-check"}, want: []string{aptCall + "update", dpkg, upgrade + "dist-upgrade"}},
		{
			conf: "", args: []string{packagesOnlyFlag, "openssl libssl3t64"},
			want: []string{upgrade + "install --only-upgrade -- openssl libssl3t64"},
		},
	} {
		fix := newDebianFixture(t, test.conf)
		fix.fake(t, hookFn)

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, dpkgFn, hookFn, glusFn, emergeFn); !slices.Equal(got, test.want) {
			t.Errorf("glus update %q with %q ran %q; want %q", test.args, test.conf, got, test.want)
		}
	}
}

func TestDebianUpdateWaitsForTheLockOfDpkg(t *testing.T) {
	t.Parallel()

	fix := newDebianFixture(t, "")
	fix.behave(t, dpkgFn, `[ -e "$FAKES/held" ] && exit 0; : >"$FAKES/held"
echo 'dpkg: error: dpkg frontend lock was locked by <unknown> process with pid 19'; exit 2`)

	assertStatus(t, fix.run(t, colorOff, quietFlag), cli.ExitOK)

	if got := fix.calls(t, dpkgFn); len(got) != 2 {
		t.Fatalf("dpkg ran %q; want twice", got)
	}
}

func TestDebianMaintainConfiguresAndChecks(t *testing.T) {
	t.Parallel()

	const configure = " --force-confdef --force-confold --configure -a"

	for _, test := range []struct {
		args []string
		want []string
	}{
		{
			args: nil,
			want: []string{hookFn + " before", dpkgFn + configure, aptCall + "check", glusFn + " qcheck", hookFn + " after"},
		},
		{args: []string{pretendFlag}, want: []string{dpkgFn + " --no-act" + configure}},
		{args: []string{"--no-check"}, want: []string{hookFn + " before", dpkgFn + configure, hookFn + " after"}},
	} {
		// clean is for glus update and glus clean: glus maintain removes nothing.
		fix := newDebianFixture(t, "clean: true\nqcheck: true\nhooks:\n  before_compile: "+hookFn+" before\n"+
			"  after_compile: "+hookFn+" after\n")
		fix.command = maintainCommand
		fix.fake(t, hookFn)

		assertStatus(t, fix.run(t, append([]string{colorOff, quietFlag}, test.args...)...), cli.ExitOK)

		if got := fix.calls(t, aptGetFn, dpkgFn, hookFn, glusFn, emergeFn); !slices.Equal(got, test.want) {
			t.Errorf("glus maintain %q ran %q; want %q", test.args, got, test.want)
		}
	}
}
