package lostfiles

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
)

// DefaultMountInfo is the mount table of the running process.
const DefaultMountInfo = "/proc/self/mountinfo"

const (
	// The fields and the separator position follow proc_pid_mountinfo(5).
	deviceField     = 2
	rootField       = 3
	mountPointField = 4
	optionsField    = 5
	minMountFields  = 6
	octalEscapeLen  = 4
	octalBase       = 8
	// maxMountLine bounds a line of the mount table: the options of an overlay name each of its layers, up to
	// hundreds, and bufio.Scanner stops at 64 KiB by default.
	maxMountLine = 16 << 20
	// FstabFile lists the file systems that the system mounts.
	FstabFile = "/etc/fstab"
	// fstabMaxSize bounds the read of /etc/fstab: a few lines.
	fstabMaxSize = 1 << 20
	// The fields of an fstab line follow fstab(5): the device, the mount point, the type and the options.
	fstabPointField   = 1
	fstabOptionsField = 3
)

// ErrMountInfo reports a malformed mount table.
var ErrMountInfo = errors.New("malformed mountinfo line")

// Mount is a mounted file system.
type Mount struct {
	// Point is where the file system is mounted on the running system.
	Point  string
	FSType string
	Source string
	// Root is the directory of the file system that shows at Point: "/" for the whole of it, another one for a bind
	// mount of a directory.
	Root string
	// Device is the device of the file system, as major:minor.
	Device string
	// Options are the options of the mount, such as nosuid or noexec, separated by commas. Those of the file system,
	// which follow the separator, are not kept.
	Options string
}

// Option tells whether the mount has the option name.
func (m Mount) Option(name string) bool {
	return slices.Contains(strings.Split(m.Options, ","), name)
}

// ReadMountTable reads the mount table at table, and reports whether it could.
func ReadMountTable(table string) ([]Mount, bool) {
	mounts, err := ReadMounts(table)

	return mounts, err == nil
}

// ReadMounts preserves the reason a mount table could not be read.
func ReadMounts(table string) ([]Mount, error) {
	file, err := os.Open(table) //nolint:gosec // The mount table is the process's own or one a test provides.
	if err != nil {
		return nil, fmt.Errorf("open mount table: %w", err)
	}

	mounts, err := ParseMountInfo(file)
	closeErr := file.Close()

	if err != nil || closeErr != nil {
		return nil, fmt.Errorf("read mount table: %w", errors.Join(err, closeErr))
	}

	return mounts, nil
}

// ParseMountInfo reads a mount table in the format of /proc/self/mountinfo.
func ParseMountInfo(r io.Reader) ([]Mount, error) {
	var mounts []Mount

	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxMountLine)

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		mount, err := parseMountLine(line)
		if err != nil {
			return nil, err
		}

		mounts = append(mounts, mount)
	}

	err := scanner.Err()
	if err != nil {
		return nil, fmt.Errorf("read mountinfo: %w", err)
	}

	return mounts, nil
}

func parseMountLine(line string) (Mount, error) {
	fields := strings.Fields(line)
	if len(fields) < minMountFields {
		return Mount{}, fmt.Errorf("%w: %q", ErrMountInfo, line)
	}

	// Optional fields end at a lone "-"; the file system type and source follow it.
	for position := minMountFields; position < len(fields)-2; position++ {
		if fields[position] != "-" {
			continue
		}

		point, err := unescapeMount(fields[mountPointField])
		if err != nil {
			return Mount{}, fmt.Errorf("%w: %q", ErrMountInfo, line)
		}

		root, err := unescapeMount(fields[rootField])
		if err != nil {
			return Mount{}, fmt.Errorf("%w: %q", ErrMountInfo, line)
		}

		source, err := unescapeMount(fields[position+2])
		if err != nil {
			return Mount{}, fmt.Errorf("%w: %q", ErrMountInfo, line)
		}

		return Mount{
			Point: point, FSType: fields[position+1], Source: source, Root: root, Device: fields[deviceField],
			Options: fields[optionsField],
		}, nil
	}

	return Mount{}, fmt.Errorf("%w: %q", ErrMountInfo, line)
}

