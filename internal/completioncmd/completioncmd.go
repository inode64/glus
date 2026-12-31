// Package completioncmd completes the command lines of glus in a shell. What it offers comes from the help of each
// command, so that a new command or option needs nothing here.
package completioncmd

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/installed"
)

const command = "glus completion"

// Hidden is the command that the script runs with the words typed so far, the last one being the word to complete.
const Hidden = "__complete"

const usage = `usage: glus completion bash

Prints the script that makes bash complete the commands of glus, their options and the installed packages. make
install installs it where bash-completion finds it; to load it from ~/.bashrc instead:

  source <(glus completion bash)

Exit status: 0 printed, 2 usage errors, 3 the script could not be written.
`

const (
	helpOption = "--help"
	rootOption = "--root"
)

//go:embed glus.bash
var script string

// Run runs glus completion with args.
func Run(_ context.Context, args []string, stdout, stderr io.Writer) int {
	flags := cli.Flags(command)

	words, err := cli.ParseWords(flags, args)
	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	if len(words) != 1 || words[0] != "bash" {
		return cli.Usage(stdout, stderr, command, usage, fmt.Errorf("%w: it takes bash", cli.ErrArgument))
	}

	return cli.Write(stdout, script, cli.ExitOK)
}

// Help is the help of a command, that of glus for an empty name, and empty for a command that does not run here.
type Help func(name string) string

// Complete writes what the last of words can be, one candidate per line. It never fails: what it cannot read only
// takes candidates away.
func Complete(ctx context.Context, help Help, words []string, stdout io.Writer) int {
	if len(words) == 0 {
		return cli.ExitOK
	}

	before, current := words[:len(words)-1], words[len(words)-1]
	found := candidates(ctx, help, before, current)

	found = slices.DeleteFunc(found, func(candidate string) bool { return !strings.HasPrefix(candidate, current) })
	slices.Sort(found)

	if len(found) == 0 {
		return cli.ExitOK
	}

	return cli.Write(stdout, strings.Join(slices.Compact(found), "\n")+"\n", cli.ExitOK)
}

// candidates are what may follow before, whatever current already holds.
func candidates(ctx context.Context, help Help, before []string, current string) []string {
	if len(before) == 0 && strings.HasPrefix(current, "-") {
		return []string{helpOption, "--version"}
	}

	if len(before) == 0 {
		return commandNames(help(""))
	}

	guide := readGuide(before[0], help(before[0]))
	if guide == nil {
		return nil
	}

	line := guide.read(before[1:])
	name, value, assigned := strings.Cut(current, "=")

	switch {
	case line.passed:
		return nil
	case line.pending != "":
		return line.values(ctx, guide.options[line.pending], current)
	case assigned && strings.HasPrefix(name, "-"):
		var found []string
		for _, candidate := range line.values(ctx, guide.options[name], value) {
			found = append(found, name+"="+candidate)
		}

		return found
	case strings.HasPrefix(current, "-"):
		return guide.optionNames()
	}

	next := guide.next(line.args)
	if len(next) == 0 {
		return guide.optionNames()
	}

	var found []string
	for _, choice := range next {
		found = append(found, line.expand(ctx, choice, current)...)
	}

	return found
}

// commandNames are the commands that the help of glus lists, each at the start of its line.
func commandNames(help string) []string {
	var names []string

	_, list, _ := strings.Cut(help, "\nCommands:\n")
	for line := range strings.Lines(list) {
		if fields := strings.Fields(line); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}

	return names
}

// line is what the words typed after a command say.
type line struct {
	// root is the system whose packages the command reads.
	root string
	// pending is the option whose value comes next.
	pending string
	args    []string
	// passed tells that a -- came, after which the words belong to emerge.
	passed bool
}

func (g *guide) read(words []string) line {
	typed := line{root: "/", pending: "", args: nil, passed: false}

	for _, word := range words {
		name, value, assigned := strings.Cut(word, "=")

		switch {
		case typed.pending != "":
			typed.assign(typed.pending, word)
			typed.pending = ""
		case word == "--":
			typed.passed = true

			return typed
		case !strings.HasPrefix(word, "-"):
			typed.args = append(typed.args, word)
		case assigned:
			typed.assign(name, value)
		case g.options[name] != "":
			typed.pending = name
		}
	}

	return typed
}

func (l *line) assign(option, value string) {
	if option == rootOption {
		l.root = value
	}
}

// values are the values of an option whose help writes value: its choices, or packages.
func (l *line) values(ctx context.Context, value, current string) []string {
	if strings.Contains(value, "|") {
		return strings.Split(value, "|")
	}

	return l.expand(ctx, value, current)
}

// expand is what a word of a help stands for: itself, unless it is in capitals.
func (l *line) expand(ctx context.Context, word, current string) []string {
	switch word {
	case "PACKAGE", "PACKAGES", "ATOM", "ATOMS", "EXCLUDE":
		return packageNames(ctx, l.root, current)
	case "@SET":
		return []string{"@profile", "@selected", "@system", "@world"}
	}

	if strings.HasPrefix(word, "<") || isPlaceholder(word) {
		return nil
	}

	return []string{word}
}

// packageNames are the packages installed in the system at dir, on Gentoo as category/name, and as name alone too
// once something other than the category may be meant.
func packageNames(ctx context.Context, dir, current string) []string {
	root, err := fsroot.New(dir)
	if err != nil {
		return nil
	}

	database, err := installed.Open(root)
	if err != nil {
		return nil
	}

	packages, err := database.Source.Packages(ctx)
	if err != nil {
		return nil
	}

	names := make([]string, 0, len(packages))

	for _, pkg := range packages {
		names = append(names, pkg.Name)

		_, name, found := strings.Cut(pkg.Name, "/")
		if found && current != "" {
			names = append(names, name)
		}
	}

	return names
}
