package atom

import (
	"fmt"
	"strings"
)

const anyOfToken = "||"

// Node is a parsed dependency or license specification (PMS 8.2): a leaf, such as an atom or a license name, or
// a group of nodes.
type Node struct {
	// Leaf is the text of a leaf node, empty for a group.
	Leaf string
	// Flag is the USE flag of a "flag? ( )" group, with a leading "!" for "!flag? ( )".
	Flag string
	// Children are the members of a group.
	Children []Node
	// AnyOf marks a "|| ( )" group, which one member satisfies; other groups need all their members.
	AnyOf bool
}

// ParseDepString parses a specification into a group that needs all its members.
func ParseDepString(text string) (Node, error) {
	tokens := strings.Fields(text)

	root, rest, err := parseGroup(tokens, false)
	if err != nil {
		return Node{}, err
	}

	if len(rest) > 0 {
		return Node{}, fmt.Errorf("%w: unbalanced \")\" in %q", ErrInvalid, text)
	}

	return root, nil
}

// parseGroup parses members up to the closing parenthesis of a group, or to the end of the tokens at the top.
func parseGroup(tokens []string, nested bool) (Node, []string, error) {
	group := Node{Leaf: "", Flag: "", Children: nil, AnyOf: false}

	for len(tokens) > 0 {
		token := tokens[0]
		tokens = tokens[1:]

		if token == ")" {
			if !nested {
				return Node{}, nil, fmt.Errorf("%w: unexpected \")\"", ErrInvalid)
			}

			return group, tokens, nil
		}

		child, rest, err := parseMember(token, tokens)
		if err != nil {
			return Node{}, nil, err
		}

		group.Children, tokens = append(group.Children, child), rest
	}

	if nested {
		return Node{}, nil, fmt.Errorf("%w: missing \")\"", ErrInvalid)
	}

	return group, nil, nil
}

// parseMember parses the member of a group that token starts, and returns the tokens after it.
func parseMember(token string, tokens []string) (Node, []string, error) {
	switch {
	case token == anyOfToken || strings.HasSuffix(token, "?"):
		child, rest, err := parseOpenGroup(tokens)
		if err != nil {
			return Node{}, nil, err
		}

		child.AnyOf = token == anyOfToken
		if !child.AnyOf {
			child.Flag = strings.TrimSuffix(token, "?")
		}

		return child, rest, nil
	case token == "(":
		return parseGroup(tokens, true)
	default:
		return Node{Leaf: token, Flag: "", Children: nil, AnyOf: false}, tokens, nil
	}
}

func parseOpenGroup(tokens []string) (Node, []string, error) {
	if len(tokens) == 0 || tokens[0] != "(" {
		return Node{}, nil, fmt.Errorf("%w: \"||\" or \"flag?\" without a group", ErrInvalid)
	}

	return parseGroup(tokens[1:], true)
}

// Reduce resolves the USE-conditional groups: a group whose condition holds for enabled becomes a plain group,
// and one whose condition does not hold is dropped, as is a group that this leaves empty, which would else satisfy
// the any-of group around it.
func (n Node) Reduce(enabled func(flag string) bool) Node {
	if n.Leaf != "" {
		return n
	}

	reduced := Node{Leaf: "", Flag: "", Children: nil, AnyOf: n.AnyOf}

	for _, child := range n.Children {
		if child.Flag != "" {
			flag, negated := strings.CutPrefix(child.Flag, "!")
			if enabled(flag) == negated {
				continue
			}
		}

		child = child.Reduce(enabled)
		if child.Leaf == "" && !child.AnyOf && len(child.Children) == 0 {
			continue
		}

		reduced.Children = append(reduced.Children, child)
	}

	return reduced
}

// Leaves are the texts of every leaf below the node, in order.
func (n Node) Leaves() []string {
	if n.Leaf != "" {
		return []string{n.Leaf}
	}

	var leaves []string
	for _, child := range n.Children {
		leaves = append(leaves, child.Leaves()...)
	}

	return leaves
}

// WithoutFlags is text, an atom of a dependency, without its USE flags and its repository.
func WithoutFlags(text string) string {
	text, _, _ = strings.Cut(text, "[")
	text, _, _ = strings.Cut(text, "::")

	return text
}

// BuiltSubSlot reports whether text, an atom of a recorded dependency, names a sub-slot with the "=" operator: the one
// that the package was built against.
func BuiltSubSlot(text string) bool {
	_, slot, found := strings.Cut(WithoutFlags(text), ":")

	return found && strings.Contains(slot, "/") && strings.HasSuffix(slot, "=")
}
