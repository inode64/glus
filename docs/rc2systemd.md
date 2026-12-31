# glus rc2systemd

`glus rc2systemd` converts a Gentoo system that starts with OpenRC to start with
systemd. It first tells everything it would do and what is in the way, and with
anything in the way it changes nothing.

```sh
glus rc2systemd --dry-run                       # show the plan and change nothing
glus rc2systemd                                 # convert the system
glus rc2systemd --unit cam=cam@door.service     # the unit of a service, when glus finds none
glus rc2systemd --skip old                      # leave a service without a unit
glus rc2systemd -- --jobs=2                     # emerge gets the options after --
```

OpenRC goes on running, and starting the system: glus neither changes the boot
loader nor restarts. It keeps `sysvinit` as `/sbin/init`, with
`sys-apps/systemd -sysv-utils` in `package.use`, unless the configuration
already turns that flag off or `sys-apps/systemd` is already installed with
`USE=sysv-utils`. The conversion is tried, and undone, from the command line of
the kernel:

1. add `init=/usr/lib/systemd/systemd`; with GRUB, for one start, by editing
   the entry of the menu, or for every start in `GRUB_CMDLINE_LINUX` of
   `/etc/default/grub`, followed by `grub-mkconfig -o /boot/grub/grub.cfg`;
2. restart. Without `init=`, OpenRC starts the system again.

Have a console at hand for the first start, as the one of the virtual machine
or of the BMC: the system may start without its network.

## What it does

1. Writes the settings that systemd reads elsewhere, only where the system
   lacks them: `/etc/hostname`, `/etc/vconsole.conf`, the clock in
   `/etc/adjtime`, `/etc/modules-load.d/openrc.conf` and
   `/etc/modprobe.d/openrc.conf`, a link to `/etc/sysctl.conf`, and
   `/etc/machine-id`, without which systemd takes the start for the first one.
   Of the lists of modules and options that `/etc/conf.d/modules` gives for a
   version of the kernel, such as `modules_6_12`, it keeps those that OpenRC
   takes for the kernel that runs: systemd has one list for all kernels.
   With scripts in `/etc/local.d`, it writes `openrc-local.service`, which runs
   them.
