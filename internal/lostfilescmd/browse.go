package lostfilescmd

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/lostfiles"
)

// Fixed parts of the screen: the header and the column names, the status line and the key line.
const (
	headerLines = 2
	footerLines = 2
	modeWidth   = len("drwxr-xr-x")
	ownerWidth  = 17
	sizeWidth   = 7
	ageWidth    = 4
	keyHelp     = "↑↓ PgUp PgDn: move  d: delete  " + otherKeys
	// keyHelpAtOnce warns that d deletes without asking.
	keyHelpAtOnce = "↑↓ PgUp PgDn: move  d: delete at once  " + otherKeys
	otherKeys     = "x X: exclude path, dir  p: packages  n s t o: sort by path, size, date, owner  q: quit"
	packagesHelp  = "↑↓ PgUp PgDn Home End: move  p q Esc: back to the lost paths"
)

// column is what the list is sorted by.
type column int

const (
	byPath column = iota
	bySize
	byDate
	byOwner
)

// words name the column, then its ascending and its descending order.
func (by column) words() [3]string {
	return [...][3]string{
		byPath:  {"path", "A to Z", "Z to A"},
		bySize:  {"size", "smallest first", "largest first"},
		byDate:  {"date", "oldest first", "newest first"},
		byOwner: {"owner", "A to Z", "Z to A"},
	}[by]
}

// actions change the system from the interactive list.
type actions interface {
	// remove deletes a lost path, after checking that it is still lost.
	remove(ctx context.Context, event lostfiles.Event) error
	// exclude adds a pattern to the settings file, and reports false when it is already there.
	exclude(pattern string) (bool, error)
	// packages are the installed packages that record a directory, a link to it or a path below it.
	packages(ctx context.Context, dir string) ([]string, error)
}

// packageList is the list of the packages that use a directory, shown in place of the lost paths.
type packageList struct {
	dir    string
	names  []string
	offset int
}

// item is a lost path of the list, with its owner as names.
type item struct {
	owner string
	event lostfiles.Event
}

// question waits for "y" before it runs an action.
type question struct {
	run  func(ctx context.Context) string
	text string
}

// browser is the interactive list: a cursor over the lost paths, their order, and what has been done to them. Ages
// count from now, the time of the scan.
type browser struct {
	now        time.Time
	actions    actions
	pending    *question
	packages   *packageList
	root       string
	status     string
	items      []item
	cursor     int
	offset     int
	removed    int
	excluded   int
	freed      int64
	sortBy     column
	descending bool
	// confirm asks for a "y" before a deletion.
	confirm bool
}

// Handle acts on a key, calling redraw before a slow action so that the screen says what runs. It reports whether
// the list should close.
func (b *browser) Handle(ctx context.Context, key string, rows int, redraw func()) bool {
	if b.pending != nil {
		pending := b.pending
		b.pending = nil

		if key != "y" && key != "Y" {
			b.status = "cancelled"

			return false
		}

		b.perform(ctx, pending, redraw)

		return false
	}

	if b.packages != nil {
		return b.handlePackages(key, rows)
	}

	switch key {
	case "q", tui.KeyEscape, tui.KeyInterrupt:
		return true
	case "d", tui.KeyDelete:
		b.removeSelected(ctx, redraw)
	case "x":
		b.exclude(ctx, false)
	case "X":
		b.exclude(ctx, true)
	case "p":
		b.showPackages(ctx, redraw)
	case "n":
		b.order(byPath)
	case "s":
		b.order(bySize)
	case "t":
		b.order(byDate)
	case "o":
		b.order(byOwner)
	default:
		b.move(key, rows)
	}

	return false
}

