// Package vdbtest builds trees with an installed-package database for tests of code that reads them.
package vdbtest

import (
	_ "embed"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// environment is the environment that Environment saves, compressed as Portage saves it. It sets DESCRIPTION over
// two lines, with escaped quotes; EVCS_STORE_DIRS, the checkout /var/cache/distfiles/git3-src/example_live.git;
// SRC_URI, gone-1.tar.gz and, renamed, gone-manual-1.pdf; and a SRC_URI in a function, which sets nothing.
//
//go:embed testdata/environment.bz2
var environment []byte

// quoted is an environment with the values that bash 5.3 escapes: the SRC_URI of an ebuild that spreads it over lines,
// plain-1.tar.gz and, renamed, it's-1.tar.gz; a DESCRIPTION with a backslash and characters that do not print; and
// EVCS_STORE_DIRS, the checkouts ?p=a.git and ~me_$b.git of /var/cache/distfiles/git3-src.
//
//go:embed testdata/quoted.bz2
var quoted []byte

// Environment saves for cpv, installed in the tree at dir, the environment that Portage would have saved.
func Environment(tb testing.TB, dir, cpv string) {
	tb.Helper()
	saveEnvironment(tb, dir, cpv, environment)
}

// QuotedEnvironment saves for cpv, as Environment does, one whose SRC_URI bash quoted as $'...'.
func QuotedEnvironment(tb testing.TB, dir, cpv string) {
	tb.Helper()
	saveEnvironment(tb, dir, cpv, quoted)
}

func saveEnvironment(tb testing.TB, dir, cpv string, content []byte) {
	tb.Helper()

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		tb.Fatal(err)
	}

	File(tb, dir, path.Join(vdb.DatabaseDir, parsed.Category, parsed.PF(), "environment.bz2"), string(content))
}

// Install records cpv as installed in the tree at dir, with its SLOT and the given CONTENTS lines.
func Install(tb testing.TB, dir, cpv, slot string, contents ...string) {
	tb.Helper()

	parsed, err := atom.ParseCPV(cpv)
	if err != nil {
		tb.Fatal(err)
	}

	pkgDir := path.Join(vdb.DatabaseDir, parsed.Category, parsed.PF())
	File(tb, dir, path.Join(pkgDir, "CONTENTS"), strings.Join(contents, "\n")+"\n")
	File(tb, dir, path.Join(pkgDir, "SLOT"), slot+"\n")
	File(tb, dir, path.Join(pkgDir, "repository"), "gentoo\n")
}

// File writes a regular file at name in the tree at dir, creating its parent directories.
func File(tb testing.TB, dir, name, content string) {
	tb.Helper()

	Dir(tb, dir, path.Dir(name))

	err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600)
	if err != nil {
		tb.Fatal(err)
	}
}

// Dir creates the directory name, and its parents, in the tree at dir.
func Dir(tb testing.TB, dir, name string) {
	tb.Helper()

	err := os.MkdirAll(filepath.Join(dir, name), 0o700)
	if err != nil {
		tb.Fatal(err)
	}
}

// Link creates a symbolic link at name in the tree at dir, with target written as given.
func Link(tb testing.TB, dir, name, target string) {
	tb.Helper()

	Dir(tb, dir, path.Dir(name))

	err := os.Symlink(target, filepath.Join(dir, name))
	if err != nil {
		tb.Fatal(err)
	}
}

// Root opens dir as the root of a tree.
func Root(tb testing.TB, dir string) *fsroot.Root {
	tb.Helper()

	root, err := fsroot.New(dir)
	if err != nil {
		tb.Fatal(err)
	}

	return root
}
