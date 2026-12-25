package eclean

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
)

const (
	// indexFile is the index of the binary packages of a directory, which Portage keeps up to date.
	indexFile = "Packages"
	// The keys of an entry of the index: the package, its file below PKGDIR when it is not CPV.tbz2, the size and
	// time of the file, and its build.
	cpvKey       = "CPV"
	pathKey      = "PATH"
	sizeKey      = "SIZE"
	mtimeKey     = "MTIME"
	buildTimeKey = "BUILD_TIME"
	buildIDKey   = "BUILD_ID"
	// xpakTrailer is the length of what ends a binary package of the xpak format: the length of its metadata, and
	// "STOP".
	xpakTrailer = 8
	// xpakHeader is what starts the metadata: "XPAKPACK", the length of its index and that of its data.
	xpakHeader = 16
	xpakMagic  = 8
	// xpakEnd is the "XPAKSTOP" that ends the metadata.
	xpakEnd = 8
	// xpakField is the size of a length or an offset in the metadata.
	xpakField = 4
	// maxXpak bounds the metadata read, whose largest variable, the environment, takes a few megabytes.
	maxXpak = 64 << 20
)

// errXpak reports a binary package whose metadata is not where and as the xpak format keeps it.
var errXpak = errors.New("no metadata in the xpak format")

// readIndex reads the entries of the index of pkgdir by the paths of their packages below it; a missing index has
// none.
func (s *System) readIndex(pkgdir string) (map[string][]map[string]string, error) {
	data, err := s.root.ReadFile(path.Join(pkgdir, indexFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string][]map[string]string{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the index: %w", err)
	}

	entries := map[string][]map[string]string{}

	// The first block is the header of the index; each other one describes a package, a "KEY: value" a line.
	for block := range strings.SplitSeq(string(data), "\n\n") {
		entry := map[string]string{}

		for line := range strings.Lines(block) {
			key, value, found := strings.Cut(strings.TrimRight(line, "\n"), ": ")
			if found {
				entry[key] = value
			}
		}

		if entry[cpvKey] == "" {
			continue
		}

		name := entry[pathKey]
		if name == "" {
			name = entry[cpvKey] + tbz2Suffix
		}

		entries[name] = append(entries[name], entry)
	}

	return entries, nil
}

// readXpak reads the metadata that a binary package of the xpak format keeps at its end, each value without the
// line feed that ends it.
func (s *System) readXpak(name string) (map[string]string, error) {
	file, err := s.root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	info, err := file.Stat()

	var metadata map[string]string
	if err == nil {
		metadata, err = parseXpak(file, info.Size())
	}

	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}

	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}

	return metadata, nil
}

// parseXpak reads the metadata of a binary package of the xpak format, of size bytes.
func parseXpak(file io.ReaderAt, size int64) (map[string]string, error) {
	trailer := make([]byte, xpakTrailer)
	if size < xpakTrailer {
		return nil, errXpak
	}

	_, err := file.ReadAt(trailer, size-xpakTrailer)
	if err != nil {
		return nil, fmt.Errorf("read the metadata: %w", err)
	}

	length := int64(binary.BigEndian.Uint32(trailer))
	if string(trailer[xpakField:]) != "STOP" || length < xpakHeader+xpakEnd || length > min(size-xpakTrailer, maxXpak) {
		return nil, errXpak
	}

	segment := make([]byte, length)

	_, err = file.ReadAt(segment, size-xpakTrailer-length)
	if err != nil {
		return nil, fmt.Errorf("read the metadata: %w", err)
	}

	indexLength := int64(binary.BigEndian.Uint32(segment[xpakMagic:]))
	dataLength := int64(binary.BigEndian.Uint32(segment[xpakMagic+xpakField:]))

	if !bytes.HasPrefix(segment, []byte("XPAKPACK")) || !bytes.HasSuffix(segment, []byte("XPAKSTOP")) ||
		xpakHeader+indexLength+dataLength+xpakEnd != length {
		return nil, errXpak
	}

	return xpakValues(segment[xpakHeader:xpakHeader+indexLength], segment[xpakHeader+indexLength:length-xpakEnd])
}

// xpakValues are the values that index, a name length, a name, an offset in data and a length for each, gives.
func xpakValues(index, data []byte) (map[string]string, error) {
	values := map[string]string{}

	for len(index) > 0 {
		if len(index) < xpakField {
			return nil, errXpak
		}

		nameLength := int(binary.BigEndian.Uint32(index))
		if len(index) < xpakField+nameLength+2*xpakField {
			return nil, errXpak
		}

		name := string(index[xpakField : xpakField+nameLength])
		fields := index[xpakField+nameLength:]
		offset, length := int64(binary.BigEndian.Uint32(fields)), int64(binary.BigEndian.Uint32(fields[xpakField:]))

		if offset+length > int64(len(data)) {
			return nil, errXpak
		}

		values[name] = strings.TrimSuffix(string(data[offset:offset+length]), "\n")
		index = fields[2*xpakField:]
	}

	return values, nil
}
