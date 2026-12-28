package unitfile

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

// plainWord matches a word that needs no quotes in a command line of systemd, once its "%" are doubled.
var plainWord = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// CommandLine is the command line that gives systemd args as they are.
func CommandLine(args []string) string {
	words := make([]string, 0, len(args))
	for _, word := range args {
		if plainWord.MatchString(word) {
			words = append(words, Specifiers(word))
		} else {
			words = append(words, Quoted(strings.ReplaceAll(word, "$", "$$")))
		}
	}

	return strings.Join(words, " ")
}

// Quoted is text in the double quotes of systemd.
func Quoted(text string) string {
	return `"` + strings.NewReplacer(
		`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`, "%", "%%",
	).Replace(text) + `"`
}

// Specifiers is text without anything that systemd would replace.
func Specifiers(text string) string {
	return strings.ReplaceAll(text, "%", "%%")
}

// Variables is the text of a file with the variables as EnvironmentFile= reads them.
func Variables(variables map[string]string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")

	lines := make([]string, 0, len(variables))
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		lines = append(lines, name+`="`+escape.Replace(variables[name])+"\"\n")
	}

	return strings.Join(lines, "")
}
