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
flow: [four, 'five']
anchored: &name six
alias: *name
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
		{Key: "flow", Value: "", Fields: nil, Line: 20, Kind: yamlconf.List, Items: []yamlconf.Item{
			{Value: "four", Line: 20}, {Value: "five", Line: 20},
		}},
		scalar("anchored", "six", 21), scalar("alias", "six", 22), scalar("crlf", "yes", 23),
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseWithoutKeys(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"", "# Only a comment.\n", "---\n", "~\n"} {
		got, err := yamlconf.Parse("test.yml", text)
		if err != nil || got != nil {
			t.Errorf("Parse(%q) = %v, %v; want no keys", text, got, err)
		}
	}
}

func TestParseRejectsWhatNoSettingHolds(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"a: 1\na: 2\n":            "test.yml:2: invalid settings: a is set twice",
		"s:\n  k: 1\n  k: 2\n":    "test.yml:3: invalid settings: k of s is set twice",
		"s:\n  k:\n    j: 2\n":    "test.yml:3: invalid settings: k of s holds more than one value",
		"s: {k: [1]}\n":           "test.yml:1: invalid settings: k of s holds more than one value",
		"l:\n  - 1\n  - [2]\n":    "test.yml:3: invalid settings: an item of l holds more than one value",
		"? [a]\n: b\n":            "test.yml:1: invalid settings: a key that is not a name",
		"- 1\n":                   "test.yml:1: invalid settings: the settings are keys with their values",
		"a: 1\n---\nb: 2\n":       "invalid settings: a second document",
		"a: b: c\n":               "test.yml:1: invalid settings: mapping values are not allowed",
		"init: auto\n\t- /a\n":    "test.yml:2: invalid settings: found a tab character",
		"a: *undefined\n":         "test.yml:1: invalid settings: unknown anchor",
		"a: 'not closed\nb: c\n":  "test.yml:",
		"l:\n  - 1\n - 2\nk: v\n": "test.yml:",
	} {
		_, err := yamlconf.Parse("test.yml", text)
		if !errors.Is(err, yamlconf.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v; want an error with %q", text, err, want)
		}
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	t.Parallel()

	_, err := yamlconf.Parse("test.yml", "a: 1\na: 2\nl:\n  - [x]\n")
	if err == nil || !strings.Contains(err.Error(), "test.yml:2: ") || !strings.Contains(err.Error(), "test.yml:4: ") {
		t.Fatalf("Parse = %v; want errors on lines 2 and 4", err)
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

func TestListedAndBoolean(t *testing.T) {
	t.Parallel()

	entries, err := yamlconf.Parse("test.yml", "empty:\nlist:\n  - a\none: b\nsection:\n  key: c\n")
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range entries {
		if want := entry.Key == "empty" || entry.Key == "list"; entry.Listed() != want {
			t.Errorf("%s: Listed() = %t; want %t", entry.Key, entry.Listed(), want)
		}
	}

	for value, want := range map[string]bool{"": true, "true": true, "false": true, "yes": false, "True": false} {
		if yamlconf.Boolean(value) != want {
			t.Errorf("Boolean(%q) = %t; want %t", value, !want, want)
		}
	}
}
