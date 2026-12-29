package updatecmd

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// emergeFailures is what emerge tells of a run in which a build fails with its output shown, another without it,
// whose build log tells the disk filled, a download fails its checksum, and a merge collides with the files of
// another package, as emerge --keep-going tells them, with colors.
const emergeFailures = `>>> Emerging (1 of 4) dev-libs/foo-1.2::gentoo
>>> Compiling source in /var/tmp/portage/dev-libs/foo-1.2/work/foo-1.2 ...
make -j4
x86_64-pc-linux-gnu-gcc -O2 -c foo.c
foo.c:12:5: error: implicit declaration of function 'bar' [-Wimplicit-function-declaration]
foo.c:12:5: error: implicit declaration of function 'bar' [-Wimplicit-function-declaration]
make: *** [Makefile:10: foo.o] Error 1
` + " \x1b[31;01m*\x1b[0m" + ` ERROR: dev-libs/foo-1.2::gentoo failed (compile phase):
 *   emake failed
 *
 * If you need support, post the output of ` + "`emerge --info '=dev-libs/foo-1.2::gentoo'`" + `,
 * The complete build log is located at '/var/tmp/portage/dev-libs/foo-1.2/temp/build.log'.
 * Working directory: '/var/tmp/portage/dev-libs/foo-1.2/work/foo-1.2'
>>> Emerging (2 of 4) dev-lang/big-3::gentoo
 * ERROR: dev-lang/big-3::gentoo failed (install phase):
 *   ninja install failed
 * The complete build log is located at 'BIGLOG'.
!!! Fetched file: baz-1.0.tar.gz VERIFY FAILED!
!!! Reason: Filesize does not match recorded size
!!! Couldn't download 'baz-1.0.tar.gz'. Aborting.
!!! Fetch failed for 'net-misc/baz-1.0', Log file:
!!!  '/var/tmp/portage/net-misc/baz-1.0/temp/build.log'
 * Detected file collision(s):
 * 
 * 	/usr/bin/qux
 * 
 * Package 'app-misc/qux-2' NOT merged due to file collisions. If necessary, refer to your elog messages for
 * The following packages have failed to build, install, or execute postinst:
 *
 *  (dev-libs/foo-1.2:0/0::gentoo, ebuild scheduled for merge), Log file:
 *   '/var/tmp/portage/dev-libs/foo-1.2/temp/build.log'
 *  (app-misc/qux-2:0/0::gentoo, ebuild scheduled for merge), Log file:
 *   '/var/tmp/portage/app-misc/qux-2/temp/build.log'

 * Messages for package dev-libs/foo-1.2:
 * ERROR: dev-libs/foo-1.2::gentoo failed (compile phase):
 *   emake failed
`

func TestTheSummaryTellsWhyTheBuildsFailed(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\n")
	bigLog := filepath.Join(fix.dir, "big-build.log")
	fix.write(t, "big-build.log", strings.Repeat("filler\n", 100)+
		"/usr/lib/gcc/x86_64-pc-linux-gnu/14/../../../../x86_64-pc-linux-gnu/bin/ld: final link failed: "+
		"No space left on device\nninja: build stopped: subcommand failed.\n")
	fix.write(t, "emerge.out", strings.ReplaceAll(emergeFailures, "BIGLOG", bigLog))
	fix.behave(t, emergeFn, `printf 'Fake emerge: %s\n' "$*"
case " $* " in *" --keep-going "*) cat "$FAKES/emerge.out"; exit 1 ;; esac`)

	got := fix.run(t, noSync, noSec, colorOff, quietFlag)
	assertStatus(t, got, 1)

	summary := fix.runFile(t, summaryTx)
	assertContains(t, summary, "\nFailures (the logs of the commands tell the rest):\n"+
		"  dev-libs/foo-1.2: compile error\n"+
		"    emake failed\n"+
		"    foo.c:12:5: error: implicit declaration of function 'bar' [-Wimplicit-function-declaration]\n"+
		"    Build log: /var/tmp/portage/dev-libs/foo-1.2/temp/build.log\n"+
		"  dev-lang/big-3: out of disk space (install phase)\n"+
		"    ninja install failed\n"+
		"    /usr/lib/gcc/x86_64-pc-linux-gnu/14/../../../../x86_64-pc-linux-gnu/bin/ld: final link failed: No space "+
		"left on device\n"+
		"    Build log: "+bigLog+"\n"+
		"  net-misc/baz-1.0: checksum mismatch\n"+
		"    !!! Fetched file: baz-1.0.tar.gz VERIFY FAILED!\n"+
		"    !!! Reason: Filesize does not match recorded size\n"+
		"    !!! Couldn't download 'baz-1.0.tar.gz'. Aborting.\n"+
		"  app-misc/qux-2: file collision\n"+
		"    Package 'app-misc/qux-2' NOT merged due to file collisions. If necessary, refer to your elog messages "+
		"for\n"+
		"    Build log: /var/tmp/portage/app-misc/qux-2/temp/build.log\n")

	var message slackMessage

	err := json.Unmarshal([]byte(fix.runFile(t, "slack.json")), &message)
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(message.Blocks[0].Text.Text, "\n")
	want := []string{
		"Failed: dev-libs/foo-1.2: compile error", "Failed: dev-lang/big-3: out of disk space (install phase)",
		"Failed: net-misc/baz-1.0: checksum mismatch",
	}

	if len(lines) != slackLines+len(want) || !slices.Equal(lines[slackLines:], want) {
		t.Errorf("Slack got %q", lines)
	}
}

