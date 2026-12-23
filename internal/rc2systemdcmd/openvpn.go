package rc2systemdcmd

import (
	"path"
	"slices"
	"strings"
)

const (
	openVPN   = "openvpn"
	vpnDir    = "/etc/openvpn"
	vpnClient = "client"
	vpnServer = "server"
)

// openVPNHint only suggests a unit. The Gentoo script sets up DNS and up/down hooks for clients, and may drop
// privileges for servers. Selecting a template alone would silently lose those settings.
func (s *system) openVPNHint(name string) string {
	instance := strings.TrimPrefix(name, openVPN+".")
	if name != openVPN && instance == name {
		return ""
	}

	for _, service := range slices.Compact([]string{openVPN, name}) {
		vars, err := s.conf(service)
		if err != nil || vars["VPNDIR"] != "" && vars["VPNDIR"] != vpnDir {
			return ""
		}
	}

	file := instance + ".conf"
	source := path.Join(vpnDir, file)

	info, err := s.root.Stat(source)
	if err != nil || !info.Mode().IsRegular() || info.Size() > unitLimit {
		return ""
	}

	role := openVPNRole(unitText(s.root, source))
	if role == "" {
		return ""
	}

	nameOfUnit := "openvpn-" + role + "@" + instance + serviceSuffix

	used, found := findUnit(s.root, nameOfUnit)
	if !found || !unitName.MatchString(nameOfUnit) {
		return ""
	}

	dir := path.Join(vpnDir, role)

	text := unitText(s.root, used.file)
	if !strings.Contains(text, "\nWorkingDirectory="+dir+"\n") || !strings.Contains(text, "--config %i.conf") {
		return ""
	}

	return "OpenRC reads " + source + ". " + nameOfUnit + " expects " + path.Join(dir, file) +
		". Check relative paths, DNS, hooks and privileges before using --unit " + name + "=" + nameOfUnit
}

// openVPNRole requires an explicit, unambiguous mode. A remote alone can also name a peer. Ignore inline
// credentials and certificates, and leave configurations that include other files to the administrator.
func openVPNRole(text string) string {
	var (
		client, server bool
		end            string
	)

	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if end != "" {
			if line == end {
				end = ""
			}

			continue
		}

		if strings.HasPrefix(line, "<") {
			end = "</" + line[1:]

			continue
		}

		words := strings.Fields(strings.TrimPrefix(line, "--"))
		if len(words) == 0 {
			continue
		}

		switch words[0] {
		case "config":
			return ""
		case vpnClient:
			client = true
		case vpnServer, "server-bridge":
			server = true
		case "mode":
			server = server || len(words) > 1 && words[1] == vpnServer
		}
	}

	switch {
	case end != "", client == server:
		return ""
	case client:
		return vpnClient
	default:
		return vpnServer
	}
}
