package ecleancmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/tui"
	"github.com/inode64/glus/portage/eclean"
)

const (
	// confMode is the mode of the directory of the exclusion files, read by everyone as /etc/portage.
	confMode = 0o755
)

// screen is the full-screen list of what the cleaning would remove.
type screen struct {
	*tui.Picker

	root *fsroot.Root
	opts *options
	// files are the files of the choices, in their order.
	files []eclean.File
	// added are the lines that a added to the exclusion file, for the summary.
	added  []string
	total  int64
	byName bool
}

// browse shows the files of found on the full-screen list, and removes those that it did not keep when r closed it.
// Without a terminal to show them on, it removes nothing and lists them, as --pretend does.
func browse(ctx context.Context, opts *options, root *fsroot.Root, found *unneeded, stdout, stderr io.Writer) int {
	if len(found.files) == 0 {
		return clean(ctx, opts, found, stdout, stderr)
	}

	term, err := tui.Console(nil), tui.ErrNoTerminal
	if opts.console != nil {
		term, err = opts.console()
	}

	if err != nil {
		pretend := *opts
		pretend.pretend = true
		status := cli.Write(stderr, command+": -i needs a terminal: nothing is removed\n", cli.ExitOK)

		return max(status, clean(ctx, &pretend, found, stdout, stderr))
	}

	list := newScreen(opts, root, found.files)

	err = tui.Session(ctx, list, term)

	status := cli.Write(stderr, strings.Join(cli.Notes(command, list.added), ""), cli.ExitOK)

	switch {
	case err != nil:
		return max(status, cli.Fail(stderr, command, err, cli.ExitIncomplete))
	case !list.Acted:
		return max(status, cli.Write(stdout, "Nothing removed\n", cli.ExitOK))
	}

	now, changed, err := list.again(ctx)
	if err != nil {
		return max(status, cli.Fail(stderr, command, err, cli.ExitIncomplete))
	}

	return max(status, cli.Write(stdout, changed, cli.ExitOK), clean(ctx, opts, now, stdout, stderr))
}

// again reads the system once more, as a package may have been built or installed while the list showed: it gives the
// files in the removal that nothing needs yet, and a line for each of the others.
func (s *screen) again(ctx context.Context) (*unneeded, string, error) {
	excl, err := eclean.ReadExclusions(s.root, s.opts.exclude, s.opts.what)
	if err != nil {
		return nil, "", err
	}

	now, err := scan(ctx, s.opts, s.root, excl)
	if err != nil {
		return nil, "", err
	}

	still := make(map[string]eclean.File, len(now.files))
	for _, file := range now.files {
		still[file.Path()] = file
	}

	now.files = nil

	var changed []string

	for _, shown := range s.chosen() {
		if file, found := still[shown.Path()]; found {
			now.files = append(now.files, file)
		} else {
			changed = append(changed, cli.Quote(shown.Path())+": left: changed since the list showed it\n")
		}
	}

	return now, strings.Join(changed, ""), nil
}

// newScreen is the list of files, all of them in the removal, the largest first.
func newScreen(opts *options, root *fsroot.Root, files []eclean.File) *screen {
	var total int64

	choices := make([]tui.Choice, 0, len(files))
	for _, file := range files {
		total += file.Size

		name := file.Name
		if file.Directory {
			name += "/"
		}

		name = cli.Quote(name)
		choices = append(choices, tui.Choice{
			Name: name, Row: fmt.Sprintf("%9s  %s", cli.Human(file.Size), name), Locked: "", Why: "", Out: false,
		})
	}

	list := &screen{
		Picker: tui.NewRemoval(choices, "kept for this run"), root: root, opts: opts, files: slices.Clone(files),
		added: nil, total: total, byName: false,
	}
	list.MoreKeys = "a: keep for good  s: sort"
	list.Header = list.header
	list.Keys = list.key

	list.Empty = "nothing to remove: every file is kept"

	list.Confirm = func() string {
		count, freed := list.selection()

		return "Remove " + cli.Plural(count, "file", "files") + ", " + cli.Human(freed) + "?"
	}

	// The first sort follows no file: the cursor starts on the largest.
	list.sort()
	list.SetCursor(0)

	return list
}

func (s *screen) header() string {
	order := "size"
	if s.byName {
		order = "name"
	}

	count, freed := s.selection()

	return fmt.Sprintf("glus eclean %s  %s, %s  %d to remove, %s  sorted by %s  root %s", s.opts.what,
		cli.Plural(len(s.files), "file", "files"), cli.Human(s.total), count, cli.Human(freed),
		order, s.root.Dir())
}

// key sorts the list with s, and keeps the file under the cursor for good with a.
func (s *screen) key(key string) {
	switch key {
	case "s":
		s.byName = !s.byName
		s.sort()
	case "a":
		s.exclude(s.Cursor())
	}
}

