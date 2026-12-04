package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

//nolint:paralleltest // The injected version is package state shared with every caller.
func TestLineFollowsInjectedVersion(t *testing.T) {
	injected := version

	t.Cleanup(func() { version = injected })

	version = ""

	// Test binaries carry no module version, so only the fallback names them.
	if release, _ := identity(); release != "devel" {
		t.Fatalf("identity() without injection = %q; want devel", release)
	}

	version = "release-test"

	line := Line()
	if !strings.HasPrefix(line, "glus release-test (") || !strings.Contains(line, runtime.Version()) {
		t.Fatalf("Line() = %q; want program, release and Go version", line)
	}
}

func TestVCSRevisionShortensAndMarksLocalChanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		want     string
		settings []debug.BuildSetting
	}{
		{name: "no revision", settings: nil, want: ""},
		{
			name:     "clean",
			settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef0123"}},
			want:     "0123456789ab",
		},
		{
			name: "modified",
			settings: []debug.BuildSetting{
				{Key: "vcs.modified", Value: "true"},
				{Key: "vcs.revision", Value: "abc"},
			},
			want: "abc-dirty",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := vcsRevision(test.settings); got != test.want {
				t.Fatalf("vcsRevision() = %q; want %q", got, test.want)
			}
		})
	}
}
