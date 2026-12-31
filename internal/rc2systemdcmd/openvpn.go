package rc2systemdcmd

import (
	"cmp"
	"context"
	"path"
	"regexp"
	"strings"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
	"github.com/inode64/glus/internal/unitfile"
)

const (
	openVPN = "openvpn"
	// vpnDir holds the configurations, and vpnHooks the scripts that OpenRC gives to the clients, which set the DNS.
	vpnDir   = "/etc/openvpn"
	vpnHooks = "/etc/openvpn/"
)

// underHome matches a file that the units of OpenVPN hide from it, among the options of its configuration.
var underHome = regexp.MustCompile(`(?m)^[^#;\n]*[\s"'](/home|/root|/run/user)/`)

// takeOpenVPN gives the service of OpenVPN the unit of its package that is for its role, and what makes it start with
// the configuration and the arguments of the script of Gentoo. The configuration stays where OpenRC reads it, so
// both inits can start the tunnel. It tells the unit, or empty without one, and why it cannot do as the script.
func (s *system) takeOpenVPN(ctx context.Context, item *service) (string, error) {
	instance := strings.TrimPrefix(item.name, openVPN+".")

	settings, err := openrc.Settings(ctx, s.root, item.name)
	if err != nil {
		return "", unitError("reads settings that glus cannot: one of them " + err.Error())
	}

	value := func(name string) string { return cmp.Or(settings.Environment[name], settings.Variables[name]) }
	dir := cmp.Or(value("VPNDIR"), vpnDir)
	file := path.Join(dir, instance+".conf")

	content, err := s.root.ReadFileLimit(file, unitfile.Limit)
	if err != nil {
		return "", unitError("reads " + file + ", which glus cannot")
	}

	options := openVPNOptions(string(content))
	client := options["remote"] && openRCYes(cmp.Or(value("DETECT_CLIENT"), "yes"))

	name := openVPN + "-server@" + instance + unitfile.ServiceSuffix
	if client {
		name = openVPN + "-client@" + instance + unitfile.ServiceSuffix
	}

	used, found := unitfile.Find(s.root, name)
	if !found || !unitfile.Name.MatchString(name) ||
		!strings.Contains(unitfile.Text(s.root, used.File), "\nType=notify\n") {
		return "", nil
	}

	switch script := path.Join(initsys.Scripts, openVPN); {
	case s.changed(script):
		return name, unitError("is not as its package installed it")
	case options["daemon"], options["config"], options["inetd"]:
		return name, unitError("reads " + file + ", which has the option daemon, config or inetd")
	case underHome.Match(content), underHome.MatchString(" " + dir + "/"):
		return name, unitError("reads files of a home, which the unit hides")
	}

	for _, hook := range []string{"-up.sh", "-down.sh"} {
		_, err = s.root.Lstat(vpnHooks + item.name + hook)
		if err == nil {
			return name, unitError("runs " + vpnHooks + item.name + hook)
		}
	}

	item.units = []unitfile.Unit{used}
	item.start = []string{
		"WorkingDirectory=" + unitfile.Specifiers(dir), "ExecStart=",
		"ExecStart=" + unitfile.CommandLine(openVPNArguments(dir, file, value("PEER_DNS"), client, options)),
	}
	s.settle(item)

	return name, nil
}

// openVPNArguments are those that the script of Gentoo gives to OpenVPN, in its order: the last one of an option
// wins. The unit needs no --daemon, and without SVCNAME the hooks do not call the script of OpenRC again.
func openVPNArguments(dir, file, peerDNS string, client bool, options map[string]bool) []string {
	args := []string{"/usr/sbin/openvpn", "--suppress-timestamps", "--config", file}

	if !options["cd"] {
		args = append(args, "--cd", dir)
	}

	if client {
		args = append(args, "--up-delay", "--up-restart", "--script-security", "2",
			"--up", vpnHooks+"up.sh", "--down-pre", "--down", vpnHooks+"down.sh")
	} else {
		for _, option := range []string{"user", "group"} {
			if !options[option] {
				args = append(args, "--"+option, openVPN)
			}
		}
	}

	if peerDNS != "" {
		args = append(args, "--setenv", "PEER_DNS", peerDNS)
	}

	return args
}

// openVPNOptions are the names of the options of the configuration text. Those of the certificates and the keys
// that it holds do not count.
func openVPNOptions(text string) map[string]bool {
	found := map[string]bool{}
	end := ""

	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)

		switch words := strings.Fields(line); {
		case end != "":
			if line == end {
				end = ""
			}
		// The script of OpenRC finds the options of these too.
		case line == "<connection>", line == "</connection>":
		case strings.HasPrefix(line, "<"):
			end = "</" + line[1:]
		case len(words) > 0:
			found[strings.TrimPrefix(words[0], "--")] = true
		}
	}

	return found
}

// openRCYes reports whether value is true under OpenRC's yesno rules.
func openRCYes(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "yes", "true", "on", "1":
		return true
	default:
		return false
	}
}