// View draws the screen, rows lines of at most columns characters.
func (b *browser) View(rows, columns int) []string {
	if b.packages != nil {
		return b.packagesView(rows, columns)
	}

	listRows := pageRows(rows)

	switch {
	case b.cursor < b.offset:
		b.offset = b.cursor
	case b.cursor >= b.offset+listRows:
		b.offset = b.cursor - listRows + 1
	}

	b.offset = max(min(b.offset, len(b.items)-listRows), 0)

	var total int64
	for _, entry := range b.items {
		total += bytesOf(entry.event)
	}

	header := fmt.Sprintf("glus lostfiles  %d lost paths  %s", len(b.items), cli.Human(total))
	if b.removed > 0 || b.excluded > 0 {
		header += fmt.Sprintf("  deleted %d (%s)  excluded %d", b.removed, cli.Human(b.freed), b.excluded)
	}

	// The root goes last: a long one is what the width of the terminal cuts, not the counts.
	header += "  root " + b.root

	lines := []string{tui.Reverse + tui.Fit(header, columns) + tui.Plain, tui.Fit(b.columnNames(), columns)}

	for row := range listRows {
		index := b.offset + row

		switch {
		case index >= len(b.items):
			lines = append(lines, "")
		case index == b.cursor:
			text := tui.Fit(b.line(b.items[index]), columns)
			lines = append(lines, tui.Reverse+lineColor(b.items[index].event)+text+
				strings.Repeat(" ", columns-utf8.RuneCountInString(text))+tui.Plain)
		default:
			// The colour goes around the fitted text, so that it neither counts in the width nor gets cut.
			text := tui.Fit(b.line(b.items[index]), columns)
			if color := lineColor(b.items[index].event); color != "" {
				text = color + text + tui.Plain
			}

			lines = append(lines, text)
		}
	}

	if len(b.items) == 0 && b.status == "" {
		b.status = "no lost paths left"
	}

	help := keyHelp
	if !b.confirm {
		help = keyHelpAtOnce
	}

	return append(lines, tui.Fit(b.status, columns), tui.Fit(help, columns))
}

// order sorts the list by a column. The same column again reverses the order; another one starts with the order
// most looked for: the largest and the newest first, paths and owners from A.
func (b *browser) order(chosen column) {
	if chosen == b.sortBy {
		b.descending = !b.descending
	} else {
		b.sortBy, b.descending = chosen, chosen == bySize || chosen == byDate
	}

	b.sort()

	words := chosen.words()
	if b.descending {
		b.status = "sorted by " + words[0] + ", " + words[2]
	} else {
		b.status = "sorted by " + words[0] + ", " + words[1]
	}
}

// sort puts the items in the chosen order, those that tie by path. The cursor stays on its path.
func (b *browser) sort() {
	current := ""
	if selected := b.selected(); selected != nil {
		current = selected.event.Path
	}

	slices.SortFunc(b.items, func(one, other item) int {
		order := compareBy(b.sortBy, one, other)
		if b.descending {
			order = -order
		}

		return cmp.Or(order, comparePaths(one.event.Path, other.event.Path))
	})

	b.cursor = max(slices.IndexFunc(b.items, func(entry item) bool { return entry.event.Path == current }), 0)
}

func (b *browser) move(key string, rows int) {
	b.cursor = moved(key, b.cursor, len(b.items), pageRows(rows))
}

// moved is a position after key, in a list of count lines that shows page of them at once.
func moved(key string, position, count, page int) int {
	switch key {
	case tui.KeyUp, "k":
		position--
	case tui.KeyDown, "j":
		position++
	case tui.KeyPageUp:
		position -= page
	case tui.KeyPageDown:
		position += page
	case tui.KeyHome, "g":
		position = 0
	case tui.KeyEnd, "G":
		position = count - 1
	}

	return max(min(position, count-1), 0)
}

// pageRows is the number of lines of a list on a screen of rows lines.
func pageRows(rows int) int {
	return max(rows-headerLines-footerLines, 1)
}

// showPackages lists the packages that use the selected directory, or the directory that holds the selected path:
// those whose files keep a lost file company tell where it may come from, and none uses a lost directory. Every
// CONTENTS is read, so the screen says so first.
func (b *browser) showPackages(ctx context.Context, redraw func()) {
	current := b.selected()
	if current == nil {
		return
	}

	dir := current.event.Path
	if current.event.Type != lostfiles.TypeDir {
		dir = path.Dir(dir)
	}

	b.status = "working: packages that use " + dirName(dir)

	redraw()

	names, err := b.actions.packages(ctx, dir)

	switch {
	case err != nil:
		b.status = "packages not read: " + err.Error()
	case len(names) == 0:
		b.status = "no package uses " + dirName(dir)
	default:
		b.status = ""
		b.packages = &packageList{dir: dir, names: names, offset: 0}
	}
}

