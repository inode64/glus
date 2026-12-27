package cli_test

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"math"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fakeprogram"
)

func TestWriteJSONWritesOneLineWithTheStatus(t *testing.T) {
	t.Parallel()

	var out, errOut bytes.Buffer

	// A list that nothing filled is an empty list, for a script to go over, and the rest is as encoding/json has it.
	report := struct {
		Found   *int           `json:"found"`
		Sizes   map[string]int `json:"sizes"`
		Text    string         `json:"text"`
		Entries []string       `json:"entries"`
	}{Found: nil, Sizes: map[string]int{"two": 2, "one": 1}, Text: "<a>", Entries: nil}

	status := cli.WriteJSON(&out, &errOut, "glus test", report, cli.ExitFound)

	const want = `{"found":null,"sizes":{"one":1,"two":2},"text":"\u003ca\u003e","entries":[]}` + "\n"

	if status != cli.ExitFound || out.String() != want || errOut.Len() != 0 {
		t.Fatalf("status %d, stdout %q, stderr %q", status, out.String(), errOut.String())
	}
}

func TestWriteJSONTellsWhatItCannotEncode(t *testing.T) {
	t.Parallel()

	var out, errOut bytes.Buffer

	status := cli.WriteJSON(&out, &errOut, "glus test", func() {}, cli.ExitOK)

	if status != cli.ExitIncomplete || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "glus test: json: ") {
		t.Fatalf("status %d, stdout %q, stderr %q", status, out.String(), errOut.String())
	}
}

var errClosed = errors.New("broken pipe")

// closedPipe fails every write, as stdout does once the reader has gone.
type closedPipe struct{}

func (closedPipe) Write([]byte) (int, error) {
	return 0, errClosed
}

func TestBufferedTellsAnOutputThatFailed(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	write := func(status int) func(*bufio.Writer) int {
		return func(buffer *bufio.Writer) int {
			_, err := buffer.WriteString("answer\n")
			if err != nil {
				t.Error(err)
			}

			return status
		}
	}

	if status := cli.Buffered(&out, write(cli.ExitFound)); status != cli.ExitFound || out.String() != "answer\n" {
		t.Fatalf("status %d, stdout %q", status, out.String())
	}

	if status := cli.Buffered(closedPipe{}, write(cli.ExitOK)); status != cli.ExitIncomplete {
		t.Fatalf("a failed flush: status %d, want %d", status, cli.ExitIncomplete)
	}

	if status := cli.Buffered(closedPipe{}, write(cli.ExitUsage)); status != cli.ExitUsage {
		t.Fatalf("a wrong command line: status %d, want %d", status, cli.ExitUsage)
	}
}

func TestShellWordQuotesWhatTheShellInterprets(t *testing.T) {
	t.Parallel()

	for word, want := range map[string]string{
		"=app-misc/foo-1.2": "=app-misc/foo-1.2", "--with-bdeps=n": "--with-bdeps=n", "": "''",
		"two words": "'two words'", "don't": `'don'\''t'`, "$PATH": "'$PATH'", "*": "'*'",
	} {
		if got := cli.ShellWord(word); got != want {
			t.Errorf("%q: %q; want %q", word, got, want)
		}
	}
}

func TestQuoteEscapesWhatATerminalObeys(t *testing.T) {
	t.Parallel()

	// U+009B starts a control sequence by itself, as ESC [ does.
	for name, want := range map[string]string{
		"plain name": "plain name", "año": "año", "a\nb'": `$'a\x0ab\''`, "a\x7f": `$'a\x7f'`, "a\xff": `$'a\xff'`,
		"a\u009b2Jé": `$'a\xc2\x9b2Jé'`,
	} {
		if got := cli.Quote(name); got != want {
			t.Errorf("Quote(%q) = %s; want %s", name, got, want)
		}
	}
}

func TestCheckStatusPutsWhatWasNotCheckedFirst(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		incomplete, found bool
		want              int
	}{
		{incomplete: false, found: false, want: cli.ExitOK},
		{incomplete: false, found: true, want: cli.ExitFound},
		{incomplete: true, found: true, want: cli.ExitIncomplete},
	} {
		if got := cli.CheckStatus(test.incomplete, test.found); got != test.want {
			t.Errorf("CheckStatus(%t, %t) = %d; want %d", test.incomplete, test.found, got, test.want)
		}
	}
}

