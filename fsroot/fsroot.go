// Package fsroot reads a system tree the way Portage's ROOT sees it: paths are absolute within the tree, and
// symbolic links resolve inside it, so an absolute link target never escapes to the running system.
//
// Every read of a path that a package database, a rule file or an operator names goes through a Root.
package fsroot

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// maxLinks bounds the symbolic links followed while resolving one path, as the kernel does.
const maxLinks = 40

// ErrLoop reports a path that needs more than 40 symbolic links to resolve.
var ErrLoop = errors.New("too many levels of symbolic links")

// Absent tells whether err is that of a path that does not exist, or that lies below a file, which holds nothing. Any
// other error leaves unknown whether the path is there.
func Absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// Root is a system tree mounted at a directory of the running system, "/" for the running system itself.
// Its methods are safe for concurrent use.
type Root struct {
	dirs map[string]realDir
	dir  string
	mu   sync.Mutex
}

// realDir is a directory with its links resolved within the tree, and what kept a component from resolving.
type realDir struct {
	err  error
	path string
}

// New returns the tree at dir; an empty dir is the running system.
func New(dir string) (*Root, error) {
	if dir == "" {
		dir = "/"
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve root %s: %w", dir, err)
	}

	// The mount table names the directory itself: a root reached through a link would match none of its mounts.
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("open root: %w", err)
	}

	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("open root: %w", err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("open root %s: %w", abs, syscall.ENOTDIR)
	}

	return &Root{dirs: map[string]realDir{}, dir: abs, mu: sync.Mutex{}}, nil
}

// Dir is the directory of the running system where the tree is mounted, its links resolved.
func (r *Root) Dir() string {
	return r.dir
}

// Clean returns p as a clean absolute path within the tree. The paths of CONTENTS are clean already: they are
// returned as they are, for path.Clean would copy each of them, byte by byte, to give it back the same.
func Clean(p string) string {
	if isClean(p) {
		return p
	}

	return path.Clean("/" + p)
}

// isClean tells whether path.Clean leaves the absolute path name as it is: it has no doubled slash, no "." or ".."
// element and no slash at the end, but for "/". strings.Contains finds them faster than a walk of the elements.
func isClean(name string) bool {
	if name == "/" {
		return true
	}

	return strings.HasPrefix(name, "/") && !strings.HasSuffix(name, "/") && !strings.Contains(name, "//") &&
		!strings.Contains(name, "/./") && !strings.HasSuffix(name, "/.") &&
		!strings.Contains(name, "/../") && !strings.HasSuffix(name, "/..")
}

// Within tells whether name is dir or a path below it, both clean absolute paths: every one is within "/".
func Within(name, dir string) bool {
	return name == dir || strings.HasPrefix(name, strings.TrimSuffix(dir, "/")+"/")
}

// Up yields name, a clean absolute path, then each directory above it, up to "/".
func Up(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for dir := name; yield(dir); dir = path.Dir(dir) {
			// path.Dir leaves "/" and "." as they are: a relative name stops at ".".
			if dir == "/" || dir == "." {
				return
			}
		}
	}
}

// WithinAny tells whether name is one of dirs or a path below one, as Within.
func WithinAny(name string, dirs ...string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return Within(name, dir) })
}

// Host returns the path of the running system that holds p.
func (r *Root) Host(p string) string {
	if r.dir == "/" {
		return Clean(p)
	}

	return r.dir + Clean(p)
}

// Inside is the path within the tree of host, a path of the running system such as a mount point that the kernel
// names, and whether host lies within the tree at all. It is the reverse of Host.
func (r *Root) Inside(host string) (string, bool) {
	if r.dir == "/" {
		return host, true
	}

	if host == r.dir {
		return "/", true
	}

	inside, within := strings.CutPrefix(host, r.dir+"/")
	if !within {
		return "", false
	}

	return "/" + inside, true
}

