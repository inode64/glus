package etcupdate

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"znkr.io/diff"
)

// Kinds of the lines of a unified diff.
const (
	KindContext   = ' '
	KindRemoved   = '-'
	KindAdded     = '+'
	KindHunk      = '@'
	KindNoNewline = '\\'
)

// Block is a run of lines that an update changes: Old[OldStart:OldEnd] become New[NewStart:NewEnd].
type Block struct {
	OldStart, OldEnd, NewStart, NewEnd int
}

// Diff holds the lines of the current file and of the update, each with its "\n", and the blocks where they differ.
type Diff struct {
	Old, New []string
	Blocks   []Block
}

// Line is a line of a unified diff.
type Line struct {
	Text string
	// Block is the index of the block of a removed or added line, and -1 for the others.
	Block int
	Kind  byte
}

// Compare finds where update differs from current, line by line, with few changed lines: as few as possible unless
// the files are very large. A last line without "\n" differs from the same line with one, as diff tells.
func Compare(current, update []byte) Diff {
	compared := Diff{Old: splitLines(current), New: splitLines(update), Blocks: nil}

	for _, hunk := range diff.Hunks(compared.Old, compared.New, diff.Context(0)) {
		compared.Blocks = append(compared.Blocks,
			Block{OldStart: hunk.PosX, OldEnd: hunk.EndX, NewStart: hunk.PosY, NewEnd: hunk.EndY})
	}

	return compared
}

// Merge is the current file with the blocks that take marks replaced by the lines of the update.
func (d Diff) Merge(take []bool) []byte {
	merged := make([]string, 0, len(d.Old))
	kept := 0

	for index, block := range d.Blocks {
		merged = append(merged, d.Old[kept:block.OldStart]...)

		if index < len(take) && take[index] {
			merged = append(merged, d.New[block.NewStart:block.NewEnd]...)
		} else {
			merged = append(merged, d.Old[block.OldStart:block.OldEnd]...)
		}

		kept = block.OldEnd
	}

	return []byte(strings.Join(append(merged, d.Old[kept:]...), ""))
}

// Hunk is a run of blocks with the lines of context around them: Old[OldFrom:OldTo] and New[NewFrom:NewTo].
type Hunk struct {
	// Lines are those of the hunk as diff -u shows them after its header.
	Lines                          []Line
	OldFrom, OldTo, NewFrom, NewTo int
}

// Header is the line that begins the hunk in diff -u.
func (h Hunk) Header() string {
	return "@@ -" + span(h.OldFrom, h.OldTo) + " +" + span(h.NewFrom, h.NewTo) + " @@"
}

// Unified is the diff as diff -u shows it: the hunks, each after its header.
func (d Diff) Unified(context int) []Line {
	var lines []Line

	for _, hunk := range d.Hunks(context) {
		lines = append(lines, Line{Text: hunk.Header(), Block: -1, Kind: KindHunk})
		lines = append(lines, hunk.Lines...)
	}

	return lines
}

// Hunks are the hunks of the diff as diff -u groups the blocks: with context lines around each one, and those
// closer than twice that in one hunk.
func (d Diff) Hunks(context int) []Hunk {
	var hunks []Hunk

	for first := 0; first < len(d.Blocks); {
		last := first
		for last+1 < len(d.Blocks) && d.Blocks[last+1].OldStart-d.Blocks[last].OldEnd <= 2*context {
			last++
		}

		hunks = append(hunks, d.hunk(first, last, context))
		first = last + 1
	}

	return hunks
}

// hunk is the hunk of the blocks first to last.
func (d Diff) hunk(first, last, context int) Hunk {
	start, end := d.Blocks[first], d.Blocks[last]
	oldFrom, oldTo := max(start.OldStart-context, 0), min(end.OldEnd+context, len(d.Old))
	hunk := Hunk{
		Lines: nil, OldFrom: oldFrom, OldTo: oldTo,
		NewFrom: start.NewStart - (start.OldStart - oldFrom), NewTo: end.NewEnd + (oldTo - end.OldEnd),
	}
	context = oldFrom

	for index := first; index <= last; index++ {
		block := d.Blocks[index]
		hunk.Lines = appendLines(hunk.Lines, d.Old[context:block.OldStart], KindContext, -1)
		hunk.Lines = appendLines(hunk.Lines, d.Old[block.OldStart:block.OldEnd], KindRemoved, index)
		hunk.Lines = appendLines(hunk.Lines, d.New[block.NewStart:block.NewEnd], KindAdded, index)
		context = block.OldEnd
	}

	hunk.Lines = appendLines(hunk.Lines, d.Old[context:hunk.OldTo], KindContext, -1)

	return hunk
}

// span is a range of lines as a hunk header gives it: the first line and the count, which goes when it is one; an
// empty range starts at the line before it.
func span(first, end int) string {
	switch end - first {
	case 0:
		return strconv.Itoa(first) + ",0"
	case 1:
		return strconv.Itoa(first + 1)
	default:
		return strconv.Itoa(first+1) + "," + strconv.Itoa(end-first)
	}
}

func appendLines(lines []Line, texts []string, kind byte, block int) []Line {
	for _, text := range texts {
		trimmed, ended := strings.CutSuffix(text, "\n")
		lines = append(lines, Line{Text: trimmed, Block: block, Kind: kind})

		if !ended {
			lines = append(lines, Line{Text: `\ No newline at end of file`, Block: block, Kind: KindNoNewline})
		}
	}

	return lines
}

// Trivial reports whether update differs from current only in comments, blank lines and blanks at the end of lines:
// without them, both files have the same lines. A comment is a line whose first character after blanks is "#".
func Trivial(current, update []byte) bool {
	return bytes.Equal(current, update) || trivialText(current, update)
}

// Automatic replacement requires text even when the two files are identical.
func trivialText(current, update []byte) bool {
	if Binary(current) || Binary(update) {
		return false
	}

	for len(current) > 0 || len(update) > 0 {
		left, rest := nextMeaningful(current)
		right, remaining := nextMeaningful(update)

		if !bytes.Equal(left, right) {
			return false
		}

		current, update = rest, remaining
	}

	return true
}

// nextMeaningful skips comments and blank lines. Indentation can be significant.
func nextMeaningful(content []byte) ([]byte, []byte) {
	for len(content) > 0 {
		line, rest, _ := bytes.Cut(content, []byte("\n"))
		line = bytes.TrimRight(line, " \t\r")

		trimmed := bytes.TrimLeft(line, " \t")
		if len(trimmed) > 0 && trimmed[0] != '#' {
			return line, rest
		}

		content = rest
	}

	return nil, nil
}

// Binary reports whether content is not text: it holds a NUL byte, as diff and git tell.
func Binary(content []byte) bool {
	return bytes.IndexByte(content, 0) >= 0
}

func splitLines(content []byte) []string {
	return slices.Collect(strings.Lines(string(content)))
}
