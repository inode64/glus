package etcupdate

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// maxEdits bounds the work of Compare: past it, everything between the first and the last common lines is one
// block, taken or kept whole. The memory of a diff grows with the square of its edits.
const maxEdits = 1000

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

// Compare finds where update differs from current, line by line, with as few changed lines as possible. A last line
// without "\n" differs from the same line with one, as diff tells.
func Compare(current, update []byte) Diff {
	diff := Diff{Old: splitLines(current), New: splitLines(update), Blocks: nil}

	start := 0
	for start < len(diff.Old) && start < len(diff.New) && diff.Old[start] == diff.New[start] {
		start++
	}

	oldEnd, newEnd := len(diff.Old), len(diff.New)
	for oldEnd > start && newEnd > start && diff.Old[oldEnd-1] == diff.New[newEnd-1] {
		oldEnd, newEnd = oldEnd-1, newEnd-1
	}

	// Without a shortest diff within maxEdits, no line between start and the ends is matched.
	matches, _ := shortestMatches(diff.Old[start:oldEnd], diff.New[start:newEnd])
	oldAt, newAt := start, start

	for _, match := range matches {
		oldLine, newLine := match[0]+start, match[1]+start
		if oldLine > oldAt || newLine > newAt {
			diff.Blocks = append(diff.Blocks, Block{OldStart: oldAt, OldEnd: oldLine, NewStart: newAt, NewEnd: newLine})
		}

		oldAt, newAt = oldLine+1, newLine+1
	}

	if oldEnd > oldAt || newEnd > newAt {
		diff.Blocks = append(diff.Blocks, Block{OldStart: oldAt, OldEnd: oldEnd, NewStart: newAt, NewEnd: newEnd})
	}

	return diff
}

// shortestMatches are the pairs of equal lines of before and after that a shortest edit script keeps, in order, by
// Myers' algorithm. It reports false when the script needs more than maxEdits edits.
func shortestMatches(before, after []string) ([][2]int, bool) {
	limit := min(len(before)+len(after), maxEdits)
	// furthest[offset+k] is the furthest line of before reached on the diagonal k, the line of before minus that of
	// after; a round reads the diagonals from -edits-1 to edits+1.
	offset := limit + 1
	furthest := make([]int, 2*offset+1)

	var trace [][]int

	for edits := 0; edits <= limit; edits++ {
		trace = append(trace, slices.Clone(furthest[offset-edits-1:offset+edits+2]))

		for diagonal := -edits; diagonal <= edits; diagonal += 2 {
			reached := func(diagonal int) int { return furthest[offset+diagonal] }
			line := slide(before, after, startOf(reached, diagonal, edits), diagonal)
			furthest[offset+diagonal] = line

			if line >= len(before) && line-diagonal >= len(after) {
				return backtrack(trace, len(before), len(after)), true
			}
		}
	}

	return nil, false
}

// startOf is the line of before where the round edits starts on diagonal: one edit away from the furthest of its
// neighbours, a removal from the diagonal below or an addition from the one above.
func startOf(reached func(int) int, diagonal, edits int) int {
	if diagonal == -edits || (diagonal != edits && reached(diagonal-1) < reached(diagonal+1)) {
		return reached(diagonal + 1)
	}

	return reached(diagonal-1) + 1
}

// slide follows diagonal from line while the lines are equal.
func slide(before, after []string, line, diagonal int) int {
	for line < len(before) && line-diagonal < len(after) && before[line] == after[line-diagonal] {
		line++
	}

	return line
}

// backtrack walks the rounds of shortestMatches back from the ends of both files, collecting the equal lines.
func backtrack(trace [][]int, line, other int) [][2]int {
	var matches [][2]int

	for edits, round := range slices.Backward(trace) {
		// A round starts at the diagonal -edits-1.
		reached := func(diagonal int) int { return round[diagonal+edits+1] }
		diagonal := line - other

		previous := diagonal - 1
		if diagonal == -edits || (diagonal != edits && reached(diagonal-1) < reached(diagonal+1)) {
			previous = diagonal + 1
		}

		previousLine := reached(previous)
		previousOther := previousLine - previous

		for line > previousLine && other > previousOther {
			line, other = line-1, other-1
			matches = append(matches, [2]int{line, other})
		}

		line, other = previousLine, previousOther
	}

	slices.Reverse(matches)

	return matches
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
	if bytes.Equal(current, update) {
		return true
	}

	if Binary(current) || Binary(update) {
		return false
	}

	return slices.Equal(meaningful(current), meaningful(update))
}

// meaningful are the lines of content that are not comments or blank, without their trailing blanks.
func meaningful(content []byte) []string {
	var lines []string

	for line := range strings.Lines(string(content)) {
		line = strings.TrimRight(line, " \t\r\n")

		trimmed := strings.TrimLeft(line, " \t")
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			lines = append(lines, line)
		}
	}

	return lines
}

// Binary reports whether content is not text: it holds a NUL byte, as diff and git tell.
func Binary(content []byte) bool {
	return bytes.IndexByte(content, 0) >= 0
}

func splitLines(content []byte) []string {
	return slices.Collect(strings.Lines(string(content)))
}