// Lstat describes name without following a final symbolic link.
func (r *Root) Lstat(name string) (fs.FileInfo, error) {
	resolved, err := r.inTree(name)
	if err != nil {
		return nil, treeError("lstat", name, err)
	}

	info, err := os.Lstat(r.Host(resolved))

	return info, treeError("lstat", name, err)
}

// Stat describes name, following its links within the tree, as the reads do: a link to a directory is a directory.
func (r *Root) Stat(name string) (fs.FileInfo, error) {
	resolved, err := r.followed(name)
	if err != nil {
		return nil, treeError("stat", name, err)
	}

	info, err := os.Stat(r.Host(resolved))

	return info, treeError("stat", name, err)
}

// ReadDir lists the directory name, sorted by name.
func (r *Root) ReadDir(name string) ([]fs.DirEntry, error) {
	resolved, err := r.followed(name)
	if err != nil {
		return nil, treeError("readdir", name, err)
	}

	entries, err := os.ReadDir(r.Host(resolved))

	return entries, treeError("readdir", name, err)
}

// Open opens name for reading.
func (r *Root) Open(name string) (*os.File, error) {
	resolved, err := r.followed(name)
	if err != nil {
		return nil, treeError("open", name, err)
	}

	file, err := os.Open(r.Host(resolved))

	return file, treeError("open", name, err)
}

// ReadFile reads the whole file name, such as a configuration file.
func (r *Root) ReadFile(name string) ([]byte, error) {
	resolved, err := r.followed(name)
	if err != nil {
		return nil, treeError("read", name, err)
	}

	content, err := os.ReadFile(r.Host(resolved))

	return content, treeError("read", name, err)
}

// ReadFileLimit reads at most limit bytes of the file name, such as a file of /proc or of a package that could be
// any size.
func (r *Root) ReadFileLimit(name string, limit int64) ([]byte, error) {
	file, err := r.Open(name)
	if err != nil {
		return nil, err
	}

	content, readErr := io.ReadAll(io.LimitReader(file, limit))
	closeErr := file.Close()

	if readErr != nil || closeErr != nil {
		return nil, treeError("read", name, cmp.Or(readErr, closeErr))
	}

	return content, nil
}

// Readlink returns the target of the symbolic link name as written.
func (r *Root) Readlink(name string) (string, error) {
	resolved, err := r.inTree(name)
	if err != nil {
		return "", treeError("readlink", name, err)
	}

	target, err := os.Readlink(r.Host(resolved))

	return target, treeError("readlink", name, err)
}

// Files are the regular files below the directory dir, by their names relative to it, with their descriptions. It
// follows no link below dir, and leaves out the directories that it cannot read.
func (r *Root) Files(dir string) iter.Seq2[string, fs.FileInfo] {
	return r.FilesWithErrors(dir, nil)
}

// FilesWithErrors walks the same files as Files. For each directory it cannot list or entry it cannot inspect,
// it calls report with the name relative to dir and the error. A nil report ignores these errors.
func (r *Root) FilesWithErrors(dir string, report func(string, error)) iter.Seq2[string, fs.FileInfo] {
	if report == nil {
		report = func(string, error) {}
	}

	return func(yield func(string, fs.FileInfo) bool) {
		for pending := []string{"."}; len(pending) > 0; {
			current := pending[len(pending)-1]
			pending = pending[:len(pending)-1]

			entries, err := r.ReadDir(path.Join(dir, current))
			if err != nil {
				report(current, err)

				continue
			}

			for _, entry := range entries {
				name := path.Join(current, entry.Name())
				info, err := entry.Info()

				switch {
				case err != nil:
					report(name, treeError("lstat", path.Join(dir, name), err))
				case entry.IsDir():
					pending = append(pending, name)
				case info.Mode().IsRegular() && !yield(name, info):
					return
				}
			}
		}
	}
}

// treeError names the path within the tree, not on the running system, so messages read the same for any root.
func treeError(operation, name string, err error) error {
	if err == nil {
		return nil
	}

	pathErr, isPathErr := errors.AsType[*fs.PathError](err)
	if isPathErr {
		return &fs.PathError{Op: operation, Path: Clean(name), Err: pathErr.Err}
	}

	return fmt.Errorf("%s %s: %w", operation, Clean(name), err)
}

