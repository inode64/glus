package rc2systemdcmd

import (
	"os"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/initsys"
)

const (
	sshdConf = initsys.Settings + "/sshd"
	sshdDrop = initsys.Units + "/sshd.service.d/" + ownDropIn
)

// share writes a file that everyone reads.
func (f *fixture) share(t *testing.T, name, content string) {
	t.Helper()
	f.tree.File(name, "")

	err := atomicfile.Write(f.tree.Root().Host(name), []byte(content), nil)
	if err != nil {
		t.Fatal(err)
	}
}

func TestAUnitOfAPackageGetsTheSettingsOfOpenRC(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.share(t, sshdConf, "rc_need=\"net.lo broker hostname\"\nrc_after=upsd\nrc_use='!dns'\n"+
		"rc_ulimit=\"-n 65536\"\nexport SSD_NICELEVEL=-5 LANG=\"C.UTF-8\"\nEMPTY=\"\"\n")
	fix.tree.File("/etc/rc.conf", "rc_sshd_want=\"net\"\nrc_bridge_need=net\n")
	fix.tree.File(unitsDir+"bridge.service", "[Unit]\nDefaultDependencies=no\n"+wantedBy)

	status, stdout, stderr := fix.run(t)
	if status != cli.ExitOK || stderr != "" || strings.Contains(stdout, "UTF-8") ||
		strings.Contains(stdout, "do not read") ||
		!strings.Contains(stdout, "cannot give to their units:\n  bridge: rc_need=net\n") {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	const want = `# Written by glus rc2systemd, from the settings of the service sshd of OpenRC.
[Unit]
Requires=broker.service
Wants=network-online.target
After=broker.service nut.target network-online.target
[Service]
Nice=-5
LimitNOFILE=65536
Environment="LANG=C.UTF-8"
`

	if got := fix.read(t, sshdDrop); got != want {
		t.Errorf("the drop-in holds\n%s\nwant\n%s", got, want)
	}

	// Another run writes nothing, and one without the settings leaves the drop-in empty.
	before := fix.snapshot(t)
	fix.run(t)

	if fix.snapshot(t) != before {
		t.Error("another run changed the system")
	}

	fix.share(t, sshdConf, "")
	fix.tree.File("/etc/rc.conf", "")
	fix.run(t)

	if got, _, _ := strings.Cut(want, "[Unit]"); fix.read(t, sshdDrop) != got {
		t.Errorf("without settings, the drop-in holds\n%s", fix.read(t, sshdDrop))
	}
}

func TestVariablesOfAUnitOfAPackageStaySecret(t *testing.T) {
	t.Parallel()

	fix := newFixture(t)
	fix.tree.File(sshdConf, "export TOKEN=secret\n")

	status, stdout, _ := fix.run(t)
	if status != cli.ExitOK || strings.Contains(stdout, "secret") {
		t.Fatalf("run() = %d, stdout\n%s", status, stdout)
	}

	info, err := os.Stat(fix.tree.Root().Host(sshdDrop + envSuffix))
	if err != nil || info.Mode().Perm() != 0o600 || fix.read(t, sshdDrop+envSuffix) != "TOKEN=\"secret\"\n" ||
		!strings.HasSuffix(fix.read(t, sshdDrop), "\n[Service]\nEnvironmentFile="+sshdDrop+envSuffix+"\n") {
		t.Errorf("the drop-in holds\n%s\nand its variables %q, %v, %v", fix.read(t, sshdDrop),
			fix.read(t, sshdDrop+envSuffix), info, err)
	}
}

func TestSettingsThatAUnitCannotHaveAreTold(t *testing.T) {
	t.Parallel()

	for settings, want := range map[string]string{
		"SSHD_OPTS=-4\nrc_ulimit='-c 5'\n": "(SSHD_OPTS, runs ulimit -c 5)",
		"HOST=$(uname -n)\n":               "(runs uname)",
		"rc_after=sshd\nOPTS=1\n":          "(OPTS)",
	} {
		fix := newFixture(t)
		fix.opts.pretend = true
		fix.share(t, sshdConf, settings)

		_, stdout, _ := fix.run(t)
		if !strings.Contains(stdout, "\n  /etc/conf.d/sshd "+want+", by sshd.service\n") ||
			strings.Contains(stdout, sshdDrop) {
			t.Errorf("with %q, run() does not tell %q in\n%s", settings, want, stdout)
		}
	}
}
