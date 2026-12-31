package completioncmd

import (
	"maps"
	"slices"
	"strings"
)

// guide is what the help of a command tells of its command line.
type guide struct {
	// options are its options, each with how the help writes its value, empty when it takes none.
	options map[string]string
	// usages are the words of each usage line that are not options.
	usages [][]word
}

// word is a word of a usage line: the choices that a | separates.
type word struct {
	choices  []string
	optional bool
	repeats  bool
}

func isPlaceholder(text string) bool {
	return text == strings.ToUpper(text)
}

func (g *guide) optionNames() []string {
	return append(slices.Collect(maps.Keys(g.options)), helpOption)
}

// next are the words that some usage line allows after args.
func (g *guide) next(args []string) []string {
	found := make([]string, 0, len(g.usages))
	for _, usage := range g.usages {
		found = append(found, following(usage, args)...)
	}

	slices.Sort(found)

	return slices.Compact(found)
}

func following(usage []word, args []string) []string {
	if len(usage) == 0 {
		return nil
	}

	first, rest := usage[0], usage[1:]

	var found []string
	if first.optional {
		found = following(rest, args)
	}

	if len(args) == 0 {
		return append(found, first.choices...)
	}

	if !slices.ContainsFunc(
		first.choices,
		func(choice string) bool { return choice == args[0] || isPlaceholder(choice) },
	) {
		return found
	}

	if first.repeats {
		found = append(found, following(usage, args[1:])...)
	}

	return append(found, following(rest, args[1:])...)
}

// readGuide reads the help of the command name, nil without one.
func readGuide(name, help string) *guide {
	if help == "" {
		return nil
	}

	read := &guide{options: map[string]string{}, usages: nil}

	for text := range strings.Lines(help) {
		text = strings.TrimSuffix(text, "\n")
		trimmed := strings.TrimSpace(text)

		if synopsis, found := usageLine(text, name); found {
			read.addUsage(strings.Fields(synopsis))
		} else if trimmed != text && strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "- ") {
			// Two spaces come before what the option does.
			signature, _, _ := strings.Cut(trimmed, "  ")
			read.addOptions(strings.Fields(signature))
		}
	}

	return read
}

// usageLine is what a usage line writes after the command name: a line that begins with "usage:", or one aligned
// under it.
func usageLine(text, name string) (string, bool) {
	const label = "usage: "

	trimmed := strings.TrimSpace(text)
	if len(trimmed) >= len(label) && strings.EqualFold(trimmed[:len(label)], label) {
		text = trimmed[len(label):]
	} else if aligned, found := strings.CutPrefix(text, strings.Repeat(" ", len(label))); found {
		text = aligned
	}

	synopsis, found := strings.CutPrefix(text+" ", "glus "+name+" ")

	return synopsis, found
}

// addUsage adds a usage line, whose options may be in no list of the help, as those of glus mcp.
func (g *guide) addUsage(fields []string) {
	var (
		usage   []word
		pending []string
	)

	for _, field := range fields {
		bare := strings.Trim(field, "[].")

		switch {
		case bare == "--":
			g.usages = append(g.usages, usage)

			return
		case strings.HasPrefix(bare, "-"):
			pending = g.addNames(strings.Split(bare, "|"))
			if strings.HasSuffix(field, "]") {
				pending = nil
			}
		case bare == "|" || strings.EqualFold(bare, "options") || bare == "OPTION":
			pending = nil
		case pending != nil:
			g.setValue(pending, bare)
			pending = nil
		default:
			usage = append(usage, word{
				choices: strings.Split(bare, "|"), optional: strings.HasPrefix(field, "["),
				repeats: strings.Contains(field, "..."),
			})
		}
	}

	g.usages = append(g.usages, usage)
}

// addOptions adds the options of a line of the help, such as "-e, -X, --exclude <EXCLUDE>, ${GLUS_EXCLUDE}": a value
// is that of every name before it.
func (g *guide) addOptions(fields []string) {
	var names []string

	for _, field := range fields {
		field = strings.TrimSuffix(field, ",")

		switch {
		case strings.HasPrefix(field, "-"):
			names = append(names, g.addNames([]string{field})...)
		case strings.HasPrefix(field, "$"):
			return
		case strings.HasPrefix(field, "<"):
			trimmed := strings.Trim(field, "<>")
			if strings.Contains(trimmed, "|") || isPlaceholder(trimmed) {
				g.setValue(names, trimmed)
			} else {
				// Keep the leading "<" so expand treats lowercase placeholders like <email> as non-literal.
				g.setValue(names, field)
			}

			names = nil
		case strings.Contains(field, "|"), isPlaceholder(field):
			g.setValue(names, strings.Trim(field, "<>"))
			names = nil
		default:
			return
		}
	}
}

// addNames adds options without a value and returns their names: --[no-]sync stands for two.
func (g *guide) addNames(names []string) []string {
	var added []string

	for _, name := range names {
		if stem, found := strings.CutPrefix(name, "--[no-]"); found {
			added = append(added, "--"+stem, "--no-"+stem)
		} else {
			added = append(added, name)
		}
	}

	for _, name := range added {
		g.options[name] += ""
	}

	return added
}

// setValue tells that the options names take a value. The first line that gives an option one wins, as the text of a
// help may begin a line with an option that it told of above.
func (g *guide) setValue(names []string, value string) {
	for _, name := range names {
		if g.options[name] == "" {
			g.options[name] = value
		}
	}
}
