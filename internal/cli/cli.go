// Package cli holds what every glus command shares: exit statuses and output helpers.
package cli

import (
	"bufio"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// kibibyte is the step between the units of Human.
const kibibyte = 1024

// tenths is the precision of Human, which writes one decimal.
const tenths = 10

// DateForm is how a date reads to the minute, as ls --time-style=long-iso writes it.
const DateForm = "2006-01-02 15:04"

// Exit statuses. 2 matches glus.sh, which reserved it for invocation errors.
const (
	ExitOK = 0
	// ExitFound tells that a report command found something to report.
	ExitFound = 1
	ExitUsage = 2
	// ExitIncomplete tells that a command could not look at everything it was asked to.
	ExitIncomplete = 3
)

// Write writes text and turns a failed write, such as to a closed pipe, into ExitIncomplete.
func Write(out io.Writer, text string, status int) int {
	_, err := io.WriteString(out, text)
	if err != nil {
		return ExitIncomplete
	}

	return status
}

// CheckStatus is the exit status of a report command: ExitIncomplete when it could not look at everything, or else
// ExitFound when it found something to report.
func CheckStatus(incomplete, found bool) int {
	switch {
	case incomplete:
		return ExitIncomplete
	case found:
		return ExitFound
	default:
		return ExitOK
	}
}

// Report writes the report of a command on out and its notes on errOut, and returns status unless a write failed.
func Report(out, errOut io.Writer, report, notes string, status int) int {
	return max(Write(out, report, status), Write(errOut, notes, status))
}

// Buffered runs write with out buffered, and turns a flush that fails, such as to a closed pipe, into ExitIncomplete,
// unless write found the command line wrong.
func Buffered(out io.Writer, write func(*bufio.Writer) int) int {
	buffer := bufio.NewWriter(out)
	status := write(buffer)

	if buffer.Flush() != nil && status != ExitUsage {
		return ExitIncomplete
	}

	return status
}

// WriteJSON writes value as one line of JSON to out with status, or to errOut why command could not encode it. A nil
// slice is an empty list, not null, for the scripts that go over it.
func WriteJSON(out, errOut io.Writer, command string, value any, status int) int {
	content, err := jsonv2.Marshal(value, json.DefaultOptionsV1(), jsonv2.FormatNilSliceAsNull(false))
	if err != nil {
		return Fail(errOut, command, err, ExitIncomplete)
	}

	return Write(out, string(content)+"\n", status)
}

// ErrArgument reports a word left on a command line after the options, where the command takes none.
var ErrArgument = errors.New("unexpected argument")

// Notes are the lines that tell each of problems after the name of command, as standard error tells them.
func Notes(command string, problems []string) []string {
	notes := make([]string, 0, len(problems))
	for _, problem := range problems {
		notes = append(notes, command+": "+problem+"\n")
	}

	return notes
}

// ParseNoArgs parses args with flags, and refuses a word left after the options with ErrArgument.
func ParseNoArgs(flags *flag.FlagSet, args []string) error {
	err := flags.Parse(args)
	if err == nil && flags.NArg() > 0 {
		err = fmt.Errorf("%w %s", ErrArgument, flags.Arg(0))
	}

	return err
}

// Fail writes err to stderr after the name of command, with its other lines indented under the first, and returns
// status. An error may name a file that a user chose: each line is quoted as Quote does.
func Fail(stderr io.Writer, command string, err error, status int) int {
	lines := strings.Split(err.Error(), "\n")
	for index, line := range lines {
		lines[index] = Quote(line)
	}

	return Write(stderr, command+": "+strings.Join(lines, "\n  ")+"\n", status)
}

// ParseWords parses args with flags, where words may come between the options, and returns the words: those among
// the options, then every word after the first "--".
func ParseWords(flags *flag.FlagSet, args []string) ([]string, error) {
	before, after := args, []string(nil)

	for position, arg := range args {
		if arg == "--" {
			before, after = args[:position], args[position+1:]

			break
		}
	}

	var words []string

	for {
		err := flags.Parse(before)
		if err != nil {
			return nil, err //nolint:wrapcheck // The flag package words its errors for the command line.
		}

		if flags.NArg() == 0 {
			return append(words, after...), nil
		}

		words = append(words, flags.Arg(0))
		before = flags.Args()[1:]
	}
}

// Flags is a flag set for the command, which returns its errors and writes nothing: the command answers them, with
// Usage.
func Flags(command string) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}

	return flags
}

// BoolFlag has each of names, an option and its short form, set value.
func BoolFlag(flags *flag.FlagSet, value *bool, names ...string) {
	for _, name := range names {
		flags.BoolVar(value, name, false, "")
	}
}

// Usage answers a command line that the command could not parse: with its usage on stdout for --help, else with
// the error and the usage on stderr.
func Usage(stdout, stderr io.Writer, command, usage string, err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return Write(stdout, usage, ExitOK)
	}

	return Write(stderr, command+": "+err.Error()+"\n\n"+usage, ExitUsage)
}

// ShellWord is word as a POSIX shell reads it back: as it is when it holds nothing that the shell interprets, else
// in single quotes.
func ShellWord(word string) string {
	safe := word != "" && !strings.ContainsFunc(word, func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') &&
			!strings.ContainsRune("_./=:@%+,-", char)
	})
	if safe {
		return word
	}

	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// Plural is count with the word of one, or of many.
func Plural(count int, one, many string) string {
	if count == 1 {
		return "1 " + one
	}

	return strconv.Itoa(count) + " " + many
}

// Quote returns name unchanged when a terminal shows it as is, and otherwise in the $'…' form of bash, which
// spells control characters and bytes that are not UTF-8 as escapes.
func Quote(name string) string {
	if utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl) {
		return name
	}

	quoted := []byte("$'")

	for position := 0; position < len(name); {
		char, size := utf8.DecodeRuneInString(name[position:])

		switch {
		case char == utf8.RuneError && size <= 1:
			quoted = append(quoted, `\x`...)
			quoted = append(quoted, hexByte(name[position])...)
		case char == '\'' || char == '\\':
			quoted = append(quoted, '\\', name[position])
		case unicode.IsControl(char):
			for _, value := range []byte(name[position : position+size]) {
				quoted = append(quoted, `\x`...)
				quoted = append(quoted, hexByte(value)...)
			}
		default:
			quoted = append(quoted, name[position:position+size]...)
		}

		position += size
	}

	return string(append(quoted, '\''))
}

func hexByte(value byte) string {
	text := strconv.FormatUint(uint64(value), 16)
	if len(text) == 1 {
		return "0" + text
	}

	return text
}

// Human is a size in bytes as people read it: bytes below a kibibyte, else in the largest binary unit, K, M, G, T,
// P or E, with a decimal.
func Human(bytes int64) string {
	if bytes < kibibyte {
		return strconv.FormatInt(bytes, 10)
	}

	value := float64(bytes)
	unit := 0

	// The value as written, with one decimal: 1023.96K is written 1.0M, not 1024.0K.
	for math.Round(value*tenths)/tenths >= kibibyte && unit < len("KMGTPE") {
		value /= kibibyte
		unit++
	}

	return strconv.FormatFloat(value, 'f', 1, 64) + string("KMGTPE"[unit-1])
}
