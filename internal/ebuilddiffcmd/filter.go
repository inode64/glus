package ebuilddiffcmd

import (
	"cmp"
	"regexp"
	"strings"
)

// condition is a test before an assignment or a message on its line, such as [[ ${PV} != 9999 ]] &&, which does
// nothing else. The ebuild of qemu gives its KEYWORDS so.
const condition = `^[ \t]*(?:\[\[ (?:[^\]]|\][^\]])* \]\][ \t]*(?:&&|\|\|)[ \t]*)?`

var (
	// unneeded are the lines whose changes need no rebuild: the messages of the ebuild, and the assignments of the
	// dependencies and of the metadata, which Portage reads from its cache and applies without one. The
	// implementations that an ebuild supports, such as PYTHON_COMPAT, are USE flags of its metadata: a change of
	// those built is a change of USE, which emerge --changed-use rebuilds.
	unneeded = regexp.MustCompile(condition + `(?:(?:elog|einfo|ewarn)(?:[ \t]|$)|ruby_add_[a-z]*depend(?:[ \t]|$)|` +
		`(?:[A-Z0-9_]*DEPEND|[A-Z0-9_]*_COMPAT|[A-Z0-9_]*_REQ_USE|USE_RUBY|KEYWORDS|DESCRIPTION|HOMEPAGE|LICENSE|IUSE|` +
		`REQUIRED_USE|RESTRICT|PROPERTIES|SRC_URI)\+?=)`)
	// keywords is a KEYWORDS assignment, on one line or more, with = or += and double or single quotes.
	keywords = regexp.MustCompile(`(?m)` + condition + `KEYWORDS(\+?)=(?:"([^"]*)"|'([^']*)')`)
)

// line is a line of an ebuild, without its trailing blanks, and its number in the file.
type line struct {
	text   string
	number int
}

// meaningful are the lines of an ebuild whose changes may need a rebuild: not blank lines, comments, messages, or
// the assignments of dependencies and metadata. A value that goes on over several lines is left out up to the line
// that closes its quote or array, as a dependency dropped without a new revision changes only the lines inside it.
func meaningful(content string) []line {
	var kept []line

	number, open := 0, ""

	for text := range strings.Lines(content) {
		number++
		text = strings.TrimRight(text, " \t\r\n")

		switch trimmed := strings.TrimLeft(text, " \t"); {
		case open != "":
			open = unclosed(text, open)
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case unneeded.MatchString(text):
			open = unclosed(text, "")
		default:
			kept = append(kept, line{text: text, number: number})
		}
	}

	return kept
}

// unclosed is what closes the quotes, arrays and commands, $(…), that are open at the end of text, the innermost the
// last. Text begins inside those of open. As in the shell, an unquoted # preceded by whitespace starts a comment, a
// backslash escapes the next character, single quotes outside a double-quoted value hold a double quote that opens
// nothing, as in elog 'Set FOO="bar"', and a command inside a value has quotes of its own, as
// $(python_gen_cond_dep "cat/pkg") in a list of dependencies.
func unclosed(text, open string) string {
	for index := 0; index < len(text); index++ {
		char, closing := text[index:index+1], open[max(len(open)-1, 0):]

		switch {
		case startsComment(text, closing, index):
			return open
		case char == closing:
			open = open[:len(open)-1]
		case closing == "'":
		case char == `\`:
			index++
		case strings.HasPrefix(text[index:], "$("):
			index++
			open += ")"
		case opensParen(text, open, closing, index):
			open += ")"
		case char == `"`, char == "'" && closing != `"`:
			open += char
		}
	}

	return open
}

func startsComment(text, closing string, index int) bool {
	return (closing == "" || closing == ")") && text[index] == '#' &&
		(index == 0 || text[index-1] == ' ' || text[index-1] == '\t')
}

func opensParen(text, open, closing string, index int) bool {
	if text[index] != '(' {
		return false
	}

	return closing == ")" || (open == "" && index > 0 && text[index-1] == '=')
}

// keyword is the keyword of arch that an ebuild gives in KEYWORDS, such as "~amd64", "amd64" or "-amd64", or empty
// when it gives none.
func keyword(content, arch string) string {
	if arch == "" {
		return ""
	}

	found := ""

	for _, match := range keywords.FindAllStringSubmatch(content, -1) {
		if match[1] == "" {
			found = ""
		}

		for word := range strings.FieldsSeq(cmp.Or(match[2], match[3])) {
			if strings.TrimLeft(word, "~-") == arch && len(word)-len(arch) <= 1 {
				found = word
			}
		}
	}

	return found
}
