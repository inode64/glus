package rc2systemdcmd

import (
	"strings"
	"testing"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

func TestGo2RTCUsesTheNameOfItsConfiguration(t *testing.T) {
	t.Parallel()

	const template = unitsDir + "go2rtc@.service"

	fix := newFixture(t)
	fix.install(t, "media-video/go2rtc-1.9", "", initsys.Scripts+"/go2rtc", template)
	fix.tree.File(template, "[Unit]\nDescription=Camera %I\n[Service]\n"+
		"ExecStart=/usr/bin/go2rtc -config /etc/go2rtc/%i.yaml\n[Install]\nWantedBy=multi-user.target\n")
	fix.tree.File("/etc/go2rtc/go2rtc.yaml", "streams: {}\n")
	fix.tree.File("/etc/go2rtc/front-door.yaml", "streams: {}\n")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/go2rtc.front-door", "go2rtc")
	fix.start(t, "default", "go2rtc", "go2rtc.front-door")

	status, stdout, stderr := fix.run(t)
	if status != 0 || stderr != "" {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	for _, name := range []string{"go2rtc@go2rtc.service", "go2rtc@front-door.service"} {
		target, err := fix.tree.Root().Readlink(wants + name)
		if err != nil || target != template {
			t.Errorf("%s leads to %q, %v; want %q", name, target, err, template)
		}
	}
}

func TestOpenVPNRole(t *testing.T) {
	t.Parallel()

	for config, want := range map[string]string{
		"# server\n client  # vpn\n<auth-user-pass>\nserver\nsecret\n</auth-user-pass>\n": vpnClient,
		"; client\nserver-bridge\n":   vpnServer,
		"--mode server\n":             vpnServer,
		"remote peer\n":               "",
		"client\nmode server\n":       "",
		"client\nconfig other.conf\n": "",
		"client\n<secret>\n":          "",
	} {
		if got := openVPNRole(config); got != want {
			t.Errorf("openVPNRole(%q) = %q; want %q", config, got, want)
		}
	}
}

func TestOpenVPNHintKeepsTheServiceBlocked(t *testing.T) {
	t.Parallel()

	const (
		service = "openvpn.office"
		file    = "/etc/openvpn/office.conf"
		unit    = "openvpn-client@office.service"
	)

	fix := newFixture(t)
	fix.install(t, "net-vpn/openvpn-2.7", "", initsys.Scripts+"/openvpn",
		unitsDir+"openvpn-client@.service", unitsDir+"openvpn-server@.service")
	vdbtest.Link(t, fix.tree.Dir, initsys.Scripts+"/"+service, "openvpn")
	fix.start(t, "default", service)
	fix.tree.File(file, "client\n<auth-user-pass>\nuser\nsecret\n</auth-user-pass>\n")
	fix.tree.File(unitsDir+"openvpn-client@.service", "[Service]\nWorkingDirectory=/etc/openvpn/client"+
		"\nExecStart=/usr/sbin/openvpn --config %i.conf\n[Install]\nWantedBy=multi-user.target\n")
	before := fix.snapshot(t)

	status, stdout, stderr := fix.run(t)
	if status != exitBlocked || stderr != "" || strings.Contains(stdout, "secret") || fix.snapshot(t) != before {
		t.Fatalf("run() = %d, stderr %q, stdout\n%s", status, stderr, stdout)
	}

	for _, want := range []string{file, "/etc/openvpn/client/office.conf", "--unit " + service + "=" + unit} {
		if !strings.Contains(stdout, want) {
			t.Errorf("run() does not tell %q in\n%s", want, stdout)
		}
	}

	fix.tree.File(initsys.Settings+"/"+service, "VPNDIR=/etc/other\n")

	status, stdout, _ = fix.run(t)
	if status != exitBlocked || strings.Contains(stdout, unit) {
		t.Errorf("run() with a different VPNDIR = %d, stdout\n%s", status, stdout)
	}

	fix.tree.File(initsys.Settings+"/"+service, "")
	vdbtest.Link(t, fix.tree.Dir, initsys.Units+"/"+unit, masked)

	status, stdout, _ = fix.run(t)
	if status != exitBlocked || strings.Contains(stdout, unit) {
		t.Errorf("run() with a masked unit = %d, stdout\n%s", status, stdout)
	}
}