func TestADownloadThatPassedWhenRetriedIsNoFailure(t *testing.T) {
	t.Parallel()

	fix := newFixture(t, "slack_webhook: "+webhook+"\nnotify: always\n")
	failingFetch(t, fix, 1, 2, " * Fetch failed for 'dev-libs/foo-1.2', Log file:")

	got := fix.run(t, noSync, noSec, colorOff, quietFlag, "--fetch-attempts", "3", "--fetch-delay", "0")
	assertStatus(t, got, 0)

	if summary, sent := fix.runFile(t, summaryTx), fix.runFile(t, "slack.json"); strings.Contains(summary,
		"Failures") || strings.Contains(sent, "Failed: ") {
		t.Errorf("a run that passed tells a failure:\n%s\n%s", summary, sent)
	}
}

// The first attempt failed for a package that the second one downloaded, or built: the summary told that it failed.
func TestAPackageThatPassedWhenRetriedIsNoFailure(t *testing.T) {
	t.Parallel()

	const recovered, broken = "dev-libs/recovered-1", "dev-libs/broken-2"

	download := newFixture(t, "")
	download.behave(t, emergeFn, `[ "$1" = -f ] || exit 0
[ -e "$FAKES/first" ] || printf '%s\n' " * Fetch failed for '`+recovered+`'"
: >"$FAKES/first"
printf '%s\n' " * Fetch failed for '`+broken+`'"
exit 1`)

	build := oomFixture(t, parallelOption, true)
	build.behave(t, emergeFn, `[ "$1" = -v ] || exit 0
case " $* " in
*" `+alone+` "*) ;;
*)
	printf 'nr_free_pages 1\noom_kill 5\n' >"$FAKES/root/proc/vmstat"
	printf '%s\n' " * ERROR: `+recovered+`::gentoo failed (compile phase):" " *   emake failed"
	;;
esac
printf '%s\n' " * ERROR: `+broken+`::gentoo failed (compile phase):" " *   emake failed"
exit 1`)

	for want, fix := range map[string]*fixture{
		broken + ": download failed\n": download, broken + ": compile error\n": build,
	} {
		got := fix.run(t, noSync, noSec, colorOff, quietFlag, "--fetch-attempts", "2")
		assertStatus(t, got, 1)

		summary := fix.runFile(t, summaryTx)
		assertContains(t, summary, "\nFailures (the logs of the commands tell the rest):\n  "+want)
		assertLacks(t, summary, recovered)
	}
}

