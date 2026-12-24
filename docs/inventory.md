# glus inventory

`glus inventory` tells what the system is, to keep an inventory of the hosts or
to compare them: the name of the host, its running kernel, its profile, the
`CHOST`, `ARCH`, flags of the compiler and the linker and `ACCEPT_KEYWORDS` of
its configuration, the packages and the sets of its world file, and each
installed package with its slot, its repository, the USE flags it was built
with and when it was built.

```sh
glus inventory           # the system, then a package per line
glus inventory --json    # one JSON object, to keep or to compare
```

```text
Host: host
Kernel: 6.12.58-gentoo
Profile: default/linux/amd64/23.0/no-multilib
CHOST: x86_64-pc-linux-gnu
ARCH: amd64
CFLAGS: -O2 -pipe -march=x86-64-v3
CXXFLAGS: -O2 -pipe -march=x86-64-v3
LDFLAGS: -Wl,-O1 -Wl,--as-needed
ACCEPT_KEYWORDS: amd64
World: 48 packages, 1 set
Packages: 612
  acct-group/adm-0-r3:0::gentoo
  …
```

The JSON object has the same fields, and for each package its enabled USE
flags, those of `IUSE` it was built with, and its `build_time`, in seconds
since the epoch:

```json
{
  "host": "host",
  "kernel": "6.12.58-gentoo",
  "profile": "default/linux/amd64/23.0/no-multilib",
  "chost": "x86_64-pc-linux-gnu",
  "arch": "amd64",
  "cflags": "-O2 -pipe -march=x86-64-v3",
  "cxxflags": "-O2 -pipe -march=x86-64-v3",
  "ldflags": "-Wl,-O1 -Wl,--as-needed",
  "accept_keywords": ["amd64"],
  "world": ["app-admin/sudo", "net-misc/openssh"],
  "world_sets": ["@kernels"],
  "packages": [
    {"package": "dev-libs/openssl-3.5.4", "slot": "0/3", "repository": "gentoo",
     "use": ["asm", "ktls"], "build_time": 1765000000}
  ]
}
```

A binary package keeps the `BUILD_TIME` of its build: the clients of a binary
host that installed the same build have the same, and one that differs was
built elsewhere or at another time. `glus eclean packages` tells builds apart
the same way.

The variables are those of Portage: `make.globals`, the profile and
`make.conf`. When the repositories cannot be read, as when they are mounted
only on demand and are not mounted, the profile is where `make.profile` leads
and the variables, `CHOST` and `ARCH` included, are those of `make.globals` and
`make.conf`. `CHOST` falls back to the one an installed package was built for
only when those files leave it empty.

## Debian and Ubuntu

On Debian and Ubuntu, `glus inventory` tells the distribution and its release,
from `os-release`, the architecture of the system, that of the package `dpkg`,
and each installed package with its version and architecture, whether it was
asked for or apt installed it as a dependency of another, as
`apt-mark showmanual` tells from `/var/lib/apt/extended_states`, and whether it
is held. The fields of Portage are left out.

```text
Host: host
Kernel: 6.8.0-90-generic
Distribution: Ubuntu 24.04.3 LTS
Release: ubuntu 24.04 noble
Architecture: amd64
Packages: 412, 38 asked for, 1 held
  libc6:i386=2.39-0ubuntu8.6
  nano=7.2-2 [manual held]
  …
```

```json
{
  "host": "host",
  "kernel": "6.8.0-90-generic",
  "distribution": "ubuntu",
  "version": "24.04",
  "codename": "noble",
  "name": "Ubuntu 24.04.3 LTS",
  "arch": "amd64",
  "packages": [
    {"package": "nano", "version": "7.2-2", "architecture": "amd64", "manual": true, "held": true}
  ]
}
```

A package is named as apt names it: with its architecture when it can be
installed for several, as `libc6:i386`. Those that were removed and keep their
configuration files are not installed, and are left out. The exit status is 3,
with the inventory written all the same and every package counted as asked
for, when `extended_states` could not be read.

The exit status is 0 when done and 2 for usage errors. It is 3, and no
inventory is written, when the database of installed packages could not be
read. It is also 3 when the world file or `world_sets` could not be read, as
the world file of a system whose Portage keeps it for root alone, or
`make.conf`, as one with a quote that nothing closes; the inventory is written
all the same, without those lists or variables.