// unescapeMount decodes the octal escapes the kernel writes for space, tab, newline and backslash.
func unescapeMount(field string) (string, error) {
	if !strings.Contains(field, `\`) {
		return field, nil
	}

	decoded := make([]byte, 0, len(field))

	for position := 0; position < len(field); position++ {
		if field[position] != '\\' {
			decoded = append(decoded, field[position])

			continue
		}

		if position+octalEscapeLen > len(field) {
			return "", ErrMountInfo
		}

		code, err := strconv.ParseUint(field[position+1:position+octalEscapeLen], octalBase, 8)
		if err != nil {
			return "", ErrMountInfo
		}

		decoded = append(decoded, byte(code))

		position += octalEscapeLen - 1
	}

	return string(decoded), nil
}

// localFS reports whether fsType is a file system on a local block device: the only kind a scan may enter
// below its roots, and only when asked to. Network, automounted, FUSE, overlay and memory file systems may hang,
// trigger mounts or hold files that no package database describes.
func localFS(fsType string) bool {
	switch fsType {
	case "ext2", "ext3", "ext4", "xfs", "btrfs", "f2fs", "jfs", "reiserfs", "bcachefs", "zfs", "nilfs2",
		"vfat", "exfat", "ntfs3":
		return true
	default:
		return false
	}
}

// FstabEntry is an entry of fstab: what it mounts, a device, a tag such as LABEL=boot or a share, and where, with its
// options as written, and whether only when something asks, with the option noauto.
type FstabEntry struct {
	Source   string
	Point    string
	Options  string
	OnDemand bool
}

// Option tells whether the entry has the option name, without a value.
func (e FstabEntry) Option(name string) bool {
	return slices.Contains(strings.Split(e.Options, ","), name)
}

// Fstab are the entries of the fstab of root that mount a file system on a directory, in their order; an fstab
// that cannot be read gives none.
func Fstab(root *fsroot.Root) []FstabEntry {
	mounts, err := readFstab(root, false)
	if err != nil {
		return nil
	}

	entries := make([]FstabEntry, 0, len(mounts))
	for _, item := range mounts {
		entries = append(
			entries,
			FstabEntry{Source: item.Source, Point: item.Point, Options: item.Options, OnDemand: item.Option("noauto")},
		)
	}

	return entries
}

// ReadFstab includes types and decoded paths. A partial list cannot establish whether a tree needs mounting. A system
// without fstab, as a container, has no entries.
func ReadFstab(root *fsroot.Root) ([]Mount, error) {
	entries, err := readFstab(root, true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return entries, err
}

func readFstab(root *fsroot.Root, strict bool) ([]Mount, error) {
	content, err := root.ReadFileLimit(FstabFile, fstabMaxSize+1)
	if err != nil {
		return nil, fmt.Errorf("read fstab: %w", err)
	}

	if len(content) > fstabMaxSize {
		return nil, fmt.Errorf("fstab too large: %w", os.ErrInvalid)
	}

	return parseFstab(string(content), strict)
}

// ParseFstab reads a client's fstab without relying on the mount namespace of this process.
func ParseFstab(table string) ([]Mount, error) { return parseFstab(table, true) }

func parseFstab(table string, strict bool) ([]Mount, error) {
	var entries []Mount

	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}

		// fstab(5): mount takes an entry without options.
		if len(fields) == fstabOptionsField {
			fields = append(fields, "defaults")
		}

		if strict && len(fields) <= fstabOptionsField {
			return nil, fmt.Errorf("incomplete fstab entry: %w", os.ErrInvalid)
		}

		if len(fields) <= fstabOptionsField {
			continue
		}

		point := fields[fstabPointField]
		if !strings.HasPrefix(point, "/") {
			continue
		}

		point, err := fstabPath(point, strict)
		if err != nil {
			return nil, err
		}

		entries = append(entries, Mount{
			Source: fields[0], Point: fsroot.Clean(point), FSType: fields[2],
			Options: fields[fstabOptionsField], Root: "", Device: "",
		})
	}

	return entries, nil
}

// OnDemand are the mount points of the entries of the fstab of root with the option noauto, which the system mounts
// only when something asks, as a /usr/portage shared over NFS that glus update mounts while it runs. They are
// sorted, a parent before the mounts within it; an fstab that cannot be read gives none.
func OnDemand(root *fsroot.Root) []string {
	return fstabPoints(root, func(entry FstabEntry) bool { return entry.OnDemand })
}

// fstabPoints are the mount points, sorted, of the entries of the fstab of root that wanted takes.
func fstabPoints(root *fsroot.Root, wanted func(FstabEntry) bool) []string {
	var points []string

	for _, entry := range Fstab(root) {
		// fstab escapes the mount point as the mount table does, with \040 for a space.
		point, err := unescapeMount(entry.Point)

		// The root is the system itself.
		if wanted(entry) && err == nil && point != "/" {
			points = append(points, point)
		}
	}

	slices.Sort(points)

	return slices.Compact(points)
}

func fstabPath(point string, strict bool) (string, error) {
	if !strict {
		return point, nil
	}

	decoded, err := unescapeMount(point)
	if err != nil || strings.ContainsAny(decoded, "\x00\r\n") {
		return "", fmt.Errorf("invalid fstab path: %w", os.ErrInvalid)
	}

	return decoded, nil
}
