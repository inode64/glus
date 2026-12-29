#!/bin/sh
# Assembles the release assets of one architecture, a tar.gz and a .deb, in RELEASE_DIR, from the tree that make
# install staged in RELEASE_DIR/root-ARCH.
# Usage: packaging/release.sh VERSION RELEASE_DIR ARCH, where ARCH is amd64 or arm64, as Go and Debian name it.
set -eu

if [ $# -ne 3 ]; then
	echo "usage: $0 VERSION RELEASE_DIR ARCH" >&2
	exit 2
fi

version=$1
release=$2
arch=$3
root=$release/root-$arch

# Debian versions must start with a digit, and ~ sorts a pre-release such as v1.0.0-rc1 before v1.0.0. What git
# describe adds to the tag, as in v1.0.0-5-g1a2b3c4, names a later build, which + sorts after it.
debversion=$(printf '%s' "${version#v}" | sed -E 's/-([0-9]+)-(g[0-9a-f]+)/+\1.\2/; s/-dirty$/+dirty/; s/-/~/g')
case $debversion in
[0-9]*) ;;
*)
	echo "VERSION $version does not map to a Debian version, which must start with a digit" >&2
	exit 2
	;;
esac

command -v dpkg-deb >/dev/null || {
	echo "dpkg-deb is required to build the .deb package" >&2
	exit 2
}

# The licenses of the libraries that are inside of the programs have to go with them.
# Usage: licenses DIRECTORY PROGRAM...
licenses() {
	directory=$1
	shift
	go version -m "$@" | awk '$1 == "dep" { print $2 }' | sort -u | while read -r module; do
		mkdir -p "$directory/$module"
		find "$(go list -m -f '{{.Dir}}' "$module")" -maxdepth 1 -type f \
			\( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
			-exec install -m 0644 -t "$directory/$module" {} +
		# This only deletes an empty directory.
		if rmdir "$directory/$module" 2>/dev/null; then
			echo "$module has no license" >&2
			exit 1
		fi
	done
}

# The archives carry the time of the commit and root as the owner, not those of the build, so a rebuild is identical.
epoch=$(git log -1 --format=%ct 2>/dev/null || date +%s)

# The names have no version, so that the links to the latest release stay the same.
name=glus-linux-$arch
tree=$release/$name
mkdir "$tree"
cp "$root/usr/sbin/glus" conf/glus.yml conf/lostfiles.yml LICENSE README.md CHANGELOG.md SECURITY.md "$tree/"
cp internal/completioncmd/glus.bash "$tree/"
cp -R docs "$tree/"
licenses "$tree/licenses" "$root/usr/sbin/glus"
chmod -R u=rwX,go=rX "$tree"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" -C "$release" -cf - "$name" |
	gzip -9n >"$release/$name.tar.gz"
rm -rf "$tree"

# The .deb installs what make install confdir=/etc/glus does. The settings are conffiles, so an upgrade keeps those
# of the administrator.
deb=$release/deb-$arch
doc=$deb/usr/share/doc/glus
mkdir -p "$deb/DEBIAN" "$doc"
cp -PR "$root/etc" "$root/usr" "$deb/"
cp LICENSE "$doc/copyright"
cp README.md CHANGELOG.md SECURITY.md "$doc/"
cp -R docs "$doc/"
licenses "$doc/licenses" "$root/usr/sbin/glus"
(cd "$deb" && find etc -type f | sort | sed 's|^|/|') >"$deb/DEBIAN/conffiles"
# As dpkg-gencontrol counts it, in KiB. What du tells depends on the filesystem of the build.
size=$(find "$deb" -path "$deb/DEBIAN" -prune -o -type f -printf '%s\n' -o -printf '1\n' |
	awk '{ kib += int(($1 + 1023) / 1024) } END { print kib }')
sed -e "s|@VERSION@|$debversion|" -e "s|@ARCH@|$arch|" -e "s|@SIZE@|$size|" packaging/debian/control \
	>"$deb/DEBIAN/control"
chmod -R u=rwX,go=rX "$deb"
SOURCE_DATE_EPOCH=$epoch dpkg-deb --root-owner-group -Zxz --build "$deb" "$release/glus_$arch.deb"
rm -rf "$deb"
