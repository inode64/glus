// Package fsroot reads a system tree the way Portage's ROOT sees it: paths are absolute within the tree, and
// symbolic links resolve inside it, so an absolute link target never escapes to the running system.
//
// Every read of a path that a package database, a rule file or an operator names goes through a Root.
package fsroot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// maxLinks bounds the symbolic links followed while resolving one path, as the kernel does.
const maxLinks = 40

// ErrLoop reports a path that needs more than 40 symbolic links to resolve.
var ErrLoop = errors.New("too many levels of symbolic links")

// Root is a system tree mounted at a directory of the running system, "/" for the running system itself.
// Its methods are safe for concurrent use.
type Root struct {
	dirs map[string]string
	dir  string
	mu   sync.Mutex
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

	return &Root{dirs: map[string]string{}, dir: abs, mu: sync.Mutex{}}, nil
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

// Host returns the path of the running system that holds p.
func (r *Root) Host(p string) string {
	if r.dir == "/" {
		return Clean(p)
	}

	return r.dir + Clean(p)
}

// Lstat describes p without following a final symbolic link.
func (r *Root) Lstat(p string) (fs.FileInfo, error) {
	info, err := os.Lstat(r.Host(p))

	return info, treeError("lstat", p, err)
}

// ReadDir lists the directory p, sorted by name.
func (r *Root) ReadDir(p string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(r.Host(p))

	return entries, treeError("readdir", p, err)
}

// Open opens p for reading.
func (r *Root) Open(p string) (*os.File, error) {
	file, err := os.Open(r.Host(p))

	return file, treeError("open", p, err)
}

// ReadFile reads the whole file p, such as a configuration file.
func (r *Root) ReadFile(p string) ([]byte, error) {
	content, err := os.ReadFile(r.Host(p))

	return content, treeError("read", p, err)
}

// Readlink returns the target of the symbolic link p as written.
func (r *Root) Readlink(p string) (string, error) {
	target, err := os.Readlink(r.Host(p))

	return target, treeError("readlink", p, err)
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
	return r.resolve(p)
}

// RealDir resolves the symbolic links of dir like Realpath, but keeps a missing or unresolvable
// tail as written. Results are cached, so resolving the parent of every path of a package database stays cheap.
func (r *Root) RealDir(dir string) string {
	dir = Clean(dir)
	if dir == "/" {
		return dir
	}

	r.mu.Lock()
	cached, found := r.dirs[dir]
	r.mu.Unlock()

	if found {
		return cached
	}

	resolved := path.Join(r.RealDir(path.Dir(dir)), path.Base(dir))

	info, err := r.Lstat(resolved)
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		target, err := r.resolve(resolved)
		if err == nil {
			resolved = target
		}
	}

	r.mu.Lock()
	r.dirs[dir] = resolved
	r.mu.Unlock()

	return resolved
}

// resolve walks start one component at a time, replacing each symbolic link by its target; an absolute target
// restarts from the top of the tree and ".." never climbs above it.
func (r *Root) resolve(start string) (string, error) {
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

		info, err := r.Lstat(next)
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

		target, err := r.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", start, err)
		}

		if strings.HasPrefix(target, "/") {
			resolved = "/"
		}

		pending = append(components(target), pending...)
	}

	return resolved, nil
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
