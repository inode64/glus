// Package fakeprogram writes the shell scripts that the tests run in place of the programs of the system.
package fakeprogram

import (
	"os"
	"path/filepath"
	"testing"
)

// Write writes script as the shell program name in dir, and returns its path.
func Write(tb testing.TB, dir, name, script string) string {
	tb.Helper()

	program := filepath.Join(dir, name)

	err := os.WriteFile(program, []byte("#!/bin/sh\n"+script+"\n"), 0o700) //nolint:gosec // The fake must run.
	if err != nil {
		tb.Fatal(err)
	}

	return program
}
