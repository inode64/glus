package systemd2croncmd

import (
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/internal/unitfile"
)

// commands joins those of the service: each one runs when the one before it ends well.
func (r *reading) commands() {
	var lines []string

	for _, key := range []string{"ExecStartPre", "ExecStart", "ExecStartPost"} {
		for _, value := range r.service["Service."+key] {
			commands, err := unitfile.Commands(value)
			r.fail(key, value, err)

			for _, words := range commands {
				if len(words) > 0 {
					lines = append(lines, r.shellLine(key, words))
				}
			}
		}
	}

	if len(r.service["Service.ExecStart"]) == 0 {
		r.refuse(r.name + " runs nothing")
	}

	r.command = strings.Join(lines, " && ")

	switch {
	case len(lines) != 1 || strings.HasPrefix(r.command, "{ "):
		r.shell, r.script = "", ""
	case r.shell == crontab.PlainShell && r.unwrapped:
		r.command = r.script
	}

	if strings.Contains(r.command, "\n") {
		r.refuse(r.name + " runs a command of several lines")
	}
}

// shellLine is the command of words, as systemd runs them, for a shell.
func (r *reading) shellLine(key string, words []string) string {
	program := strings.TrimLeft(words[0], "-:+!@|")
	prefixes := strings.TrimSuffix(words[0], program)
	literal := strings.Contains(prefixes, ":")

	if strings.ContainsAny(prefixes, "@|") || r.user != crontab.Administrator && strings.ContainsAny(prefixes, "+!") {
		r.refuse(key + "=" + prefixes + " runs its program in a way that cron cannot")
	}

	line := make([]string, 0, len(words))
	texts := append([]string{program}, words[1:]...)

	for index, text := range texts {
		texts[index] = r.specifiers(key, text)

		// The shell splits a variable at its blanks alone, and looks for the files that it names.
		if !literal && wholeVariable.MatchString(texts[index]) &&
			strings.ContainsAny(r.known(texts[index][1:]), "\"'\\*?[") {
			r.fail(key, texts[index], errVariables)
		}

		line = append(line, shellWord(texts[index], literal))
	}

	text := strings.Join(line, " ")

	if len(texts) == 3 && texts[1] == "-c" {
		r.shell, r.script = texts[0], r.scriptOf(texts[2])
		r.unwrapped = !literal && !replaces(texts[2])
	}

	if strings.Contains(prefixes, "-") {
		return "{ " + text + " || :; }"
	}

	return text
}

// scriptOf is the script that systemd gives to a shell, when it knows its variables.
func (r *reading) scriptOf(text string) string {
	match := variable.FindStringSubmatch(text)
	if len(match) == 0 || match[0] != text || match[1] == "" {
		return strings.ReplaceAll(text, "$$", "$")
	}

	return r.known(match[1])
}

// known is the value of a variable of the service, from its files too, or empty.
func (r *reading) known(name string) string {
	value := r.variables[name]

	for _, file := range r.service["Service.EnvironmentFile"] {
		content := unitfile.Text(r.root, strings.TrimPrefix(file, "-"))

		for line := range strings.Lines(content) {
			text, found := strings.CutPrefix(strings.TrimSpace(line), name+"=")
			if !found {
				continue
			}

			if inside, quoted := strings.CutPrefix(text, `"`); quoted {
				text = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, "$", "\\`", "`").
					Replace(strings.TrimSuffix(inside, `"`))
			}

			value = text
		}
	}

	return value
}

// replaces tells whether systemd replaces variables in the word.
func replaces(text string) bool {
	return wholeVariable.MatchString(text) ||
		slices.ContainsFunc(variable.FindAllString(text, -1), func(found string) bool {
			return found != "$$"
		})
}

// shellWord is a word of a command of systemd for a shell, which replaces the variables that systemd would. A literal
// word has none.
func shellWord(text string, literal bool) string {
	switch {
	case literal:
		return cli.ShellWord(text)
	case wholeVariable.MatchString(text):
		return text
	case !replaces(text):
		return cli.ShellWord(strings.ReplaceAll(text, "$$", "$"))
	}

	quoted := quotable.ReplaceAllStringFunc(text, func(found string) string {
		switch {
		case found == "$$":
			return `\$`
		case strings.HasPrefix(found, "${"):
			return found
		default:
			return `\` + found
		}
	})

	return `"` + quoted + `"`
}

// specifiers replaces those of text that glus knows, and refuses the timer for any other one.
func (r *reading) specifiers(key, text string) string {
	read := ""

	for rest := text; ; {
		before, after, found := strings.Cut(rest, "%")
		read += before

		if !found {
			return read
		}

		if after == "" {
			r.fail(key, text, errSpecifier)

			return ""
		}

		value, known := r.specifier(after[0])
		if !known {
			r.fail(key, text, errSpecifier)

			return ""
		}

		read += value
		rest = after[1:]
	}
}

// specifier is what systemd replaces a letter after a "%" with.
func (r *reading) specifier(letter byte) (string, bool) {
	base := strings.TrimSuffix(r.name, path.Ext(r.name))
	prefix, instance, _ := strings.Cut(base, "@")

	switch letter {
	case '%':
		return "%", true
	case 'n':
		return r.name, true
	case 'N':
		return base, true
	case 'p':
		return prefix, true
	case 'i':
		return instance, true
	// Those of the user that runs systemd, whatever User= says.
	case 'u':
		return crontab.Administrator, true
	case 'h':
		return "/root", true
	case 't':
		return "/run", true
	case 'S':
		return "/var/lib", true
	case 'C':
		return "/var/cache", true
	case 'L':
		return "/var/log", true
	case 'E':
		return "/etc", true
	default:
		return "", false
	}
}
