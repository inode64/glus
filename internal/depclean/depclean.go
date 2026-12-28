// Package depclean tells whether emerge --depclean would remove a package that the system still uses: one with a
// service in a runlevel of OpenRC, a unit that systemd enables, a file that a process runs or has mapped, or a
// file of the running kernel. Such a package is missing from the world set, and removing it would stop what uses
// it: depclean removes the sources of a kernel that runs but is no longer the newest, and with them the builds of
// its external modules. Local and the remote Script collect data on the system that is cleaned.
package depclean

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/stale"
)

const (
	// maxProcesses is how many processes the reasons of a package name: a package that a hundred processes use is
	// told by the first few.
	maxProcesses = 3
	// lineFields are those of a line of Script: its kind, a key and a value.
	lineFields = 3
)

// Script prints what Blockers reads for the packages that are its arguments, as category/name-version: each
// file of them, the real directory of each of their directories, each file that a process runs or has mapped,
// each service enabled at boot, and the directories of the running kernel: its modules and the sources that
// their build and source links name. It is POSIX sh, for sh -c, and takes the readlink -f of coreutils and of
// BusyBox. The process comes after the file, for it chooses its name, which may hold a tab: before, it would hide
// what it uses. GLUS_ROOT names another root and GLUS_KERNEL another release of the kernel, for tests.
const Script = `r=${GLUS_ROOT-}
base=
[ -z "$r" ] || base=$(readlink -f "$r")
real() {
	p=$(readlink -f "$r$1" 2>/dev/null) || p=$r$1
	p=${p#"$base"}
	printf '%s' "${p:-/}"
}
files=$(for cpv do
	d=$r/var/db/pkg/$cpv
	if [ ! -d "$d" ]; then
		printf 'M\t%s\tabsent\n' "$cpv"
		continue
	fi
	awk -v cpv="$cpv" '
		/^$/ { next }
		/^(dir|dev|fif) \// { next }
		/^sym \/.* -> .+ / { next }
		sub(/^obj /, "") && /^\// && sub(/ [^ ]+ [0-9]+$/, "") {
			print "F\t" cpv "\t" $0
			next
		}
		{ exit 1 }
	' "$d/CONTENTS" || { echo "Invalid or unreadable CONTENTS for $cpv" >&2; exit 1; }
done) || exit 1
[ -z "$files" ] || printf '%s\n' "$files"
printf '%s\n' "$files" | awk -F '\t' 'NF == 3 {
		d = $3; sub(/\/[^\/]*$/, "", d)
		if (!(d in seen)) { seen[d]; print d }
	}' |
	while IFS= read -r d; do
		printf 'D\t%s\t%s\n' "${d:-/}" "$(real "${d:-/}")"
	done
for p in "$r"/proc/[0-9]*; do
	IFS= read -r comm 2>/dev/null <"$p/comm" || continue
	who="${p##*/} ($comm)"
	exe=$(readlink "$p/exe" 2>/dev/null) && printf 'U\t%s\t%s\n' "$exe" "$who"
	who=$who awk '{
		p = $0
		if (sub(/^[^ ]+ +[^ ]+ +[^ ]+ +[^ ]+ +[^ ]+ +/, "", p) && p ~ /^\//) print "U\t" p "\t" ENVIRON["who"]
	}' "$p/maps" 2>/dev/null
done | awk -F '\t' '$1 == "U" && !($2 in seen) { seen[$2]; print }'
u=$r/etc/systemd/system
for l in "$r"/etc/runlevels/*/* "$u"/*.wants/* "$u"/*.requires/* "$u"/*.upholds/*; do
	[ -L "$l" ] || [ -e "$l" ] || continue
	l=${l#"$r"}
	printf 'S\t%s\t%s\n' "$l" "$(real "$l")"
done
v=${GLUS_KERNEL:-$(uname -r)}
for k in /lib/modules/$v /usr/lib/modules/$v /lib/modules/$v/build /lib/modules/$v/source; do
	[ ! -e "$r$k" ] || printf 'K\t%s\t%s\n' "$v" "$(real "$k")"
done
`

var (
	selected = regexp.MustCompile(`(?m)^All selected packages: (.*)$`)
	escapes  = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	// pulledIn heads the block of the packages that need one that emerge --depclean --verbose keeps.
	pulledIn = regexp.MustCompile(`^ {2}(\S+) pulled in by:$`)
	// phpFPM is the name of the init script of a slot of PHP-FPM, a link to the script of eselect-php.
	phpFPM = regexp.MustCompile(`^(?:php-fpm-)?php(\d+\.\d+)$`)
)

// Selection is what emerge --pretend --depclean would remove, as category/name-version, from what it writes.
func Selection(output string) []string {
	match := selected.FindStringSubmatch(escapes.ReplaceAllString(output, ""))
	if match == nil {
		return nil
	}

	var packages []string

	for word := range strings.FieldsSeq(match[1]) {
		if cpv, isPackage := strings.CutPrefix(word, "="); isPackage {
			packages = append(packages, cpv)
		}
	}

	return packages
}

