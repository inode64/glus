// Package ecleantest writes binary packages for the tests of code that cleans them.
package ecleantest

import (
	"encoding/binary"
	"maps"
	"slices"
)

// Xpak is a binary package of the xpak format: a payload, which stands for the compressed files, and then the
// metadata of values, such as CATEGORY, PF and BUILD_TIME, each ended by a line feed as Portage writes them.
func Xpak(values map[string]string) []byte {
	var index, data []byte

	for _, name := range slices.Sorted(maps.Keys(values)) {
		value := values[name] + "\n"
		index = binary.BigEndian.AppendUint32(index, uint32(len(name))) //nolint:gosec // The names of a test are short.
		index = append(index, name...)
		index = binary.BigEndian.AppendUint32(index, uint32(len(data)))  //nolint:gosec // So are its values.
		index = binary.BigEndian.AppendUint32(index, uint32(len(value))) //nolint:gosec // As above.
		data = append(data, value...)
	}

	segment := []byte("XPAKPACK")
	segment = binary.BigEndian.AppendUint32(segment, uint32(len(index))) //nolint:gosec // As above.
	segment = binary.BigEndian.AppendUint32(segment, uint32(len(data)))  //nolint:gosec // As above.
	segment = append(append(append(segment, index...), data...), "XPAKSTOP"...)

	out := append([]byte("compressed files"), segment...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(segment))) //nolint:gosec // As above.

	return append(out, "STOP"...)
}
