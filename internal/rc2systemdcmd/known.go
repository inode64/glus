package rc2systemdcmd

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/initsys"
	"github.com/inode64/glus/internal/openrc"
)

const (
	phpFPM = "php-fpm"
	dcc    = "dcc"
	// dccSettings tells the script of DCC which of its daemons to start.
	dccSettings = "/etc/dcc/dcc_conf"
)

// follow tells what the script of the service starts. The one of PHP-FPM reads what a test of the settings tells,
// only to show it, so glus knows what it does while it is as its package installed it.
func (s *system) follow(ctx context.Context, item *service) (*openrc.Daemon, error) {
	// php8.4_shop has its settings in fpm-php8.4_shop and the program of php8.4.
	slot := strings.TrimPrefix(item.name, phpFPM+"-")
	program, _, _ := strings.Cut(strings.ReplaceAll(slot, "-", "_"), "_")

	if item.script != phpFPM || !phpVersion.MatchString(program) || s.changed(path.Join(initsys.Scripts, phpFPM)) {
		return openrc.Read(ctx, s.root, item.name)
	}

	daemon, err := openrc.Settings(ctx, s.root, item.name)
	if err != nil {
		return nil, unitError("reads settings that glus cannot: one of them " + err.Error())
	}

	dir, pidfile := "/etc/php/fpm-"+slot, "/run/php-fpm-"+slot+".pid"
	if s.lacks(path.Join(dir, "php-fpm.conf")) {
		return nil, unitError("reads " + path.Join(dir, "php-fpm.conf") + ", which is missing or empty")
	}

	daemon.Command = []string{
		path.Join("/usr/lib64", program, "bin", phpFPM), "--fpm-config", path.Join(dir, "php-fpm.conf"),
		"--pid", pidfile, "--daemonize", "-c", path.Join(dir, "php.ini"),
	}
	daemon.Prepare = []openrc.Command{{
		Args:    append(slices.Clip(daemon.Command), "--test"),
		Ignored: false,
	}}
	daemon.Options["pidfile"], daemon.Reload, daemon.Forks = pidfile, "USR2", true

	if umask := daemon.Variables["PHP_FPM_UMASK"]; umask != "" {
		daemon.Options["umask"] = umask
	}

	return daemon, nil
}

// takeDCC gives the service of DCC the unit of its interface when that is the only daemon that its settings start,
// and tells whether it did. The unit alone would start the daemon without the arguments that the settings hold,
// which the program of the script gives it.
func (s *system) takeDCC(item *service) bool {
	settings := map[string]string{}

	for line := range strings.Lines(unitText(s.root, dccSettings)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		settings[name] = value
	}

	program := path.Join(settings["DCC_LIBEXEC"], "start-dccifd")
	used, found := findUnit(s.root, "dccifd.service")

	_, err := s.root.Stat(program)
	if err != nil || !found || settings["DCCIFD_ENABLE"] != "on" || settings["DCCD_ENABLE"] == "on" ||
		settings["GREY_ENABLE"] == "on" || settings["DCCM_ENABLE"] == "on" {
		return false
	}

	item.units = []unit{used}
	// The program asks who runs it, which systemd does not tell to a service of root.
	item.start = []string{"Environment=USER=root", "ExecStart=", "ExecStart=" + commandLine([]string{program})}
	s.settle(item)

	return true
}
