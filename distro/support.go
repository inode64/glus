package distro

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/inode64/glus/fsroot"
)

// distroInfo is where distro-info-data keeps the dates of each release, one file for each distribution.
const distroInfo = "/usr/share/distro-info"

// ErrUnknownRelease reports a release that the data of its distribution does not list.
var ErrUnknownRelease = errors.New("not listed by distro-info-data")

// Support tells until when a release gets its security updates.
type Support struct {
	// Ends is when the support of the release ends, with its long-term support: zero for one that has no date yet.
	Ends time.Time
	// Extended is when the support that has to be subscribed to ends, as Ubuntu ESM and Debian ELTS, or zero.
	Extended time.Time
}

// ReadSupport reads the support of release from the data that distro-info-data installs in the tree of root, by
// the code name of the release. It fails with fs.ErrNotExist without the data of its distribution, and with
// ErrUnknownRelease when that does not list it.
func ReadSupport(root *fsroot.Root, release Release) (Support, error) {
	var support Support

	name := path.Join(distroInfo, release.ID+".csv")

	file, err := root.Open(name)
	if err != nil {
		return support, fmt.Errorf("read %s: %w", name, err)
	}

	support, err = findSupport(csv.NewReader(file), release.Codename)

	return support, errors.Join(err, file.Close())
}

// findSupport reads the support of the release of series from the rows of reader, whose first one names the
// columns: Debian's add eol-lts and eol-elts to eol, and Ubuntu's eol-server and eol-esm.
func findSupport(reader *csv.Reader, series string) (Support, error) {
	var support Support

	// The rows of older releases have fewer columns.
	reader.FieldsPerRecord = -1

	header, err := reader.Read()
	if err != nil {
		return support, fmt.Errorf("read the columns: %w", err)
	}

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return support, fmt.Errorf("%s: %w", series, ErrUnknownRelease)
		}

		if err != nil {
			return support, fmt.Errorf("read the releases: %w", err)
		}

		if column(header, row, "series") != series || series == "" {
			continue
		}

		support.Ends, err = latest(header, row, "eol", "eol-lts", "eol-server")
		if err != nil {
			return Support{}, err
		}

		support.Extended, err = latest(header, row, "eol-esm", "eol-elts")

		return support, err
	}
}

// column is the value of the column name in row, or empty.
func column(header, row []string, name string) string {
	index := slices.Index(header, name)
	if index < 0 || index >= len(row) {
		return ""
	}

	return row[index]
}

// latest is the latest of the dates of the columns names in row, or zero when none has one.
func latest(header, row []string, names ...string) (time.Time, error) {
	var last time.Time

	for _, name := range names {
		value := column(header, row, name)
		if value == "" {
			continue
		}

		date, err := time.Parse(time.DateOnly, value)
		if err != nil {
			return time.Time{}, fmt.Errorf("read %s: %w", name, err)
		}

		if date.After(last) {
			last = date
		}
	}

	return last, nil
}