// Realpath resolves every symbolic link in p within the tree. A missing component is an error that wraps
// fs.ErrNotExist; a loop wraps ErrLoop.
func (r *Root) Realpath(p string) (string, error) {
	return r.resolve(p, nil)
}

// WalkPath visits each file or directory as Realpath resolves p, including each link before it is followed.
// An error from visit stops the walk.
func (r *Root) WalkPath(p string, visit func(string) error) error {
	_, err := r.resolve(p, visit)

	return err
}

// RealDir resolves the symbolic links of dir like Realpath, but keeps a missing or unresolvable
// tail as written. Results are cached, so resolving the parent of every path of a package database stays cheap.
func (r *Root) RealDir(dir string) string {
	return r.realDir(dir).path
}

// inTree is name with the links of its directory resolved within the tree, so that the running system follows none
// of them, or what keeps one from resolving. In the running system's own tree, they resolve alike.
func (r *Root) inTree(name string) (string, error) {
	name = Clean(name)
	if r.dir == "/" || name == "/" {
		return name, nil
	}

	dir := r.realDir(path.Dir(name))
	if dir.err != nil {
		return "", dir.err
	}

	return path.Join(dir.path, path.Base(name)), nil
}

// followed is name with all its links resolved within the tree, for the reads that follow a last link too.
func (r *Root) followed(name string) (string, error) {
	if r.dir == "/" {
		return Clean(name), nil
	}

	return r.Realpath(name)
}

// realDir resolves dir as RealDir does, and keeps what kept a component from resolving.
func (r *Root) realDir(dir string) realDir {
	dir = Clean(dir)
	if dir == "/" {
		return realDir{err: nil, path: dir}
	}

	r.mu.Lock()
	cached, found := r.dirs[dir]
	r.mu.Unlock()

	if found {
		return cached
	}

	parent := r.realDir(path.Dir(dir))
	result := realDir{err: parent.err, path: path.Join(parent.path, path.Base(dir))}

	// The parent is resolved: the running system follows no link before the last component.
	info, err := os.Lstat(r.Host(result.path))
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		var target string

		target, err = r.Realpath(result.path)
		if err == nil {
			result.path = target
		}
	}

	if result.err == nil && err != nil {
		result.err = treeError("lstat", result.path, err)
	}

	r.mu.Lock()
	r.dirs[dir] = result
	r.mu.Unlock()

	return result
}

// resolve walks start one component at a time, replacing each symbolic link by its target; an absolute target
// restarts from the top of the tree and ".." never climbs above it.
func (r *Root) resolve(start string, visit func(string) error) (string, error) {
	pending := components(start)
	resolved := "/"

	for links := 0; len(pending) > 0; {
		name := pending[0]
		pending = pending[1:]

		if name == ".." {
			resolved = path.Dir(resolved)

			continue
		}

		next := path.Join(resolved, name)

		info, err := r.component(next, visit)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", start, err)
		}

		if info.Mode()&fs.ModeSymlink == 0 {
			resolved = next

			continue
		}

		links++
		if links > maxLinks {
			return "", fmt.Errorf("resolve %s: %w", start, ErrLoop)
		}

		target, err := os.Readlink(r.Host(next))
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", start, treeError("readlink", next, err))
		}

		if strings.HasPrefix(target, "/") {
			resolved = "/"
		}

		pending = append(components(target), pending...)
	}

	return resolved, nil
}

// Only the last component can still be a link. Visit it before following it to its target.
func (r *Root) component(name string, visit func(string) error) (fs.FileInfo, error) {
	info, err := os.Lstat(r.Host(name))
	if err != nil {
		return nil, treeError("lstat", name, err)
	}

	if visit != nil {
		err = visit(name)
	}

	return info, err
}

// components splits p into its names, dropping empty and "." names but keeping "..".
func components(p string) []string {
	parts := strings.Split(p, "/")

	names := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" && part != "." {
			names = append(names, part)
		}
	}

	return names
}
