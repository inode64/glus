// Package yamlconf reads the settings files of glus, which are YAML documents. A document maps keys to a scalar,
// to a list of scalars or to a section, which maps keys to scalars. No setting holds anything deeper, so anything
// deeper is an error rather than a value that a setting ignores, and so is a key set twice.
package yamlconf

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// ErrInvalid reports settings that are not YAML, or that hold more than the settings take.
var ErrInvalid = errors.New("invalid settings")

// Kind is what a key holds.
type Kind int

const (
	// Scalar is one value: empty for a key without one, or with a null.
	Scalar Kind = iota
	// List is a list of scalars.
	List
	// Section maps keys to scalars.
	Section
)

// Entry is a key with what it holds.
type Entry struct {
	Key string
	// Value is the value of a Scalar.
	Value string
	// Items are the values of a List.
	Items []Item
	// Fields are the keys of a Section, in the order of the document.
	Fields []Entry
	Line   int
	Kind   Kind
}

// Listed tells whether e holds a list, or nothing yet: a key left empty takes no item.
func (e Entry) Listed() bool {
	return e.Kind == List || e.Kind == Scalar && e.Value == ""
}

// Boolean tells whether value is "true", "false" or empty: the only words that every YAML reader takes for a boolean,
// so that no reader takes another value for one.
func Boolean(value string) bool {
	return value == "" || value == "true" || value == "false"
}

// Item is a value of a list, with its line.
type Item struct {
	Value string
	Line  int
}

// Parse reads text, which errors name as name, into its keys in the order of the document. A text without a
// document, such as one of comments only, holds no keys. Past the YAML syntax, it reports every problem.
func Parse(name, text string) ([]Entry, error) {
	var documents []yaml.Node

	err := yaml.Load([]byte(text), &documents, yaml.WithAllDocuments())
	if err != nil {
		var problem *yaml.LoadError
		if errors.As(err, &problem) && problem.Mark.Line > 0 {
			return nil, fmt.Errorf("%s:%d: %w: %s", name, problem.Mark.Line, ErrInvalid, problem.Message)
		}

		return nil, fmt.Errorf("%s: %w: %w", name, ErrInvalid, err)
	}

	switch {
	case len(documents) == 0 || len(documents[0].Content) == 0:
		return nil, nil
	case len(documents) > 1:
		return nil, fmt.Errorf("%s:%d: %w: a second document; the settings are one", name, documents[1].Line,
			ErrInvalid)
	}

	root := resolve(documents[0].Content[0])

	switch {
	case root.Kind == yaml.ScalarNode && scalar(root) == "":
		return nil, nil
	case root.Kind != yaml.MappingNode:
		return nil, fmt.Errorf("%s:%d: %w: the settings are keys with their values", name, root.Line, ErrInvalid)
	}

	parsing := reader{name: name, problems: nil}
	entries := parsing.keys(root, "")

	if len(parsing.problems) > 0 {
		return nil, errors.Join(parsing.problems...)
	}

	return entries, nil
}

// pair is the number of nodes that a key of a mapping takes: the key, then its value.
const pair = 2

type reader struct {
	name     string
	problems []error
}

func (r *reader) problem(line int, message string) {
	r.problems = append(r.problems, fmt.Errorf("%s:%d: %w: %s", r.name, line, ErrInvalid, message))
}

// keys reads the keys of mapping in the order of the document. Those of the section of key hold scalars only.
func (r *reader) keys(mapping *yaml.Node, key string) []Entry {
	var entries []Entry

	for nodes := range slices.Chunk(mapping.Content, pair) {
		name, value := nodes[0], resolve(nodes[1])

		described := name.Value
		if key != "" {
			described += " of " + key
		}

		switch {
		case name.Kind != yaml.ScalarNode:
			r.problem(name.Line, "a key that is not a name")

			continue
		case slices.ContainsFunc(entries, func(entry Entry) bool { return entry.Key == name.Value }):
			r.problem(name.Line, described+" is set twice")

			continue
		}

		entry := Entry{Key: name.Value, Value: "", Items: nil, Fields: nil, Line: name.Line, Kind: Scalar}

		switch {
		case value.Kind == yaml.ScalarNode:
			entry.Value = scalar(value)
		case key != "":
			r.problem(value.Line, described+" holds more than one value")

			continue
		case value.Kind == yaml.SequenceNode:
			entry.Kind, entry.Items = List, r.items(value, name.Value)
		default:
			entry.Kind, entry.Fields = Section, r.keys(value, name.Value)
		}

		entries = append(entries, entry)
	}

	return entries
}

// items reads the items of the list of key, which are scalars.
func (r *reader) items(list *yaml.Node, key string) []Item {
	var items []Item

	for _, node := range list.Content {
		value := resolve(node)
		if value.Kind != yaml.ScalarNode {
			r.problem(node.Line, "an item of "+key+" holds more than one value")

			continue
		}

		items = append(items, Item{Value: scalar(value), Line: node.Line})
	}

	return items
}

// resolve follows an alias to the node that its anchor names.
func resolve(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return node.Alias
	}

	return node
}

// scalar is the text of a scalar: empty for a null, which YAML writes as nothing, "~" or "null".
func scalar(node *yaml.Node) string {
	if node.ShortTag() == "!!null" {
		return ""
	}

	return node.Value
}

// CutComment cuts a comment off a plain value: in YAML a "#" starts one only after a space.
func CutComment(text string) string {
	value, _, _ := strings.Cut(text, " #")

	return value
}