// handlePackages acts on a key while the packages are shown: it scrolls them, or goes back to the lost paths.
func (b *browser) handlePackages(key string, rows int) bool {
	switch key {
	case tui.KeyInterrupt:
		return true
	case "p", "q", tui.KeyEscape:
		b.packages = nil
	default:
		b.packages.offset = moved(key, b.packages.offset, len(b.packages.names), pageRows(rows))
	}

	return false
}

// packagesView draws the packages that use a directory, a page of them from the offset.
func (b *browser) packagesView(rows, columns int) []string {
	list := b.packages
	page := pageRows(rows)
	list.offset = max(min(list.offset, len(list.names)-page), 0)

	header := fmt.Sprintf("glus lostfiles  %d packages use %s", len(list.names), dirName(list.dir))
	if len(list.names) == 1 {
		header = "glus lostfiles  1 package uses " + dirName(list.dir)
	}

	lines := []string{tui.Reverse + tui.Fit(header, columns) + tui.Plain, tui.Fit("package", columns)}

	for row := range page {
		line := ""
		if index := list.offset + row; index < len(list.names) {
			line = tui.Fit(list.names[index], columns)
		}

		lines = append(lines, line)
	}

	shown := fmt.Sprintf("%d-%d of %d", list.offset+1, min(list.offset+page, len(list.names)), len(list.names))

	return append(lines, tui.Fit(shown, columns), tui.Fit(packagesHelp, columns))
}

// dirName writes a directory as the list does, with a trailing "/".
func dirName(dir string) string {
	return cli.Quote(strings.TrimSuffix(dir, "/") + "/")
}

// selected is the item under the cursor, or nil when the list is empty.
func (b *browser) selected() *item {
	if len(b.items) == 0 {
		return nil
	}

	return &b.items[b.cursor]
}

// removeSelected deletes the selected path, after a "y" when the list confirms deletions.
func (b *browser) removeSelected(ctx context.Context, redraw func()) {
	current := b.selected()
	if current == nil {
		return
	}

	event := current.event
	what := describeRemoval(event)

	removal := &question{
		text: "delete " + displayName(event) + " (" + what + ")",
		run: func(ctx context.Context) string {
			err := b.actions.remove(ctx, event)
			if err != nil {
				return "not deleted: " + err.Error()
			}

			b.removed++
			b.freed += bytesOf(event)
			b.drop(event.Path)

			return "deleted " + displayName(event)
		},
	}

	if !b.confirm {
		b.perform(ctx, removal, redraw)

		return
	}

	b.pending = removal
	b.status = tui.Bold + "Delete " + displayName(event) + " (" + what + ")? y/N" + tui.Plain
}

// perform runs the action of a question, after redrawing the screen to tell that it runs.
func (b *browser) perform(ctx context.Context, action *question, redraw func()) {
	b.status = "working: " + action.text

	redraw()

	b.status = action.run(ctx)
}

// exclude adds the selected path, or the directory that holds it, to the settings file. The directory affects
// more than one path, so it asks first.
func (b *browser) exclude(ctx context.Context, directory bool) {
	current := b.selected()
	if current == nil {
		return
	}

	name, isDir := current.event.Path, current.event.Type == lostfiles.TypeDir
	if directory {
		name, isDir = path.Dir(name), true
	}

	pattern := literalPattern(name)
	if isDir {
		pattern = strings.TrimSuffix(pattern, "/") + "/"
	}

	run := func(context.Context) string {
		added, err := b.actions.exclude(pattern)

		switch {
		case err != nil:
			return "not excluded: " + err.Error()
		case added:
			b.excluded++
		}

		b.drop(name)

		return "excluded " + cli.Quote(pattern) + " in " + settingsFile
	}

	if !directory {
		b.status = run(ctx)

		return
	}

	b.pending = &question{text: "exclude " + cli.Quote(pattern), run: run}
	b.status = tui.Bold + "Exclude " + cli.Quote(
		pattern,
	) + " and everything below it in " + settingsFile + "? y/N" + tui.Plain
}

// drop takes name and everything below it off the list.
func (b *browser) drop(name string) {
	b.items = slices.DeleteFunc(b.items, func(entry item) bool {
		return entry.event.Path == name || strings.HasPrefix(entry.event.Path, strings.TrimSuffix(name, "/")+"/")
	})
	b.cursor = max(min(b.cursor, len(b.items)-1), 0)
}

