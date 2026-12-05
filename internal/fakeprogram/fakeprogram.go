// Package fakeprogram writes the shell scripts that the tests run in place of the programs of the system.
package fakeprogram

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Write writes script as the shell program name in dir, and returns its path.
func Write(tb testing.TB, dir, name, script string) string {
	tb.Helper()

	program := filepath.Join(dir, name)

	// A child that another test forks while the file is open for writing holds it open until it runs its program,
	// and running the fake meanwhile fails with "text file busy" (https://go.dev/issue/22315). No fork happens while
	// ForkLock is held for reading.
	syscall.ForkLock.RLock()

	err := os.WriteFile(program, []byte("#!/bin/sh\n"+script+"\n"), 0o700) //nolint:gosec // The fake must run.

	syscall.ForkLock.RUnlock()

	if err != nil {
		tb.Fatal(err)
	}

	return program
}
