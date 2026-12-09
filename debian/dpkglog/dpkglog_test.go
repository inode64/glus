package dpkglog_test

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inode64/glus/debian/dpkglog"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// sample is the dpkg.log of a Debian 13 container where apt installed cowsay, upgraded the packages with security
// updates, removed cowsay, purged perl, installed cowsay again and reinstalled it.
//
//go:embed testdata/debian-13.log
var sample string

// The first actions on the package old in the rotated logs.
const (
	installedOld = "00:00:00 install old:all  1"
	upgradedOld  = "00:00:00 upgrade old:all 1 2"
)

func describe(actions []dpkglog.Action) []string {
	described := make([]string, 0, len(actions))

	for _, action := range actions {
		described = append(described, strings.Join([]string{
			action.When.Format(time.TimeOnly), string(action.Kind), action.Name + ":" + action.Architecture,
			action.Previous, action.Version,
		}, " "))
	}

	return described
}

func TestReadTheActionsOfApt(t *testing.T) {
	t.Parallel()

	log, err := dpkglog.Read(strings.NewReader(sample), time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	got := describe(log.Actions)
	want := []string{
		"14:51:51 install perl-modules-5.40:all  5.40.1-6+deb13u1",
		"14:51:54 upgrade libc6:amd64 2.41-12+deb13u5 2.41-12+deb13u6",
		"14:51:58 remove cowsay:all 3.03+dfsg2-8 ",
		"14:51:59 purge perl:amd64 5.40.1-6+deb13u1 ",
		"14:52:04 upgrade cowsay:all 3.03+dfsg2-8 3.03+dfsg2-8",
	}

	for _, line := range want {
		if !slices.Contains(got, line) {
			t.Errorf("Read() has not %q", line)
		}
	}

	if len(got) != 25 || len(log.Unfinished) != 0 {
		t.Errorf("Read() = %d actions and %q unfinished; want 25 and none", len(got), describe(log.Unfinished))
	}

	if when := log.Actions[0].When; when.Location() != time.UTC || when.Format(time.DateOnly) != "2026-12-09" {
		t.Errorf("Read() first action at %v", when)
	}
}

func TestReadLeavesUnfinishedWhatDidNotReachItsState(t *testing.T) {
	t.Parallel()

	log, err := dpkglog.Read(strings.NewReader(`2026-01-02 03:04:05 startup archives unpack
2026-01-02 03:04:05 upgrade broken:amd64 1.0-1 1.0-2
2026-01-02 03:04:05 status half-installed broken:amd64 1.0-1
2026-01-02 03:04:06 upgrade broken:amd64 1.0-1 1.0-2
2026-01-02 03:04:06 status unpacked broken:amd64 1.0-2
2026-01-02 03:04:06 upgrade trigger:amd64 2 3
2026-01-02 03:04:07 status installed trigger:amd64 2
2026-01-02 03:04:07 status triggers-pending trigger:amd64 3
2026-01-02 03:04:08 remove gone:all 4 <none>
2026-01-02 03:04:08 status config-files gone:all 4
2026-01-02 03:04:09 purge gone:all 4 <none>
2026-01-02 03:04:09 status config-files gone:all 4
not a line of dpkg
2026-01-02 03:04:10 conffile /etc/foo keep
`), time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	done := []string{"03:04:06 upgrade trigger:amd64 2 3", "03:04:08 remove gone:all 4 "}
	unfinished := []string{
		"03:04:05 upgrade broken:amd64 1.0-1 1.0-2", "03:04:06 upgrade broken:amd64 1.0-1 1.0-2",
		"03:04:09 purge gone:all 4 ",
	}

	if got := describe(log.Actions); !slices.Equal(got, done) {
		t.Errorf("Read() actions = %q; want %q", got, done)
	}

	if got := describe(log.Unfinished); !slices.Equal(got, unfinished) {
		t.Errorf("Read() unfinished = %q; want %q", got, unfinished)
	}
}

// gzipped is content compressed as logrotate compresses the older logs.
func gzipped(t *testing.T, content string) string {
	t.Helper()

	var compressed bytes.Buffer

	writer := gzip.NewWriter(&compressed)

	_, err := writer.Write([]byte(content))
	if err == nil {
		err = writer.Close()
	}

	if err != nil {
		t.Fatal(err)
	}

	return compressed.String()
}

func TestReadAllFollowsTheRotations(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	vdbtest.File(t, dir, "/var/log/dpkg.log.2.gz", gzipped(t, "2026-01-01 00:00:00 install old:all <none> 1\n"+
		"2026-01-01 00:00:00 status installed old:all 1\n"))
	vdbtest.File(t, dir, "/var/log/dpkg.log.1", "2026-02-01 00:00:00 upgrade old:all 1 2\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log", "2026-03-01 00:00:00 status installed old:all 2\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log.old", "2026-04-01 00:00:00 install other:all <none> 1\n")

	log, err := dpkglog.ReadAll(vdbtest.Root(t, dir), time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{installedOld, upgradedOld}
	if got := describe(log.Actions); !slices.Equal(got, want) || len(log.Unfinished) != 0 {
		t.Fatalf("ReadAll() = %q, unfinished %q; want %q", got, describe(log.Unfinished), want)
	}
}

// logrotate with dateext names the logs after their date, and keeps those that it numbered before.
func TestReadAllFollowsTheRotationsNamedAfterTheirDate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	vdbtest.File(t, dir, "/var/log/dpkg.log.1", "2026-01-01 00:00:00 install old:all <none> 1\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log-20261101.gz", gzipped(t, "2026-01-01 00:00:00 status installed old:all 1\n"+
		"2026-11-01 00:00:00 upgrade old:all 1 2\n"))
	vdbtest.File(t, dir, "/var/log/dpkg.log-20261201", "2026-11-02 00:00:00 status installed old:all 2\n"+
		"2026-11-03 00:00:00 upgrade old:all 2 3\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log", "2026-12-02 00:00:00 status installed old:all 3\n")
	vdbtest.File(t, dir, "/var/log/dpkg.log-old", "2026-12-03 00:00:00 install other:all <none> 1\n")

	log, err := dpkglog.ReadAll(vdbtest.Root(t, dir), time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{installedOld, upgradedOld, "00:00:00 upgrade old:all 2 3"}
	if got := describe(log.Actions); !slices.Equal(got, want) || len(log.Unfinished) != 0 {
		t.Fatalf("ReadAll() = %q, unfinished %q; want %q", got, describe(log.Unfinished), want)
	}
}

func TestReadTellsTheRuns(t *testing.T) {
	t.Parallel()

	// apt unpacks and configures in turns; the run of a timer comes hours later.
	log, err := dpkglog.Read(strings.NewReader(`2026-01-02 03:00:00 startup archives unpack
2026-01-02 03:00:01 upgrade libc6:amd64 2.41-12 2.41-13
2026-01-02 03:00:02 startup packages configure
2026-01-02 03:00:04 status installed libc6:amd64 2.41-13
2026-01-02 03:04:00 startup archives unpack
2026-01-02 03:04:01 install nano:amd64 <none> 8.4-1
2026-01-02 03:04:02 status installed nano:amd64 8.4-1
2026-01-02 09:00:00 startup packages remove
2026-01-02 09:00:01 remove nano:amd64 8.4-1 <none>
2026-01-02 09:00:02 status config-files nano:amd64 8.4-1
`), time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	runs := make([]string, 0, len(log.Actions))
	for _, action := range log.Actions {
		runs = append(runs, action.Name+" "+action.Run.Format(time.TimeOnly))
	}

	if want := []string{"libc6 03:00:00", "nano 03:00:00", "nano 09:00:00"}; !slices.Equal(runs, want) {
		t.Errorf("runs = %q; want %q", runs, want)
	}
}

func TestReadFileReadsACompressedLog(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/var/log/dpkg.log.3.gz", gzipped(t, "2026-01-01 00:00:00 install old:all <none> 1\n"+
		"2026-01-01 00:00:00 status installed old:all 1\n"))

	log, err := dpkglog.ReadFile(vdbtest.Root(t, dir), "/var/log/dpkg.log.3.gz", time.UTC)
	if want := []string{installedOld}; err != nil || !slices.Equal(describe(log.Actions), want) {
		t.Errorf("ReadFile() = %q, %v; want %q", describe(log.Actions), err, want)
	}
}

func TestReadAllReportsACorruptLog(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	vdbtest.File(t, dir, "/var/log/dpkg.log.2.gz", "not gzip")

	_, err := dpkglog.ReadAll(vdbtest.Root(t, dir), time.UTC)
	if err == nil || !strings.Contains(err.Error(), "dpkg.log.2.gz") {
		t.Fatalf("ReadAll() error = %v", err)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(sample)

	f.Fuzz(func(t *testing.T, content string) {
		log, err := dpkglog.Read(strings.NewReader(content), time.UTC)
		if err != nil {
			return
		}

		for _, action := range slices.Concat(log.Actions, log.Unfinished) {
			if action.Name == "" || action.When.IsZero() {
				t.Fatalf("Read(%q) = %+v", content, action)
			}
		}
	})
}