// sort orders the files and their choices by size, the largest first, or by name, and keeps the cursor on its file.
func (s *screen) sort() {
	order := make([]int, len(s.files))
	for index := range order {
		order[index] = index
	}

	slices.SortStableFunc(order, func(first, second int) int {
		byName := strings.Compare(s.files[first].Path(), s.files[second].Path())
		if s.byName {
			return byName
		}

		return cmp.Or(cmp.Compare(s.files[second].Size, s.files[first].Size), byName)
	})

	files := make([]eclean.File, 0, len(order))
	choices := make([]tui.Choice, 0, len(order))
	cursor := s.Cursor()

	for position, index := range order {
		files = append(files, s.files[index])
		choices = append(choices, s.Choices[index])

		if index == cursor {
			s.SetCursor(position)
		}
	}

	s.files, s.Choices = files, choices
}

// exclude keeps the file at index for good: it adds a line that keeps it to the exclusion file, which keeps the
// other files of its package too, and takes them out of the removal.
func (s *screen) exclude(index int) {
	if index < 0 || index >= len(s.files) || s.Choices[index].Locked != "" {
		return
	}

	file := s.files[index]

	var line string

	switch {
	case s.opts.what == whatPackages && file.Package == "":
		s.Status = s.Choices[index].Name + ": not a valid binary package, which no line of the exclusion file keeps"

		return
	case s.opts.what == whatPackages:
		line = file.Package
	case file.Directory:
		s.Status = s.Choices[index].Name + ": the exclusion file keeps no checkout of git3-src"

		return
	default:
		// A file name can span lines, but its exclusion must occupy just one.
		line = strings.NewReplacer("\n", `\n`, "\r", `\r`).Replace(regexp.QuoteMeta(file.Name)) + "$"
	}

	name, err := s.addExclusion(line, file)
	if err != nil {
		s.Status = "not kept: " + err.Error()

		return
	}

	// From here on it is only shown.
	line = cli.Quote(line)

	for other := range s.files {
		if other == index || s.opts.what == whatPackages && s.files[other].Package == file.Package {
			s.Choices[other].Locked, s.Choices[other].Why = "excluded", "kept by "+line+" of "+name
		}
	}

	s.added = append(s.added, "added "+line+" to "+name)
	s.Status = "added " + line + " to " + name
}

// addExclusion adds line, which keeps file, to the exclusion file, that of -e or else that of the system, and tells
// its name.
func (s *screen) addExclusion(line string, file eclean.File) (string, error) {
	name, host, err := s.exclusionFile()
	if err != nil {
		return "", err
	}

	content, err := os.ReadFile(host) //nolint:gosec // The exclusion file of the system, or the one of -e.
	if err != nil && (s.opts.exclude != "" || !errors.Is(err, fs.ErrNotExist)) {
		return "", fmt.Errorf("%s: %w", name, err)
	}

	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		content = append(content, '\n')
	}

	content = append(content, line+"\n"...)

	exclusions := eclean.ParseExclusions(string(content))

	switch {
	case s.opts.what == whatPackages && !exclusions.Keeps(line):
		// A line "!category/name" cleans the package all the same, whatever comes after it.
		return "", fmt.Errorf("%s: !%s: %w", name, line, errCleaned)
	case s.opts.what != whatPackages && !exclusions.KeepsFile(file.Name):
		return "", fmt.Errorf("%s: %s: %w", name, cli.Quote(file.Name), errUnnamed)
	}

	return name, atomicfile.Replace(host, content)
}

// exclusionFile is the name of the exclusion file that a adds to, and its path on the running system. The links of
// the directory of the system's file resolve within the tree, which gets the directory when it lacks it. The file of
// -e is written where its links lead, as the cleaning reads it through them: writing in place of a link would cut it.
// An error names the file.
func (s *screen) exclusionFile() (string, string, error) {
	var (
		host string
		err  error
	)

	name := s.opts.exclude
	found := true

	if name != "" {
		host, err = filepath.EvalSymlinks(name)
	} else {
		var resolved string

		name = path.Join(eclean.ConfDir, s.opts.what+".exclude")
		resolved, found, err = eclean.SystemExclusionPath(s.root, s.opts.what)
		host = s.root.Host(resolved)
	}

	if err != nil {
		return name, "", fmt.Errorf("%s: %w", name, err)
	}

	if !found {
		err = os.MkdirAll(path.Dir(host), confMode) //nolint:gosec // Read by everyone, as /etc.
		if err != nil {
			return name, "", fmt.Errorf("%s: %w", name, err)
		}

		return name, host, nil
	}

	// Replacing the target of a link to a device would destroy the device node.
	info, err := os.Lstat(host)
	if err != nil {
		return name, "", fmt.Errorf("%s: %w", name, err)
	}

	if !info.Mode().IsRegular() {
		return name, "", fmt.Errorf("%s: %w", name, errNotRegular)
	}

	return name, host, nil
}

// chosen are the files in the removal, in the order of their paths, as the cleaning tells them.
func (s *screen) chosen() []eclean.File {
	files := s.Pick(s.files)
	slices.SortFunc(files, func(a, b eclean.File) int { return strings.Compare(a.Path(), b.Path()) })

	return files
}

// Only the removal needs path order. Redrawing the list needs just the count and size.
func (s *screen) selection() (int, int64) {
	var (
		count int
		freed int64
	)

	for index, choice := range s.Choices {
		if choice.Chosen() {
			count++
			freed += s.files[index].Size
		}
	}

	return count, freed
}
