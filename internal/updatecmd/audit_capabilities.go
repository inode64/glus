package updatecmd

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"

	"github.com/inode64/glus/internal/cli"
)

const (
	// capabilityAttribute is the extended attribute that holds the capabilities of a file, as setcap writes it.
	capabilityAttribute = "security.capability"
	// The layout of struct vfs_cap_data of linux/capability.h: a word with the revision and the effective flag, then
	// for each 32 capabilities the permitted and the inheritable ones; the third revision adds the root user of the
	// namespace the capabilities apply in.
	capRevisionMask = 0xff000000
	capRevision1    = 0x01000000
	capRevision2    = 0x02000000
	capRevision3    = 0x03000000
	capEffective    = 0x000001
	capWordSize     = 4
	// capWordBits are the capabilities of a word of each set.
	capWordBits = 32
	// capRevision1Size, capRevision2Size and capRevision3Size are how long the attribute is in each revision.
	capRevision1Size = 12
	capRevision2Size = 20
	capRevision3Size = 24
	// capAttributeSize is room for the attribute of any revision.
	capAttributeSize = 64
)

// capabilityNames are the names of the capabilities by number, as linux/capability.h defines them.
func capabilityNames() []string {
	return []string{
		"chown", "dac_override", "dac_read_search", "fowner", "fsetid", "kill", "setgid", "setuid", "setpcap",
		"linux_immutable", "net_bind_service", "net_broadcast", "net_admin", "net_raw", "ipc_lock", "ipc_owner",
		"sys_module", "sys_rawio", "sys_chroot", "sys_ptrace", "sys_pacct", "sys_admin", "sys_boot", "sys_nice",
		"sys_resource", "sys_time", "sys_tty_config", "mknod", "lease", "audit_write", "audit_control", "setfcap",
		"mac_override", "mac_admin", "syslog", "wake_alarm", "block_suspend", "audit_read", "perfmon", "bpf",
		"checkpoint_restore",
	}
}

// fileCapability is the value of the security.capability attribute of the file at path, or none when it has none.
func fileCapability(path string) ([]byte, error) {
	value := make([]byte, capAttributeSize)

	size, err := syscall.Getxattr(path, capabilityAttribute, value)

	switch {
	case errors.Is(err, syscall.ENODATA), errors.Is(err, syscall.ENOTSUP):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("read the capabilities of %s: %w", path, err)
	default:
		return value[:size], nil
	}
}

// capabilityWords words the capabilities of the security.capability attribute value as getcap does, such as
// "cap_net_admin,cap_net_raw=p": the capabilities with the same flags together, e when they are effective, i when
// inheritable and p when permitted. A value that is no capability attribute is said to be one.
func capabilityWords(value []byte) string {
	if len(value) < capWordSize {
		return "malformed capabilities"
	}

	magic := binary.LittleEndian.Uint32(value)

	var words int

	switch {
	case magic&capRevisionMask == capRevision1 && len(value) >= capRevision1Size:
		words = 1
	case magic&capRevisionMask == capRevision2 && len(value) >= capRevision2Size,
		magic&capRevisionMask == capRevision3 && len(value) >= capRevision3Size:
		words = 2
	default:
		return "malformed capabilities"
	}

	var permitted, inheritable uint64

	for word := range words {
		offset := capWordSize + word*2*capWordSize
		permitted |= uint64(binary.LittleEndian.Uint32(value[offset:])) << (word * capWordBits)
		inheritable |= uint64(binary.LittleEndian.Uint32(value[offset+capWordSize:])) << (word * capWordBits)
	}

	text := groupCapabilities(permitted, inheritable, magic&capEffective != 0)

	if magic&capRevisionMask == capRevision3 {
		// The capabilities apply only in the user namespace whose root is that user.
		text += " [rootid=" + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(value[capRevision2Size:])), 10) + "]"
	}

	return text
}

// groupCapabilities words the capabilities of permitted and inheritable, with the same flags together.
func groupCapabilities(permitted, inheritable uint64, effective bool) string {
	var order []string

	groups := map[string][]string{}

	for number := range 2 * capWordBits {
		bit := uint64(1) << number
		if (permitted|inheritable)&bit == 0 {
			continue
		}

		flags := ""
		if effective {
			flags += "e"
		}

		if inheritable&bit != 0 {
			flags += "i"
		}

		if permitted&bit != 0 {
			flags += "p"
		}

		if _, seen := groups[flags]; !seen {
			order = append(order, flags)
		}

		groups[flags] = append(groups[flags], capabilityName(number))
	}

	if len(order) == 0 {
		return "no capabilities"
	}

	parts := make([]string, 0, len(order))
	for _, flags := range order {
		parts = append(parts, strings.Join(groups[flags], ",")+"="+flags)
	}

	return strings.Join(parts, " ")
}

// capabilityName is the name of the capability number, as cap_net_raw, or its number when it has none yet.
func capabilityName(number int) string {
	if names := capabilityNames(); number < len(names) {
		return "cap_" + names[number]
	}

	return "cap_" + strconv.Itoa(number)
}

// capabilities tells the files with capabilities, which run with some of root's rights, that no package installed
// or whose content differs from what their package installed. A package gives them in pkg_postinst, with fcaps, and
// records none: a file of a package whose capabilities someone changed since does not show.
func (a *audit) capabilities(ctx context.Context) finding {
	const name = "capabilities"

	if skipped, isSkipped := a.walkSkipped(name); isSkipped {
		return skipped
	}

	index, err := a.packageIndex(ctx)
	if err != nil {
		return unknown(name, err)
	}

	problems, unread := a.unpackaged(ctx, index, a.walked.capable, func(file privilegedFile) string {
		return file.name + ": " + file.caps
	})

	result := a.walkTally(name, cli.Plural(len(a.walked.capable), "file with capabilities", "files with capabilities")+
		", each as its package installed it", "file", "files",
		"reinstall the package of a changed file; setcap -r a file that nothing needs", problems, unread)

	if a.walked.inertCapable > 0 {
		result.Summary += "; " + cli.Plural(a.walked.inertCapable, "more", "more") +
			" on file systems mounted nosuid or noexec, where they do nothing"
	}

	return result
}