// PulledIn tells who needs each package that emerge --depclean --verbose keeps, as it writes them below
// "  category/name-version pulled in by:", a line each, such as "app-misc/foo-1 requires >=dev-libs/bar-2". emerge
// writes those that a library keeps among its warnings, after " * ".
func PulledIn(output string) map[string][]string {
	needed := map[string][]string{}
	current := ""

	for line := range strings.Lines(escapes.ReplaceAllString(output, "")) {
		line = strings.TrimPrefix(strings.TrimRight(line, " \r\n"), " * ")

		switch match := pulledIn.FindStringSubmatch(line); {
		case match != nil:
			current = match[1]
			needed[current] = nil
		case current != "" && strings.HasPrefix(line, "    "):
			needed[current] = append(needed[current], strings.TrimSpace(line))
		default:
			current = ""
		}
	}

	return needed
}

// System is what Script found.
type System struct {
	files   map[string][]string
	dirs    map[string]string
	used    map[string]string
	enabled map[string]string
	kernel  map[string]string
	Missing []string
}

func newSystem() System {
	return System{
		Missing: nil, files: map[string][]string{}, dirs: map[string]string{}, used: map[string]string{},
		enabled: map[string]string{}, kernel: map[string]string{},
	}
}

// Parse reads what Script printed.
func Parse(output string) System {
	system := newSystem()

	for line := range strings.Lines(output) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", lineFields)
		if len(fields) != lineFields {
			continue
		}

		switch fields[0] {
		case "M":
			system.Missing = append(system.Missing, fields[1])
		case "F":
			system.files[fields[1]] = append(system.files[fields[1]], fields[2])
		case "D":
			system.dirs[fields[1]] = fields[2]
		case "U":
			name := strings.TrimSuffix(fields[1], stale.Deleted)
			if _, found := system.used[name]; !found {
				system.used[name] = fields[2]
			}
		case "S":
			system.enable(fields[1], fields[2])
		case "K":
			system.kernel[fields[2]] = fields[1]
		}
	}

	return system
}

// Blockers are the packages that the system uses, of those Script read, with why: the running kernel, their
// services, then the first processes that use their files. A process chooses its name, which must not command the
// terminal that shows the reasons.
func (s System) Blockers() map[string][]string {
	blockers := map[string][]string{}

	for _, cpv := range slices.Sorted(maps.Keys(s.files)) {
		if reasons := s.reasons(cpv); len(reasons) > 0 {
			blockers[cpv] = reasons
		}
	}

	return blockers
}

// enable records the service of link, which starts target.
func (s System) enable(link, target string) {
	dir, name := path.Split(link)
	level := path.Base(dir)

	if !strings.HasPrefix(link, "/etc/runlevels/") {
		setDefault(s.enabled, target, "unit "+name+" enabled")

		return
	}

	service := "service " + name + " in runlevel " + level
	setDefault(s.enabled, target, service)

	// The script of every slot is eselect-php's: the name of the link chooses the slot that it starts.
	if match := phpFPM.FindStringSubmatch(name); match != nil {
		for _, lib := range []string{"lib64", "lib"} {
			setDefault(s.enabled, "/usr/"+lib+"/php"+match[1]+"/bin/php-fpm", service)
		}
	}
}

func (s System) reasons(cpv string) []string {
	var (
		services  []string
		processes []string
	)

	users := map[string]bool{}

	for _, file := range s.files[cpv] {
		for _, name := range s.names(file) {
			if service, found := s.enabled[name]; found && !slices.Contains(services, service) {
				services = append(services, service)
			}

			// A process that maps a hundred files of the package is told once.
			if user, found := s.used[name]; found && !users[user] && len(processes) < maxProcesses {
				users[user] = true

				processes = append(processes, name+" is used by "+cli.Quote(user))
			}
		}
	}

	if kernel := s.kernelFile(cpv); kernel != "" {
		services = append([]string{kernel}, services...)
	}

	return append(services, processes...)
}

// kernelFile tells the first file of the package that is in a directory of the running kernel.
func (s System) kernelFile(cpv string) string {
	for _, file := range s.files[cpv] {
		for _, name := range s.names(file) {
			for dir, release := range s.kernel {
				if strings.HasPrefix(name, dir+"/") {
					return "a file of the running kernel " + release + ": " + name
				}
			}
		}
	}

	return ""
}

// names are the names of file: as the package records it, and through its real directory, which processes see
// when the recorded one is a link, as /lib64 is on merged-usr.
func (s System) names(file string) []string {
	dir, name := path.Split(file)

	resolved, found := s.dirs[path.Clean(dir)]
	if !found || path.Join(resolved, name) == file {
		return []string{file}
	}

	return []string{file, path.Join(resolved, name)}
}

func setDefault(values map[string]string, key, value string) {
	if _, found := values[key]; !found {
		values[key] = value
	}
}
