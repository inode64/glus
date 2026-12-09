package pkgdb

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"

	"github.com/inode64/glus/fsroot"
)

// decimal is the base of the numbers that a fingerprint hashes.
const decimal = 10

// Fingerprint hashes the modification times and the sizes of the files names of dir in root, but those that do not
// exist: a package manager that installs or removes a package changes one of them, so comparing the fingerprints
// taken before and after a scan detects one that ran meanwhile.
func Fingerprint(root *fsroot.Root, dir string, names []string) (string, error) {
	hash := sha256.New()

	for _, name := range names {
		info, err := root.Lstat(path.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", err
		}

		_, err = io.WriteString(hash, name+" "+strconv.FormatInt(info.ModTime().UnixNano(), decimal)+" "+
			strconv.FormatInt(info.Size(), decimal)+"\n")
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", name, err)
		}
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}
