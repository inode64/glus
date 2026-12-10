package webapps

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
)

// UnfinishedDir keeps, for each copy being upgraded, the versions of the upgrade until the commands after it
// succeed: webapp-config records the new version as soon as it replaced the files, even when they fail.
const UnfinishedDir = "/var/lib/glus/webapps-unfinished"

// unfinishedName is the file of the copy at dir in UnfinishedDir: dir escaped as one name.
func unfinishedName(dir string) string {
	return path.Join(UnfinishedDir, url.PathEscape(dir))
}

// Unfinished is the version from which the copy was upgraded to the version that webapp-config records, when the
// commands after that upgrade have not succeeded since, or empty. The mark of an upgrade to another version, one
// that failed before webapp-config upgraded the copy, does not count.
func (i *Install) Unfinished(root *fsroot.Root) (string, error) {
	content, err := root.ReadFile(unfinishedName(i.Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("unfinished upgrades: %w", err)
	}

	from, target, _ := strings.Cut(strings.TrimSpace(string(content)), " ")
	if target != i.Version {
		return "", nil
	}

	return from, nil
}

// MarkUnfinished records that the copy at dir is being upgraded from a version to target.
func MarkUnfinished(root *fsroot.Root, dir, from, target string) error {
	err := os.MkdirAll(root.Host(UnfinishedDir), stateDirMode) //nolint:gosec // Read by everyone, as /var/lib.
	if err != nil {
		return fmt.Errorf("unfinished upgrades: %w", err)
	}

	return atomicfile.Replace(root.Host(unfinishedName(dir)), []byte(from+" "+target+"\n"))
}

// MarkFinished records that the commands after the upgrade of the copy at dir succeeded.
func MarkFinished(root *fsroot.Root, dir string) error {
	err := os.Remove(root.Host(unfinishedName(dir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("unfinished upgrades: %w", err)
	}

	return nil
}
