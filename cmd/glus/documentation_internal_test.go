package main

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	markdownLink    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	markdownHeading = regexp.MustCompile(`(?m)^#+ +(.+)$`)
	notInAnchor     = regexp.MustCompile(`[^\p{L}\p{N} _-]`)
)

// repository is the top of the checkout.
func repository() fs.FS {
	return os.DirFS(filepath.Join("..", ".."))
}

// documents are the texts of the user documentation without their blocks of code, by their path in the repository.
func documents(t *testing.T) map[string]string {
	t.Helper()

	names, err := fs.Glob(repository(), "docs/*.md")
	if err != nil {
		t.Fatal(err)
	}

	texts := map[string]string{}

	for _, name := range append(names, "README.md") {
		content, err := fs.ReadFile(repository(), name)
		if err != nil {
			t.Fatal(err)
		}

		texts[name] = prose(string(content))
	}

	return texts
}

// prose is text without its blocks of code, where a # begins a comment and not a heading.
func prose(text string) string {
	var kept []string

	for index, part := range strings.Split(text, "\n```") {
		if index%2 == 0 {
			kept = append(kept, part)
		}
	}

	return strings.Join(kept, "\n")
}

// anchored tells whether a heading of text has the anchor, which GitHub makes of its words.
func anchored(text, anchor string) bool {
	return slices.ContainsFunc(markdownHeading.FindAllStringSubmatch(text, -1), func(match []string) bool {
		words := notInAnchor.ReplaceAllString(strings.ToLower(match[1]), "")

		return strings.ReplaceAll(words, " ", "-") == anchor
	})
}

// TestDocumentationLinksResolve checks the links between the documents: markdownlint only follows those within one.
func TestDocumentationLinksResolve(t *testing.T) {
	t.Parallel()

	texts := documents(t)

	for name, text := range texts {
		for _, match := range markdownLink.FindAllStringSubmatch(text, -1) {
			file, anchor, _ := strings.Cut(match[1], "#")
			if file == "" || strings.Contains(file, "://") {
				continue
			}

			target := path.Join(path.Dir(name), file)

			_, err := fs.Stat(repository(), target)
			if err != nil {
				t.Errorf("%s links to %s: %v", name, match[1], err)
			} else if anchor != "" && !anchored(texts[target], anchor) {
				t.Errorf("%s links to %s, and no heading of %s has that anchor", name, match[1], target)
			}
		}
	}
}

func TestDocumentationNamesEveryCommand(t *testing.T) {
	t.Parallel()

	all := strings.Join(slices.Collect(maps.Values(documents(t))), "\n")

	for name := range commands() {
		if !strings.Contains(all, "glus "+name) {
			t.Errorf("neither README.md nor docs tell of glus %s", name)
		}
	}
}
