package etcupdate_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/etcupdate"
)

const context = 3

// render writes lines as diff -u does, without the file names.
func render(lines []etcupdate.Line) string {
	texts := make([]string, 0, len(lines))

	for _, line := range lines {
		switch line.Kind {
		case etcupdate.KindHunk, etcupdate.KindNoNewline:
			texts = append(texts, line.Text+"\n")
		default:
			texts = append(texts, string(line.Kind)+line.Text+"\n")
		}
	}

	return strings.Join(texts, "")
}

func numbered(from, to int) string {
	lines := make([]string, 0, to-from+1)
	for number := from; number <= to; number++ {
		lines = append(lines, fmt.Sprintf("line %d\n", number))
	}

	return strings.Join(lines, "")
}

// twenty is 20 numbered lines.
func twenty() string {
	return numbered(1, 20)
}

// itsUpdate is twenty with three blocks changed: line 2, a line inserted after line 9, line 18 removed.
func itsUpdate() string {
	return "line 1\nline two\n" + numbered(3, 9) + "inserted\n" + numbered(10, 17) + numbered(19, 20)
}

func TestUnifiedMatchesDiff(t *testing.T) {
	t.Parallel()

	// What GNU diff -u writes after its two lines of file names.
	for _, test := range []struct {
		current, update, want string
	}{
		{
			current: twenty(), update: itsUpdate(),
			want: "@@ -1,5 +1,5 @@\n line 1\n-line 2\n+line two\n line 3\n line 4\n line 5\n" +
				"@@ -7,6 +7,7 @@\n line 7\n line 8\n line 9\n+inserted\n line 10\n line 11\n line 12\n" +
				"@@ -15,6 +16,5 @@\n line 15\n line 16\n line 17\n-line 18\n line 19\n line 20\n",
		},
		{
			current: "a\nb", update: "a\nb\nc\n",
			want: "@@ -1,2 +1,3 @@\n a\n-b\n\\ No newline at end of file\n+b\n+c\n",
		},
		{current: "", update: "x\ny\n", want: "@@ -0,0 +1,2 @@\n+x\n+y\n"},
		{current: "keep\ngone\n", update: "keep\n", want: "@@ -1,2 +1 @@\n keep\n-gone\n"},
		{current: "same\n", update: "same\n", want: ""},
	} {
		got := render(etcupdate.Compare([]byte(test.current), []byte(test.update)).Unified(context))
		if got != test.want {
			t.Errorf("Unified() of %q and %q =\n%s\nwant\n%s", test.current, test.update, got, test.want)
		}
	}

	// Blocks at most twice the context apart share a hunk, as in diff -U4.
	for changed, want := range map[int]int{11: 1, 12: 2} {
		update := strings.Replace(
			strings.Replace(twenty(), "line 2\n", "X\n", 1),
			fmt.Sprintf("line %d\n", changed),
			"Y\n",
			1,
		)

		hunks := strings.Count(render(etcupdate.Compare([]byte(twenty()), []byte(update)).Unified(4)), "@@ -")
		if hunks != want {
			t.Errorf("hunks of changes at lines 2 and %d: %d; want %d", changed, hunks, want)
		}
	}
}

func TestHunksTellWhereTheyAre(t *testing.T) {
	t.Parallel()

	hunks := etcupdate.Compare([]byte(twenty()), []byte(itsUpdate())).Hunks(context)
	if len(hunks) != 3 {
		t.Fatalf("%d hunks; want 3", len(hunks))
	}

	got := make([][4]int, 0, len(hunks))
	for _, hunk := range hunks {
		got = append(got, [4]int{hunk.OldFrom, hunk.OldTo, hunk.NewFrom, hunk.NewTo})
	}

	// The lines that the headers of TestUnifiedMatchesDiff tell, from 0.
	want := [][4]int{{0, 5, 0, 5}, {6, 12, 6, 13}, {14, 20, 15, 20}}
	if !slices.Equal(got, want) || hunks[1].Header() != "@@ -7,6 +7,7 @@" {
		t.Fatalf("hunks at %v, the second headed %q; want %v", got, hunks[1].Header(), want)
	}
}

func TestMergeTakesTheChosenBlocks(t *testing.T) {
	t.Parallel()

	diff := etcupdate.Compare([]byte(twenty()), []byte(itsUpdate()))
	if len(diff.Blocks) != 3 {
		t.Fatalf("blocks %v; want 3", diff.Blocks)
	}

	for _, test := range []struct {
		want string
		take []bool
	}{
		{take: []bool{true, true, true}, want: itsUpdate()},
		{take: []bool{false, false, false}, want: twenty()},
		{take: nil, want: twenty()},
		{take: []bool{false, true, false}, want: numbered(1, 9) + "inserted\n" + numbered(10, 20)},
		{take: []bool{true, false, true}, want: "line 1\nline two\n" + numbered(3, 17) + numbered(19, 20)},
	} {
		got := string(diff.Merge(test.take))
		if got != test.want {
			t.Errorf("Merge(%v) =\n%s\nwant\n%s", test.take, got, test.want)
		}
	}
}

