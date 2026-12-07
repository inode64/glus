package cli_test

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/cli"
)

func TestWriteJSONWritesOneLineWithTheStatus(t *testing.T) {
	t.Parallel()

	var out, errOut bytes.Buffer

	status := cli.WriteJSON(&out, &errOut, "glus test", map[string]int{"found": 1}, cli.ExitFound)

	if status != cli.ExitFound || out.String() != "{\"found\":1}\n" || errOut.Len() != 0 {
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
