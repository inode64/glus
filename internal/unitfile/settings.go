package unitfile

import (
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/lostfiles"
)

// Settings are the values that a unit gives to its settings, each called by its section, as "Service.User".
type Settings map[string][]string

var (
	errQuote  = errors.New("has a quote without its end")
	errEscape = errors.New("has an escape that glus does not know")
)

// ReadSettings reads the settings of the unit and of its drop-ins. An empty value drops the earlier ones.
func ReadSettings(root *fsroot.Root, item Unit) Settings {
	settings := Settings{}
	settings.read(Text(root, item.File))

	for _, file := range dropIns(root, item.Name) {
		settings.read(Text(root, file))
	}

	return settings
}

// Last is the value of a setting that takes only one, or empty.
func (s Settings) Last(key string) string {
	if values := s[key]; len(values) > 0 {
		return values[len(values)-1]
	}

	return ""
}

// read adds the settings of content.
func (s Settings) read(content string) {
	section, joined := "", ""

	for line := range strings.Lines(content) {
		line = strings.TrimSpace(line)
		if line == "" && joined == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		if begun, continues := strings.CutSuffix(line, `\`); continues {
			joined += begun + " "

			continue
		}

		line, joined = joined+line, ""

		if name, found := strings.CutPrefix(line, "["); found {
			section = strings.TrimSuffix(name, "]")

			continue
		}

		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}

		key, value = section+"."+strings.TrimSpace(key), strings.TrimSpace(value)
		if value == "" {
			delete(s, key)
		} else {
			s[key] = append(s[key], value)
		}
	}
}

// dropIns are the drop-ins of the unit called name, in the order that systemd reads them. The one of the first
// directory hides those of the others with its name.
func dropIns(root *fsroot.Root, name string) []string {
	files := map[string]string{}
	template, _ := TemplateOf(name)

	for _, dir := range lostfiles.UnitDirs() {
		for _, unit := range []string{name, template} {
			if unit == "" {
				continue
			}

			for file := range root.Files(path.Join(dir, unit+".d")) {
				if _, hidden := files[file]; !hidden && path.Ext(file) == ".conf" {
					files[file] = path.Join(dir, unit+".d", file)
				}
			}
		}
	}

	found := make([]string, 0, len(files))
	for _, file := range slices.Sorted(maps.Keys(files)) {
		found = append(found, files[file])
	}

	return found
}

// Commands separates a command line of systemd into its commands, which a ";" separates, and each one into its words,
// without their quotes. The "%" and the "$" stay as they are.
func Commands(text string) ([][]string, error) {
	var commands [][]string

	words := make([]string, 0, strings.Count(text, " ")+1)

	for {
		text = strings.TrimLeft(text, " \t")
		if text == "" {
			return append(commands, words), nil
		}

		// A ";" is a word like any other one when a backslash precedes it.
		first, rest, _ := strings.Cut(text, " ")

		switch first {
		case ";":
			commands, words, text = append(commands, words), nil, rest

			continue
		case `\;`:
			words, text = append(words, ";"), rest

			continue
		}

		word, rest, err := word(text)
		if err != nil {
			return nil, err
		}

		words, text = append(words, word), rest
	}
}

// word reads the first word of text, and returns it without its quotes, and what follows it.
func word(text string) (string, string, error) {
	var (
		read  []byte
		quote byte
	)

	for index := 0; index < len(text); index++ {
		switch char := text[index]; {
		case char == '\\':
			value, length, err := escaped(text[index+1:])
			if err != nil {
				return "", "", err
			}

			read = append(read, value)
			index += length
		case quote != 0 && char == quote:
			quote = 0
		case quote == 0 && (char == '"' || char == '\''):
			quote = char
		case quote == 0 && (char == ' ' || char == '\t'):
			return string(read), text[index:], nil
		default:
			read = append(read, char)
		}
	}

	if quote != 0 {
		return "", "", errQuote
	}

	return string(read), "", nil
}

// escaped is the character that text, which follows a backslash, stands for, and how much of text it takes.
func escaped(text string) (byte, int, error) {
	const (
		plain = `\"'sntr`
		means = "\\\"' \n\t\r"
		// The digits of \x2d.
		digits, hexadecimal, bits = 2, 16, 8
	)

	if text == "" {
		return 0, 0, errEscape
	}

	if index := strings.IndexByte(plain, text[0]); index >= 0 {
		return means[index], 1, nil
	}

	if text[0] != 'x' || len(text) <= digits {
		return 0, 0, errEscape
	}

	value, err := strconv.ParseUint(text[1:1+digits], hexadecimal, bits)
	if err != nil {
		return 0, 0, errEscape
	}

	return byte(value), 1 + digits, nil
}
