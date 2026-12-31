package rc2systemdcmd

import (
	"path"

	"github.com/inode64/glus/internal/unitfile"
	"github.com/inode64/glus/portage/config"
)

const (
	dcc = "dcc"
	// dccSettings tells the script of DCC which of its daemons to start.
	dccSettings = "/etc/dcc/dcc_conf"
)

// takeDCC gives the service of DCC the unit of its interface when that is the only daemon that its settings start,
// and tells whether it did. The unit alone would start the daemon without the arguments that the settings hold,
// which the program of the script gives it.
func (s *system) takeDCC(item *service) bool {
	settings, err := config.ReadVars(s.root, dccSettings, nil)
	if err != nil {
		return false
	}

	program := path.Join(settings["DCC_LIBEXEC"], "start-dccifd")
	used, found := unitfile.Find(s.root, "dccifd.service")

	_, err = s.root.Stat(program)
	if err != nil || !found || settings["DCCIFD_ENABLE"] != "on" || settings["DCCD_ENABLE"] == "on" ||
		settings["GREY_ENABLE"] == "on" || settings["DCCM_ENABLE"] == "on" {
		return false
	}

	item.units = []unitfile.Unit{used}
	// The program asks who runs it, which systemd does not tell to a service of root.
	item.start = []string{"Environment=USER=root", "ExecStart=", "ExecStart=" + unitfile.CommandLine([]string{program})}
	s.settle(item)

	return true
}
