package yamlconf_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/yamlconf"
)

func TestParseReadsScalarsListsAndSections(t *testing.T) {
	t.Parallel()

	got, err := yamlconf.Parse("test.yml", `# A comment.
---
plain: a value  # a comment
single: 'it''s # not a comment'
double: "a \"b\" c\\d\/e"   # a comment
hash: a#b
empty:
null: ~
list:
  - one
  -
  - 'two'
indentless:
- three
none: []
section:
  key: value
  other: "x: y"
nothing: {}
`+"crlf: yes\r\n")
	if err != nil {
		t.Fatal(err)
	}

	scalar := func(key, value string, line int) yamlconf.Entry {
		return yamlconf.Entry{Key: key, Value: value, Items: nil, Fields: nil, Line: line, Kind: yamlconf.Scalar}
	}
	want := []yamlconf.Entry{
		scalar("plain", "a value", 3), scalar("single", "it's # not a comment", 4),
		scalar("double", `a "b" c\d/e`, 5), scalar("hash", "a#b", 6), scalar("empty", "", 7), scalar("null", "", 8),
		{Key: "list", Value: "", Fields: nil, Line: 9, Kind: yamlconf.List, Items: []yamlconf.Item{
			{Value: "one", Line: 10}, {Value: "", Line: 11}, {Value: "two", Line: 12},
		}},
		{
			Key: "indentless", Value: "", Fields: nil, Line: 13, Kind: yamlconf.List,
			Items: []yamlconf.Item{{Value: "three", Line: 14}},
		},
		{Key: "none", Value: "", Items: nil, Fields: nil, Line: 15, Kind: yamlconf.List},
		{Key: "section", Value: "", Items: nil, Line: 16, Kind: yamlconf.Section, Fields: []yamlconf.Entry{
			scalar("key", "value", 17), scalar("other", "x: y", 18),
		}},
		{Key: "nothing", Value: "", Items: nil, Fields: nil, Line: 19, Kind: yamlconf.Section},
		scalar("crlf", "yes", 20),
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseRejectsWhatOtherReadersMayReadOtherwise(t *testing.T) {
	t.Parallel()

	const outsideList = "a list item outside a list"

	for text, want := range map[string]string{
		"a: 1\na: 2\n":           "test.yml:2: invalid settings: a is set twice",
		"s:\n  k: 1\n  k: 2\n":   "test.yml:3: invalid settings: k of s is set twice",
		"a:\t1\n":                "a tab; use spaces",
		"a: [1, 2]\n":            "write what a holds below it",
		"a: {k: v}\n":            "write what a holds below it",
		"- 1\n":                  outsideList,
		"a: 1\n  - 2\n":          outsideList,
		"a: ~\n  - 2\n":          outsideList,
		"s:\n  k: 1\n  - 2\n":    outsideList,
		"l:\n  - 1\n  k: 2\n":    "only list items and the keys of a section may be indented",
		"l:\n  - 1\n    - 2\n":   "the items of l do not line up",
		"s:\n  k: 1\n    j: 2\n": "the keys of s do not line up",
		"s:\n  k:\n    j: 2\n":   "the keys of s do not line up",
		"a\n":                    `"a" is not a "key: value" line`,
		"a:b\n":                  `"a:b" is not a "key: value" line`,
		"'a': b\n":               "is not a \"key: value\" line",
		"a: *ref\n":              `quote "*ref"`,
		"a: b: c\n":              `quote "b: c"`,
		"a: |\n":                 `quote "|"`,
		"a: 'b\n":                "lacks its closing quote",
		"a: \"\\n\"\n":           "use single quotes",
		"a: 'b' c\n":             `" c" follows a quoted value`,
		"a: 'b'# c\n":            `"# c" follows a quoted value`,
		"a: 1\n---\n":            `"---" is not a "key: value" line`,
	} {
		_, err := yamlconf.Parse("test.yml", text)
		if !errors.Is(err, yamlconf.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v; want an error with %q", text, err, want)
		}
	}
}

func TestParseReportsEveryLine(t *testing.T) {
	t.Parallel()

	_, err := yamlconf.Parse("test.yml", "a\nb: 1\nc\n")
	if err == nil || !strings.Contains(err.Error(), "test.yml:1: ") || !strings.Contains(err.Error(), "test.yml:3: ") {
		t.Fatalf("Parse = %v; want errors on lines 1 and 3", err)
	}
}

func TestCutComment(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{"a # b": "a", "a#b": "a#b", "a": "a", " # b": ""} {
		if got := yamlconf.CutComment(text); got != want {
			t.Errorf("CutComment(%q) = %q; want %q", text, got, want)
		}
	}
}
