package config

import (
	"strings"
	"testing"
)

// TestKeywordsAcceptedAsPortage holds keywordsAccepted to the answers of _getMissingKeywords of Portage's
// KeywordsManager: "*" and "~*" accept any stable or testing keyword, "**" accepts any ebuild, one without KEYWORDS
// too, and a "-" keyword is never accepted on its own.
func TestKeywordsAcceptedAsPortage(t *testing.T) {
	t.Parallel()

	// Each line holds the KEYWORDS of an ebuild, the accepted keywords and whether Portage accepts the ebuild.
	table := `amd64  | amd64        | yes
~amd64 | amd64        | no
~amd64 | amd64 ~amd64 | yes
arm64  | amd64        | no
*      | amd64        | yes
~*     | amd64        | no
~*     | amd64 ~amd64 | yes
~arm64 | amd64 ~*     | yes
arm64  | amd64 ~*     | no
arm64  | amd64 *      | yes
~arm64 | amd64 *      | no
-arm64 | amd64 *      | no
       | amd64 *      | no
       | amd64 **     | yes
~arm64 | amd64 **     | yes
-amd64 | amd64        | no
`

	for line := range strings.Lines(table) {
		fields := strings.Split(line, "|")
		if len(fields) != 3 {
			t.Fatalf("malformed line %q", line)
		}

		want := strings.TrimSpace(fields[2]) == "yes"
		if got := keywordsAccepted(strings.Fields(fields[0]), strings.Fields(fields[1])); got != want {
			t.Errorf("KEYWORDS %q with %q accepted: %t; want %t", strings.TrimSpace(fields[0]),
				strings.TrimSpace(fields[1]), got, want)
		}
	}
}