// lcs is the length of the longest common subsequence of a and b.
func lcs(before, after []string) int {
	lengths := make([][]int, len(before)+1)
	for index := range lengths {
		lengths[index] = make([]int, len(after)+1)
	}

	for line, text := range slices.Backward(before) {
		for other, otherText := range slices.Backward(after) {
			if text == otherText {
				lengths[line][other] = lengths[line+1][other+1] + 1
			} else {
				lengths[line][other] = max(lengths[line+1][other], lengths[line][other+1])
			}
		}
	}

	return lengths[0][0]
}

// letters are small files of lines from a short alphabet, so that lines repeat and edits are ambiguous.
func letters(seed uint32, count int) []string {
	lines := make([]string, count)
	for index := range lines {
		seed = seed*1664525 + 1013904223
		lines[index] = string(rune('a'+seed>>29)) + "\n"
	}

	return lines
}

func TestCompareChangesAsFewLinesAsPossible(t *testing.T) {
	t.Parallel()

	for seed := range uint32(300) {
		before, after := letters(seed, int(seed%13)), letters(seed*7+1, int(seed%11))
		diff := etcupdate.Compare([]byte(strings.Join(before, "")), []byte(strings.Join(after, "")))

		changed := 0

		take := make([]bool, len(diff.Blocks))
		for index, block := range diff.Blocks {
			changed += block.OldEnd - block.OldStart + block.NewEnd - block.NewStart
			take[index] = true
		}

		if want := len(before) + len(after) - 2*lcs(before, after); changed != want {
			t.Fatalf("seed %d: %d changed lines; want %d", seed, changed, want)
		}

		if string(diff.Merge(take)) != strings.Join(after, "") {
			t.Fatalf("seed %d: taking every block does not give the update", seed)
		}
	}
}

func TestCompareJoinsManyDifferentLines(t *testing.T) {
	t.Parallel()

	current := "head\n" + numbered(1, 1100) + "tail\n"
	update := "head\n" + strings.ReplaceAll(numbered(1, 1100), "line", "row") + "tail\n"

	diff := etcupdate.Compare([]byte(current), []byte(update))
	if len(diff.Blocks) != 1 ||
		diff.Blocks[0] != (etcupdate.Block{OldStart: 1, OldEnd: 1101, NewStart: 1, NewEnd: 1101}) {
		t.Fatalf("blocks %v; want one between head and tail", diff.Blocks)
	}

	if string(diff.Merge([]bool{true})) != update {
		t.Error("the block does not give the update")
	}
}

func TestCompareSeparatesManyBlocks(t *testing.T) {
	t.Parallel()

	const blocks = 1200

	lines := strings.SplitAfter(numbered(1, 2*blocks), "\n")

	updated := slices.Clone(lines)
	for index := range blocks {
		updated[2*index+1] = "changed\n"
	}

	diff := etcupdate.Compare([]byte(strings.Join(lines, "")), []byte(strings.Join(updated, "")))
	if len(diff.Blocks) != blocks {
		t.Fatalf("%d blocks; want %d", len(diff.Blocks), blocks)
	}
}

func TestTrivial(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		current, update string
		want            bool
	}{
		{current: aLine, update: aLine, want: true},
		{current: "# old\na=1\n", update: "# new\n\n  # more\na=1   \n", want: true},
		{current: "a=1\n#b=2\n", update: aLine, want: true},
		{current: "a=1\nb=2\n", update: "a=1\n#b=2\n", want: false},
		{current: aLine, update: "a=2\n", want: false},
		{current: "a = 1\n", update: "a  = 1\n", want: false},
		{current: "  a: 1\n", update: "a: 1\n", want: false},
		{current: "a=1 # one\n", update: "a=1 # uno\n", want: false},
		{current: "a=1\r\n", update: aLine, want: true},
		{current: "\x00#a\n", update: "\x00#b\n", want: false},
	} {
		got := etcupdate.Trivial([]byte(test.current), []byte(test.update))
		if got != test.want {
			t.Errorf("Trivial(%q, %q) = %t; want %t", test.current, test.update, got, test.want)
		}
	}
}

// FuzzCompare checks that the blocks of any two files rebuild either file, and that a unified diff lists every
// changed line once.
func FuzzCompare(f *testing.F) {
	f.Add(twenty(), itsUpdate())
	f.Add("a\nb", "a\nb\nc\n")
	f.Add("", "x\n")
	f.Add("x\r\ny", "\x00")

	f.Fuzz(func(t *testing.T, current, update string) {
		diff := etcupdate.Compare([]byte(current), []byte(update))
		all := make([]bool, len(diff.Blocks))

		changed := 0

		for index, block := range diff.Blocks {
			all[index] = true
			changed += block.OldEnd - block.OldStart + block.NewEnd - block.NewStart
		}

		if string(diff.Merge(all)) != update || string(diff.Merge(nil)) != current {
			t.Fatalf("the blocks of %q and %q do not rebuild them", current, update)
		}

		listed := 0

		for _, line := range diff.Unified(context) {
			if line.Kind == etcupdate.KindRemoved || line.Kind == etcupdate.KindAdded {
				listed++
			}
		}

		if listed != changed {
			t.Fatalf("Unified() lists %d changed lines of %q and %q; want %d", listed, current, update, changed)
		}
	})
}