func TestReportWritesBothStreams(t *testing.T) {
	t.Parallel()

	var out, notes bytes.Buffer

	if status := cli.Report(&out, &notes, "report\n", "note\n", cli.ExitFound); status != cli.ExitFound ||
		out.String() != "report\n" || notes.String() != "note\n" {
		t.Errorf("Report() = %d, %q, %q", status, out.String(), notes.String())
	}

	if status := cli.Report(&out, closedPipe{}, "", "note\n", cli.ExitOK); status != cli.ExitIncomplete {
		t.Errorf("Report() with notes that cannot be written = %d", status)
	}
}

func TestParseWordsTakesWordsBetweenOptionsAndAfterTheEnd(t *testing.T) {
	t.Parallel()

	flags := cli.Flags("glus test")
	verbose := flags.Bool("v", false, "")

	words, err := cli.ParseWords(flags, []string{"a", "-v", "b", "--", "-c", "d"})
	if err != nil || !*verbose || strings.Join(words, " ") != "a b -c d" {
		t.Fatalf("ParseWords = %q, %v, -v %t; want a b -c d, -v set", words, err, *verbose)
	}

	_, err = cli.ParseWords(cli.Flags("glus test"), []string{"a", "-x"})
	if err == nil {
		t.Fatal("ParseWords took an unknown option")
	}
}

func TestHumanWritesTheUnitOfTheRoundedSize(t *testing.T) {
	t.Parallel()

	for size, want := range map[int64]string{
		0: "0", 1023: "1023", 1024: "1.0K", 1<<20 - 53: "1023.9K", 1<<20 - 1: "1.0M", 1<<30 - 1: "1.0G",
		5 << 20: "5.0M", math.MaxInt64: "8.0E",
	} {
		if got := cli.Human(size); got != want {
			t.Errorf("Human(%d) = %q; want %q", size, got, want)
		}
	}
}

func TestFailIndentsTheOtherLinesOfAnError(t *testing.T) {
	t.Parallel()

	var errOut bytes.Buffer

	status := cli.Fail(&errOut, "glus test", errors.Join(errClosed, errClosed), cli.ExitIncomplete)

	if status != cli.ExitIncomplete || errOut.String() != "glus test: broken pipe\n  broken pipe\n" {
		t.Fatalf("Fail = %d, %q", status, errOut.String())
	}
}

func TestFailQuotesTheLinesThatCommandATerminal(t *testing.T) {
	t.Parallel()

	var errOut bytes.Buffer

	err := errors.Join(errClosed, &fs.PathError{Op: "open", Path: "/tmp/a\x1b[2J", Err: errClosed})
	cli.Fail(&errOut, "glus test", err, cli.ExitIncomplete)

	if want := "glus test: broken pipe\n  $'open /tmp/a\\x1b[2J: broken pipe'\n"; errOut.String() != want {
		t.Fatalf("Fail = %q; want %q", errOut.String(), want)
	}
}

func TestEmergeAsksNothingWithoutATerminal(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		want    string
		pretend bool
	}{
		// Before the options, so that emerge itself refuses an --ask among them.
		{want: "--ask=n -v --oneshot -- app-misc/foo:0", pretend: false},
		// --pretend takes --ask out by itself.
		{want: "-v --oneshot --pretend -- app-misc/foo:0", pretend: true},
	} {
		var out, errOut bytes.Buffer

		emerge := &cli.Emerge{
			Stdout: &out, Stderr: &errOut, Command: "glus test", Env: nil, Pretend: test.pretend,
			Program: fakeprogram.Write(t, t.TempDir(), "emerge", "echo \"$@\""),
		}

		status := emerge.Run(t.Context(), nil, []string{"-v"}, []string{"--oneshot"}, []string{"app-misc/foo:0"})
		if status != cli.ExitOK || out.String() != "emerge "+test.want+"\n"+test.want+"\n" || errOut.Len() != 0 {
			t.Errorf("pretend %t: status %d, stdout %q, stderr %q", test.pretend, status, out.String(), errOut.String())
		}
	}
}

func TestElsewhereIsTheRootOfAnotherSystem(t *testing.T) {
	t.Parallel()

	// The tests run in the directory of the package, which is not /.
	for root, want := range map[string]string{
		"": "", "/": "", "//": "", "/.": "", "/mnt/..": "", "/mnt/gentoo": "/mnt/gentoo", "/mnt/gentoo/": "/mnt/gentoo/",
		".": ".", "./": "./", "x/..": "x/..",
	} {
		if got := cli.Elsewhere(root); got != want {
			t.Errorf("Elsewhere(%q) = %q, want %q", root, got, want)
		}
	}
}
