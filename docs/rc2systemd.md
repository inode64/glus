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
already turns that flag off. The conversion is tried, and undone, from the
command line of the kernel:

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
   `sysinit`, `boot` and `default`, with the runlevels stacked on them, and
   those that run because one of them needs them. It makes the links of the
   `[Install]` section of each unit, as `systemctl enable` does.
3. Selects the systemd variant of the profile, `PROFILE/systemd`, and updates
   `@world` with `emerge --keep-going --update --deep --newuse`. This may take
   hours. When a package fails, emerge goes on with the others, unless
   `--keep-going=n` follows the `--` of `glus rc2systemd`, and glus says that the
   conversion is not complete: solve it and run `glus rc2systemd` again.
4. Enables the units that came with the packages, and tells how to start
   systemd.

The interfaces of `netifrc` stay with it: `net.eth0` becomes `net@eth0.service`
and still reads `/etc/conf.d/net`. A drop-in, `openrc.conf`, gives each one the
order that OpenRC gave it, with its `rc_net_*_need` and the like.

For `go2rtc`, the OpenRC script uses the service name when it has no instance
suffix. If `/etc/go2rtc/go2rtc.yaml` exists and has content, glus can use
`go2rtc@go2rtc.service` when there is no `go2rtc.service`. A named instance
such as `go2rtc.front-door` keeps the dash in `front-door.yaml` when the unit
uses `%i` for the file name.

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
  `noauto` do not count, and those with `nofail` are only a note;
* a service without a unit. The plan tells why: no unit has its name, its
  package installs none, or `/etc/portage` turns off the `systemd` flag of its
  package, with the file and the line. Give the unit with `--unit`, write one in
  `/etc/systemd/system`, or leave the service out with `--skip`;
* a file of `/etc/conf.d` that glus cannot read, as one with shell code.

For an unresolved OpenVPN service such as `openvpn.office`, glus checks
`/etc/openvpn/office.conf` for an explicit client or server mode. When it
finds the corresponding standard template, the plan shows the unit and the
path it expects, such as `/etc/openvpn/client/office.conf`. A `remote` line
alone does not identify a client. The service stays blocked so you can check
relative paths, DNS, up/down scripts and privileges before selecting the
unit with `--unit`. This option neither moves the configuration nor copies
the behavior of the OpenRC script.

## What it leaves to you

The plan ends with notes, which do not stop the conversion:

* files of `/etc/conf.d` changed on this host that the unit of their service
  does not read, by name and never by content. Carry their settings over with
  `systemctl edit`;
* services that `rc_need`, `rc_after` and the like order, in `/etc/conf.d`,
  `/etc/rc.conf` or `/etc/rc.conf.d`;
* services that run and that no runlevel starts;
* units enabled already, by an earlier package or by hand, which systemd would
  start and OpenRC does not;
* scripts of cron, logrotate, ppp, OpenVPN and others that call `rc-service` or
  `/etc/init.d`;
* programs that `/etc/inittab` keeps running;
* packages that `/etc/portage` builds without systemd, and `eudev`, which the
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
