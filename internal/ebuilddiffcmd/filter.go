package ebuilddiffcmd

import (
	"regexp"
	"strings"
)

var (
	// unneeded are the lines whose changes need no rebuild: the messages of the ebuild, and the assignments of the
	// dependencies and of the metadata, which Portage reads from its cache and applies without one. The
	// implementations that an ebuild supports, such as PYTHON_COMPAT, are USE flags of its metadata: a change of
	// those built is a change of USE, which emerge --changed-use rebuilds.
	unneeded = regexp.MustCompile(`^[ \t]*(?:(?:elog|einfo|ewarn)(?:[ \t]|$)|ruby_add_[a-z]*depend(?:[ \t]|$)|` +
		`(?:[A-Z0-9_]*DEPEND|[A-Z0-9_]*_COMPAT|[A-Z0-9_]*_REQ_USE|USE_RUBY|KEYWORDS|DESCRIPTION|HOMEPAGE|LICENSE|IUSE|` +
		`REQUIRED_USE|RESTRICT|PROPERTIES|SRC_URI)\+?=)`)
	// keywords is a KEYWORDS assignment, on one line or more.
	keywords = regexp.MustCompile(`(?m)^[ \t]*KEYWORDS="([^"]*)"`)
)

// line is a line of an ebuild, without its trailing blanks, and its number in the file.
type line struct {
	text   string
	number int
}

// meaningful are the lines of an ebuild whose changes may need a rebuild: not blank lines, comments, messages, or
// the assignments of dependencies and metadata. A value that goes on over several lines is left out up to the line
// that closes its quote, as a dependency dropped without a new revision changes only the lines inside it.
func meaningful(content string) []line {
	var kept []line

	number, open := 0, false

	for text := range strings.Lines(content) {
		number++
		text = strings.TrimRight(text, " \t\r\n")

		switch trimmed := strings.TrimLeft(text, " \t"); {
		case open:
			open = unclosed(text, true)
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case unneeded.MatchString(text):
			open = unclosed(text, false)
		default:
			kept = append(kept, line{text: text, number: number})
		}
	}

	return kept
}

// unclosed tells whether a double-quoted value that goes on over the next lines is open at the end of text, which
// begins inside one when open is set. As in the shell, a backslash escapes the next character, and single quotes
// outside a double-quoted value hold a double quote that opens nothing, as in elog 'Set FOO="bar"'.
func unclosed(text string, open bool) bool {
	single := false

	for index := 0; index < len(text); index++ {
		switch char := text[index]; {
		case single:
			single = char != '\''
		case char == '\\':
			index++
		case char == '"':
			open = !open
		case char == '\'' && !open:
			single = true
		}
	}

	return open
}

// keyword is the keyword of arch that an ebuild gives in KEYWORDS, such as "~amd64", "amd64" or "-amd64", or empty
// when it gives none.
func keyword(content, arch string) string {
	if arch == "" {
		return ""
	}

	for _, match := range keywords.FindAllStringSubmatch(content, -1) {
		for word := range strings.FieldsSeq(match[1]) {
			if strings.TrimLeft(word, "~-") == arch && len(word)-len(arch) <= 1 {
				return word
			}
		}
	}

	return ""
}