// columnNames heads the columns of line, with an arrow on the one the list is sorted by.
func (b *browser) columnNames() string {
	label := func(by column) string {
		name := by.words()[0]

		switch {
		case by != b.sortBy:
			return name
		case b.descending:
			return name + "↓"
		default:
			return name + "↑"
		}
	}

	return fmt.Sprintf("%-*s %-*s %*s %-*s %*s %s", modeWidth, "mode", ownerWidth, label(byOwner), sizeWidth,
		label(bySize), len(dateForm), label(byDate), ageWidth, "age", label(byPath))
}

// line is one lost path: permissions, owner, size, date, age and the path, as ls -l shows them.
func (b *browser) line(entry item) string {
	event := entry.event
	size := "-"

	if event.Dir != nil || event.Type == lostfiles.TypeFile {
		size = cli.Human(bytesOf(event))
	}

	modified := modifiedOf(event)
	text := fmt.Sprintf(
		"%s %-*s %*s %s %*s %s",
		tui.LsMode(event.Info.Mode()),
		ownerWidth,
		tui.Fit(entry.owner, ownerWidth),
		sizeWidth,
		size,
		modified.Format(dateForm),
		ageWidth,
		age(b.now.Sub(modified)),
		displayName(event),
	)

	if event.Target != "" {
		text += " -> " + cli.Quote(event.Target)
	}

	// The mode of every link reads lrwxrwxrwx: the note tells a broken one where its colour does not show.
	notes := event.Hints
	if event.Type == lostfiles.TypeBroken {
		notes = slices.Concat([]string{event.Type.String()}, notes)
	}

	if len(notes) > 0 {
		text += "  # " + strings.Join(notes, ", ")
	}

	return text
}

// lineColor is the colour of the line of a lost path that needs a look, or "": red for a broken link, and yellow for
// what deleting would not settle or would harm: a pending configuration update, which etc-update merges, a path that
// a process holds open, and one whose owner the tree does not define. Its note after "#" says the same in words.
func lineColor(event lostfiles.Event) string {
	switch {
	case event.Type == lostfiles.TypeBroken:
		return tui.Red
	case slices.ContainsFunc(event.Hints, func(hint string) bool {
		return hint == lostfiles.HintConfigPending || hint == lostfiles.HintInUse || hint == lostfiles.HintUnknownOwner
	}):
		return tui.Yellow
	default:
		return ""
	}
}

// describeRemoval tells what a deletion removes.
func describeRemoval(event lostfiles.Event) string {
	text := event.Type.String()

	switch {
	case event.Dir != nil:
		text += ", " + strconv.Itoa(event.Dir.Entries) + " entries, " + cli.Human(event.Dir.Bytes)
	case event.Type == lostfiles.TypeFile:
		text += ", " + cli.Human(event.Info.Size())
	}

	if len(event.OpenBy) > 0 {
		text += ", held open by " + strconv.Itoa(len(event.OpenBy)) + " processes"
	}

	return text
}

func displayName(event lostfiles.Event) string {
	if event.Type == lostfiles.TypeDir {
		return cli.Quote(event.Path + "/")
	}

	return cli.Quote(event.Path)
}

func bytesOf(event lostfiles.Event) int64 {
	switch {
	case event.Dir != nil:
		return event.Dir.Bytes
	case event.Type == lostfiles.TypeFile:
		return event.Info.Size()
	default:
		return 0
	}
}

// compareBy compares two items by a column, from the smallest, the oldest or A.
func compareBy(by column, one, other item) int {
	switch by {
	case bySize:
		return cmp.Compare(bytesOf(one.event), bytesOf(other.event))
	case byDate:
		return modifiedOf(one.event).Compare(modifiedOf(other.event))
	case byOwner:
		return strings.Compare(one.owner, other.owner)
	case byPath:
	}

	return comparePaths(one.event.Path, other.event.Path)
}

// comparePaths orders paths as a walk of the tree lists them: below a directory, its entries come before the names
// that extend its own ("/a/b" before "/a-b"), as if "/" came before any other byte.
func comparePaths(one, other string) int {
	for index := range min(len(one), len(other)) {
		switch {
		case one[index] == other[index]:
			continue
		case one[index] == '/':
			return -1
		case other[index] == '/':
			return 1
		default:
			return cmp.Compare(one[index], other[index])
		}
	}

	return cmp.Compare(len(one), len(other))
}

// literalPattern is the rule pattern that matches name alone: its wildcard characters are escaped.
func literalPattern(name string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(name)
}