func TestFailuresTellWhyEmergeStopped(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	log := filepath.Join(dir, "command.log")

	err := os.WriteFile(log, []byte(`Calculating dependencies... done!
!!! Multiple package instances within a single package slot have been pulled
!!! into the dependency graph, resulting in a slot conflict:
emerge: there are no ebuilds to satisfy "dev-libs/gone".
!!! Multiple package instances within a single package slot have been pulled
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{label: "emerge", log: log, seconds: 0, status: 1, remote: false, step: ""})
	if err != nil {
		t.Fatal(err)
	}

	heads := make([]string, 0, len(found))

	for _, item := range found {
		item.classify()
		heads = append(heads, item.head())
	}

	if want := []string{"emerge: slot conflict", "emerge: no ebuild"}; !slices.Equal(heads, want) {
		t.Errorf("heads %q, want %q", heads, want)
	}

	missing, err := readFailures(commandRecord{
		label: "emerge", log: filepath.Join(dir, "missing.log"), seconds: 0, status: 1, remote: false, step: "",
	})
	if missing != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing log tells %v, %v", missing, err)
	}
}

// A build that a signal stops ends without die: glus told no more of it than "build error", as only the list at the end
// of emerge named it. The next build, whose bash ended by itself, does not take the signal of the one before.
func TestABuildThatASignalStopped(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Unpacking source...
sandbox:stop  caught signal 15 in pid 4
Terminated                 gtar -xof "${srcdir}${f}"
`+" \x1b[31;01m*\x1b[0m"+` The ebuild phase 'unpack' has exited unexpectedly. This type of behavior
 * is known to be triggered by things such as failed variable assignments

>>> Failed to emerge dev-libs/foo-1.2, Log file:

>>>  '/var/tmp/portage/dev-libs/foo-1.2/temp/build.log'
 * The ebuild phase 'compile' has exited unexpectedly. This type of
>>> Failed to emerge dev-libs/bar-3

 * Messages for package dev-libs/foo-1.2:
 * The ebuild phase 'unpack' has exited unexpectedly. This type of behavior
 *  (dev-libs/foo-1.2:0/0::gentoo, ebuild scheduled for merge)
 *  (dev-libs/bar-3:0/0::gentoo, ebuild scheduled for merge)
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil {
		t.Fatal(err)
	}

	var told []string

	for _, item := range found {
		item.classify()
		told = append(append(told, item.head()), item.details()...)
	}

	want := []string{
		"dev-libs/foo-1.2: stopped by a signal (unpack phase)",
		"The ebuild phase 'unpack' has exited unexpectedly",
		"dev-libs/bar-3: compile error",
		"The ebuild phase 'compile' has exited unexpectedly",
	}
	if !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}

// The lines of the package merged before gave their errors, and the cause, to one whose patch failed.
func TestAFailureIsNotToldByThePackageBefore(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Emerging (1 of 2) dev-libs/foo-1.2::gentoo
docs/api.rst:12: ERROR: Unexpected indentation.
test_mmap: Cannot allocate memory (expected) ... ok
>>> Completed (1 of 2) dev-libs/foo-1.2::gentoo
>>> Emerging (2 of 2) dev-libs/bar-3::gentoo
 * ERROR: dev-libs/bar-3::gentoo failed (prepare phase):
 *   patch -p1 failed with bar.patch
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("found %+v (%v)", found, err)
	}

	found[0].classify()

	got := append([]string{found[0].head()}, found[0].details()...)
	want := []string{"dev-libs/bar-3: unpack or patch error (prepare phase)", "patch -p1 failed with bar.patch"}

	if !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

// With --jobs, emerge tells at its end the messages of each package that failed, one after another: the signal that
// stopped sig-1 was told as the cause of dies-1, which called die. The log is that of emerge itself.
func TestAMessageAtTheEndIsOnlyOfItsPackage(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Emerging (1 of 2) app-misc/sig-1::toy
>>> Emerging (2 of 2) app-misc/dies-1::toy
>>> Failed to emerge app-misc/sig-1
>>> Failed to emerge app-misc/dies-1

 * Messages for package app-misc/sig-1:

 * The ebuild phase 'compile' has been killed by signal 9.

 * Messages for package app-misc/dies-1:

 * ERROR: app-misc/dies-1::toy failed (compile phase):
 *   no luck
 *
 * Call stack:
 *     ebuild.sh, line 143:  Called src_compile
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil {
		t.Fatal(err)
	}

	told := make([]string, 0, len(found))

	for _, item := range found {
		item.classify()
		told = append(told, item.head())
	}

	want := []string{"app-misc/sig-1: stopped by a signal (compile phase)", "app-misc/dies-1: compile error"}
	if !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}

// emerge goes on after a postinst that ends without die, and names its package in other words: the next one that failed
// without a line that glus knows, as a binary package that is not whole, took that failure.
func TestAPostinstThatEndsWithoutDieIsOfItsPackage(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Emerging (1 of 2) dev-libs/foo-1.2::gentoo
>>> Installing (1 of 2) dev-libs/foo-1.2::gentoo
 * The ebuild phase 'postinst' has been killed by signal 9.
 * FAILED postinst: 1
>>> Failed to execute postinst for dev-libs/foo-1.2, Log file:
>>>  '/var/tmp/portage/dev-libs/foo-1.2/temp/build.log'
>>> Emerging binary (2 of 2) dev-libs/bar-3::gentoo
>>> Failed to emerge dev-libs/bar-3
 *  (dev-libs/foo-1.2:0/0::gentoo, ebuild scheduled for merge) (postinst failed), Log file:
 *   '/var/tmp/portage/dev-libs/foo-1.2/temp/build.log'
 *  (dev-libs/bar-3:0/0::gentoo, binary scheduled for merge)
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil {
		t.Fatal(err)
	}

	var told []string

	for _, item := range found {
		item.classify()
		told = append(append(told, item.head()), item.details()...)
	}

	want := []string{
		"dev-libs/foo-1.2: stopped by a signal (postinst phase)",
		"The ebuild phase 'postinst' has been killed by signal 9",
		"Build log: /var/tmp/portage/dev-libs/foo-1.2/temp/build.log",
		"dev-libs/bar-3: build error",
	}
	if !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}

// Portage tells apart a phase whose shell a signal killed, and with --jobs, emerge hides the builds and tells how they
// ended only among the messages at its end: glus told "build error" of each.
func TestABuildKilledOrHiddenByJobs(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Emerging (1 of 3) dev-libs/foo-1.2::gentoo
 * The ebuild phase 'compile' has been killed by signal 9.
>>> Failed to emerge dev-libs/foo-1.2, Log file:
>>> Emerging (2 of 3) dev-libs/bar-3::gentoo
>>> Emerging (3 of 3) dev-libs/baz-4::gentoo
>>> Failed to emerge dev-libs/bar-3
>>> Failed to emerge dev-libs/baz-4

`+" \x1b[32;01m*\x1b[0m Messages for package \x1b[32mdev-libs/foo-1.2\x1b[39;49;00m:"+`

 * The ebuild phase 'compile' has been killed by signal 9.

 * Messages for package dev-libs/bar-3:

 * The ebuild phase 'install' has been killed by signal 15.

 * Error messages for package dev-libs/baz-4:

 * The ebuild phase 'configure' has exited unexpectedly. This type of
 * behavior is known to be triggered by things such as failed variable
 *  (dev-libs/foo-1.2:0/0::gentoo, ebuild scheduled for merge)
 *  (dev-libs/bar-3:0/0::gentoo, ebuild scheduled for merge)
 *  (dev-libs/baz-4:0/0::gentoo, ebuild scheduled for merge)
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil {
		t.Fatal(err)
	}

	var told []string

	for _, item := range found {
		item.classify()
		told = append(append(told, item.head()), item.details()...)
	}

	want := []string{
		"dev-libs/foo-1.2: stopped by a signal (compile phase)",
		"The ebuild phase 'compile' has been killed by signal 9",
		"dev-libs/bar-3: stopped by a signal (install phase)",
		"The ebuild phase 'install' has been killed by signal 15",
		"dev-libs/baz-4: configure error",
		"The ebuild phase 'configure' has exited unexpectedly",
	}
	if !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}

// A mirror with a bad file, which emerge downloaded again from the next one, gave its checksum to the next package
// whose download failed.
func TestADownloadIsNotToldByThePackageBefore(t *testing.T) {
	t.Parallel()

	const downloads = `!!! Fetched file: foo-1.2.tar.gz VERIFY FAILED!
!!! Reason: Filesize does not match recorded size
!!! Got:      162
!!! Expected: 51234
Refetching... File renamed to '/var/cache/distfiles/foo-1.2.tar.gz._checksum_failure_.x1'

 * foo-1.2.tar.gz BLAKE2B SHA512 size ;-) ... [ ok ]
%s dev-libs/bar-3::gentoo
!!! Couldn't download 'bar-3.tar.gz'. Aborting.
 * Fetch failed for 'dev-libs/bar-3', Log file:
`

	for _, next := range []string{">>> Emerging (2 of 2)", ">>> Fetching (2 of 2)"} {
		log := filepath.Join(t.TempDir(), "command.log")

		err := os.WriteFile(log, fmt.Appendf(nil, downloads, next), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		found, err := readFailures(commandRecord{
			label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
		})
		if err != nil || len(found) != 1 {
			t.Fatalf("found %+v (%v)", found, err)
		}

		found[0].classify()

		got := append([]string{found[0].head()}, found[0].details()...)
		want := []string{"dev-libs/bar-3: download failed", "!!! Couldn't download 'bar-3.tar.gz'. Aborting."}

		if !slices.Equal(got, want) {
			t.Errorf("after %q, told %q, want %q", next, got, want)
		}
	}
}

// With FEATURES=compress-build-logs, the bytes of the compressed log took the place of the lines that emerge showed.
func TestACompressedBuildLogTellsItsErrors(t *testing.T) {
	t.Parallel()

	const broken = "foo.c:12:5: error: expected ';'"

	for lines, whole := range map[int]bool{0: true, 1: false, buildLogTail: true} {
		var packed bytes.Buffer

		writer := gzip.NewWriter(&packed)

		_, err := writer.Write([]byte(strings.Repeat("x\n", lines) + broken + "\n"))
		if err == nil {
			err = writer.Flush()
		}

		if whole {
			err = errors.Join(err, writer.Close())
		}

		log := filepath.Join(t.TempDir(), "dev-libs:foo-1:20261229-083511.log.gz")

		err = errors.Join(err, os.WriteFile(log, packed.Bytes(), 0o600))
		if err != nil {
			t.Fatal(err)
		}

		item := failure{
			pkg: "dev-libs/foo-1", program: "", phase: "compile", cause: "", log: log, lines: nil,
			context: []string{"shown: error: by emerge"},
		}
		item.readBuildLog()

		if got, want := item.details(), []string{broken, "Build log: " + log}; !slices.Equal(got, want) {
			t.Errorf("after %d lines: told %q, want %q", lines, got, want)
		}
	}
}

// A binary package that is not the one that the index of the binary packages tells failed with a "build error", and the
// reason went unsaid.
func TestABinaryPackageThatIsNotTheOneOfTheIndex(t *testing.T) {
	t.Parallel()

	log := filepath.Join(t.TempDir(), "command.log")

	err := os.WriteFile(log, []byte(`>>> Emerging binary (1 of 1) dev-libs/foo-1.2::gentoo

!!! Digest verification failed:
!!! /var/cache/binpkgs/dev-libs/foo/foo-1.2-1.gpkg.tar
!!! Reason: Failed on size verification
!!! Got: 162
!!! Expected: 51234
File renamed to '/var/cache/binpkgs/dev-libs/foo/foo-1.2-1.gpkg.tar._checksum_failure_.x1'
>>> Failed to emerge dev-libs/foo-1.2
 *  (dev-libs/foo-1.2-1:0/0::gentoo, binary scheduled for merge)
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	found, err := readFailures(commandRecord{
		label: emergeProgram, log: log, seconds: 0, status: 1, remote: false, step: "",
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("found %+v (%v)", found, err)
	}

	found[0].classify()

	got := append([]string{found[0].head()}, found[0].details()...)
	want := []string{
		"dev-libs/foo-1.2: checksum mismatch", "!!! Digest verification failed:",
		"!!! Reason: Failed on size verification",
	}

	if !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

func TestFailureCauses(t *testing.T) {
	t.Parallel()

	const compile, memory = "compile", "out of memory"

	for _, test := range []struct {
		phase, line, want string
	}{
		{phase: compile, line: "cc1plus: out of memory allocating 65536 bytes", want: memory},
		{phase: compile, line: "collect2: fatal error: ld terminated with signal 9 [Killed]", want: memory},
		{phase: compile, line: "  process didn't exit successfully: `rustc` (signal: 9, SIGKILL: kill)", want: memory},
		{phase: compile, line: "a.cpp:8:23: warning: catching type 'class std::bad_alloc' by value", want: "compile error"},
		{phase: compile, line: "    8 |         } catch (std::bad_alloc) {", want: "compile error"},
		{phase: "test", line: "ACCESS DENIED:  open_wr:      /root/.cache", want: "sandbox violation"},
		{phase: "test", line: "FAIL: test_foo", want: "test failure"},
		{phase: "prepare", line: "patch failed", want: "unpack or patch error"},
		{phase: "pretend", line: "", want: "requirements of the package"},
		{phase: "", line: "", want: "build error"},
		{phase: "postinst", line: "", want: "postinst error"},
	} {
		item := failure{
			pkg: "a/b-1", program: "", phase: test.phase, cause: "", log: "", lines: nil, context: []string{test.line},
		}
		item.classify()

		if item.cause != test.want {
			t.Errorf("%s with %q: %q, want %q", test.phase, test.line, item.cause, test.want)
		}
	}

	long := failure{
		pkg:     "a/b-1",
		program: "",
		phase:   "compile",
		cause:   "",
		log:     "",
		lines:   []string{strings.Repeat("x", lineWidth+10)},
		context: []string{"make[2]: *** [all] Error 2", "make: *** [all] Error 2"},
	}
	if got := long.details(); len(got) != 2 || len(got[0]) != lineWidth+len("…") ||
		got[1] != "make: *** [all] Error 2" {
		t.Errorf("details %q", got)
	}

	// The module that a script of Perl lacks, as help2man after an update of Perl: only the make after it was told.
	missing := "Can't locate Locale/gettext.pm in @INC (@INC entries checked: /etc/perl) at /usr/bin/help2man line 30."

	got := buildErrors([]string{missing, "make: *** [Makefile:4374: all] Error 2"})
	if !slices.Equal(got, []string{missing}) {
		t.Errorf("errors of a missing module of Perl %q", got)
	}

	// The cut falls within the ‘ that gcc writes, of three bytes.
	quoted := strings.Repeat("x", lineWidth-1) + "‘name’"
	long.lines = []string{quoted}

	if got := long.details(); len(got) != 2 || got[0] != quoted[:lineWidth-1]+"…" || !utf8.ValidString(got[0]) {
		t.Errorf("details %q", got)
	}
}

// TestPlainLineIsWhatTheTerminalShows holds plainLine to what a terminal leaves of a line: what follows its last
// carriage return, where emerge redraws its status line, without colors and up to lineLimit bytes.
func TestPlainLineIsWhatTheTerminalShows(t *testing.T) {
	t.Parallel()

	for line, want := range map[string]string{
		">>> Emerging (1 of 2) dev-libs/foo-1\r\n": ">>> Emerging (1 of 2) dev-libs/foo-1",
		" 10%\r 55%\r100% done\n":                  "100% done",
		"\x1b[32m * \x1b[0mok\r\n":                 " * ok",
		"\r":                                       "",
		strings.Repeat("x", lineLimit+1) + "\n":    strings.Repeat("x", lineLimit),
	} {
		if got := plainLine(line); got != want {
			t.Errorf("plainLine(%.40q) = %.40q; want %.40q", line, got, want)
		}
	}
}

// emerge -K, as on the clients and with binary: only, finds no binary package, or only masked ones, and names binary
// packages in place of ebuilds: the summary told no cause.
func TestFailuresTellWhyABinaryOnlyEmergeStopped(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"\nemerge: there are no binary packages to satisfy \"dev-libs/gone\".\n":                    "no binary package",
		"\n!!! All binary packages that could satisfy \"dev-libs/gone\" have been masked.\n!!! One": "masked packages",
	} {
		log := filepath.Join(t.TempDir(), "log")

		err := os.WriteFile(log, []byte(text), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		found, err := readFailures(
			commandRecord{label: emergeFn, log: log, step: "0", seconds: 1, status: 1, remote: true},
		)
		if err != nil || len(found) != 1 || found[0].cause != want {
			t.Errorf("%q: got %+v (%v), want the cause %q", text, found, err, want)
		}
	}
}
