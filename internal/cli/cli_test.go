package cli_test

import (
	"bytes"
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