2. Enables the units of the services that OpenRC starts: those in the runlevels
   `sysinit`, `boot` and `default`, with the runlevels stacked on them, those
   that run because one of them needs or wants them, and serial consoles
   configured in `/etc/inittab` (`serial-getty@<tty>.service`). It makes the
   links of the `[Install]` section of each unit, as `systemctl enable` does.
   For a service without a unit, glus writes one from its script, as told
   [below](#units-that-glus-writes).
3. Selects the systemd variant of the profile, `PROFILE/systemd`, and updates
   `@world` with `emerge --keep-going --update --deep --newuse`. This may take
   hours. When a package fails, emerge goes on with the others, unless
   `--keep-going=n` follows the `--` of `glus rc2systemd`, and glus says that the
   conversion is not complete: solve it and run `glus rc2systemd` again.
   Some packages install the unit of their service, or tell systemd when their
   daemon is ready, only when they are built with `USE=systemd`. Without that
   notice, systemd takes a daemon with `Type=notify` for one that does not start,
   and stops it. When `/etc/portage` turns the flag off for a package that a
   service needs so, glus turns it on again for that package, in
   `package.use/zz-glus-rc2systemd` or at the end of `package.use`.
4. Enables the units that came with the packages, and tells how to start
   systemd.

The interfaces of `netifrc` stay with it: `net.eth0` becomes `net@eth0.service`
and still reads `/etc/conf.d/net`. A drop-in, `openrc.conf`, gives each one the
order that OpenRC gave it, with its `rc_net_*_need`, its `depend_*` functions and
the like. Each one also waits for its device, and a bridge, a bond or a VLAN for
those of the interfaces below it.

For `go2rtc`, the OpenRC script uses the service name when it has no instance
suffix. If `/etc/go2rtc/go2rtc.yaml` exists and has content, glus can use
`go2rtc@go2rtc.service` when there is no `go2rtc.service`. A named instance
such as `go2rtc.front-door` keeps the dash in `front-door.yaml` when the unit
uses `%i` for the file name.

### Cron

A cron of OpenRC, as fcron, cronie or dcron, goes on with its jobs under systemd:
glus enables its unit. When [`glus cron2systemd`](cron2systemd.md) has made timers
of its jobs, before or after, systemd runs them, and glus leaves the cron without
starting, so that no job runs twice.

### OpenVPN

A service such as `openvpn.office` gets the unit of the package for its role:
`openvpn-client@office.service` when its configuration has a `remote`, and
`openvpn-server@office.service` otherwise, or with a `DETECT_CLIENT` other than
exactly `yes`, as the script of OpenRC decides. Those units look for the
configuration in another directory and pass other options, so a drop-in makes
them start OpenVPN with `/etc/openvpn/office.conf`, or the one in `VPNDIR`, and
with the arguments of the script, which set the DNS of the tunnel. No file has to
move, and OpenRC can still start the tunnel.

The service stays in the way, and the plan tells why, when the unit would not do
as the script: with an `openvpn.office-up.sh` or `openvpn.office-down.sh`, a
configuration with `daemon`, `config` or `inetd`, files under `/home`, `/root`
or `/run/user/`, unreadable configuration or settings files, or a script changed
on this host. Give then the unit with `--unit`, with the configuration where it
expects it, or write one.

### What OpenRC gives to the units of the packages

The unit of a package does not know what the host sets for its service in
`/etc/rc.conf` and `/etc/conf.d`, and may lack an order that the script of OpenRC
has. glus carries them over in a drop-in of the unit,
`/etc/systemd/system/UNIT.d/openrc.conf`:

* the order of `rc_need`, `rc_want`, `rc_use`, `rc_after` and `rc_before`;
* the order that OpenRC takes from the scripts, in `/run/openrc/deptree`, where
  the units do not have it already: a web server that waits for the database, or
  a daemon that needs the network and whose unit does not tell it;
* the limits of `rc_ulimit`, `RC_ULIMIT` and shell `ulimit` calls, and the
  priorities of `SSD_NICELEVEL`, `SSD_IONICELEVEL` and `SSD_OOM_SCORE_ADJ`;
* the variables that the settings export (when `/etc/conf.d` is not world
  readable, they go to `UNIT.d/openrc.conf.env` with its mode and owner).

When the order of two units closes a circle, systemd leaves one of them without
starting. glus looks at the order of all the units first, and adds none that
would close one.

Another run writes it again with what has changed, so put your own settings in
another drop-in, as `systemctl edit` does. The other variables are those of the
script, such as the options of the daemon: glus only
[names them](#what-it-leaves-to-you).

For `samba`, glus enables the units of the daemons in `daemon_list`, such as
`smb.service` and `nmb.service`. `samba.service` is another thing: it starts the
domain controller. For `dcc`, a drop-in makes `dccifd.service` start the daemon
with the arguments of `/etc/dcc/dcc_conf`, when it is the only one that the file
turns on.

### Units that glus writes

A script of one's own has no unit, and neither do those of some packages. A few
packages install one that cannot start, because its program is missing, which
counts as none. When such a script does no more than start a daemon, glus writes
`/etc/systemd/system/SERVICE.service` to start it as OpenRC does. To know how, it
follows the script with `/etc/rc.conf` and its files of `/etc/conf.d`, where
`SERVICE.default` takes the place of `SERVICE` as in OpenRC, in an interpreter
that runs no program and writes no file. The unit gets:

* the command line, with the values that the variables have now, the user, the
  group, the directory, the umask, the files of the output, the priorities, the
  limits of `rc_ulimit`, `RC_ULIMIT` and `ulimit`, the stop signal and timeout
  of `retry`/`stopsig`, and the variables that the script or its settings
  export;
* with `supervise-daemon`, `Restart=always` with its delay and its limits;
* what `start_pre` runs, `checkpath` included, as `ExecStartPre=`, and the signal
  that `reload` sends;
* the order of the services, from the dependencies that OpenRC keeps in
  `/run/openrc/deptree`: `net` becomes `network-online.target`, and `netmount`
  `remote-fs.target`.

The plan shows each unit whole, but for the values of its variables, which may
be passwords. When not everyone may read the file of `/etc/conf.d`, the
variables go to `SERVICE.service.env`, with the mode and the owner of that file,
because systemd shows those of a unit to every user.

The settings are those of the moment: systemd reads neither the script nor
`/etc/conf.d` later. Another run writes the unit again with what has changed.
Remove its first line, `# Written by glus rc2systemd`, to keep your own changes.

A pool of PHP-FPM with a service of its own, as `php8.4_shop`, also gets a unit
so: the package only has the unit of `php8.4`.

A script that does something else cannot be followed: one that reads what a
program tells, as `$(java-config …)`, takes the files that a directory such as
`/var/lib` has now, gives an input to a program, or a directory, a umask or
variables to one that is not the daemon, starts several daemons, or runs
something after them. The service is then in the way, and the plan tells why.

## What is in the way

Any of these keeps the conversion from starting, and `--pretend` exits with 1:

* the profile has no systemd variant, or `make.profile` is a directory;
* the kernel is older than 5.10, or lacks an option that systemd needs. The
  options come from `/proc/config.gz`, or from the configuration of the running
  kernel in `/boot`, its modules or its sources. In a container, the kernel is
  not checked;
* a file system of `fstab` whose device systemd would wait for in vain, and
  then start in the emergency mode, without the network. systemd learns of the
  devices from udev alone. An initramfs that activates LVM without udev leaves
  the volumes working for OpenRC, and not ready for systemd. The plan reports
  `SYSTEMD_READY=0` when udev records it under `/run/udev/data`. Check how the
  initramfs activates the volumes. If it bypasses udev, use one that runs
  udev, restart with OpenRC, and run `glus rc2systemd -p` again. File systems with
  `noauto` do not count, and those with `nofail` or `_netdev` are only a note;
* a service without a unit, and with a script that glus cannot follow to write
  one. The plan tells why no unit is for it, and what its script does that a unit
  written by glus would not. Give the unit with `--unit`, write one in
  `/etc/systemd/system`, or leave the service out with `--skip`;
* a file of `/etc/conf.d` that glus cannot read, as one with shell code;
* `network`, `staticroute` or `user` of OpenRC, whose settings no unit reads;
* what the unit of a service leaves unread: `/etc/conf.d/net.eth0`, since the unit
  of `netifrc` reads `/etc/conf.d/net` alone, and `local_start` or `local_stop` in
  `/etc/conf.d/local`. The plan tells where to move them.

## What it leaves to you

The plan ends with notes, which do not stop the conversion:

* files of `/etc/conf.d` changed on this host that the unit of their service
  does not read, with the names of their variables and never their values. Carry
  those settings over with `systemctl edit`;
* settings such as `rc_need` or `rc_after`, in `/etc/conf.d`, `/etc/rc.conf` or
  `/etc/rc.conf.d`, that name a service without a unit, or that would close a
  circle, as one that prepares the network after the network;
* services that run and that no runlevel starts;
* units enabled already, by an earlier package or by hand, which systemd would
  start and OpenRC does not;
* scripts of cron, logrotate, ppp, OpenVPN and others that call `rc-service`,
  `rc-update`, `rc-status` or `/etc/init.d` (unless they already call
  `systemctl`);
* programs that `/etc/inittab` keeps running;
* the limits and the variables of `/etc/security` and `/etc/environment`, which
  PAM gives to the daemons that `start-stop-daemon` starts as a user;
* packages that `/etc/portage` still builds without systemd, and `eudev`, which the
  udev of systemd replaces.

It does not check the firewall, nor that each service works with its unit.

## Options

| Option | Meaning |
| --- | --- |
| `-p`, `--pretend`, `--dry-run` | Show the plan and any blockers without writing files or running emerge. |
| `--unit SERVICE=UNIT[,UNIT...]` | Enable these units for a service, where glus finds none or another one. |
| `--skip SERVICE` | Leave a service without a unit: systemd will not start it. |

`--unit` and `--skip` can be repeated. Put the simulation option before `--`.
glus rejects `-- -p`, `-- -pv`, `-- --pretend` and `-- --dry-run` because
options after `--` reach emerge only after glus has changed the system.

Exit status: 0 done, or nothing is in the way with `--pretend`; 1 something is
in the way, or could not be changed; 2 usage errors; 3 incomplete: the system
could not be read; otherwise, the status of emerge. When systemd already runs
the system, there is nothing to convert, and it exits with 0.
