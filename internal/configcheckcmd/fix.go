package configcheckcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/distro"
	"github.com/inode64/glus/etcupdate"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/updatecmd"
	"github.com/inode64/glus/portage/config"
)

const (
	// contextLines are the lines of context around each change of a diff, as diff -u shows them.
	contextLines = 3
	// portageDir holds the files that a fix rewrites; backupPrefix names the copy beside it of those it changes,
	// out of the directories that Portage reads.
	portageDir   = "/etc/portage"
	backupPrefix = portageDir + ".before-config-fix-"
	backupMode   = 0o700
	// accessWrite is W_OK of access(2).
	accessWrite = 2
)

var (
	// errFixUninstalled refuses --uninstalled with --diff or --fix, which tell what a fix changes.
	errFixUninstalled = errors.New("--uninstalled does not go with --diff or --fix")
	errChanged        = errors.New("changed since the review: run glus config-check --fix again")
)

// fixReport is what --diff and --fix tell: each file that a fix changes or leaves, the copy of the files that
// --fix changed, and the problems.
type fixReport struct {
	Backup   string    `json:"backup,omitempty"`
	Files    []fileFix `json:"files"`
	Problems []string  `json:"problems"`
}

type fileFix struct {
	File string `json:"file"`
	// Diff is what a fix changes in the file, as diff -u shows it.
	Diff     string    `json:"diff,omitempty"`
	Kept     string    `json:"kept,omitempty"`
	Findings []finding `json:"findings"`
	Notes    []string  `json:"notes,omitempty"`
	Written  bool      `json:"written"`
}

// runFix tells what a fix changes in the files of /etc/portage, and with --fix writes it.
func runFix(ctx context.Context, opts options, stdout, stderr io.Writer) int {
	loaded, status, err := load(ctx, opts)
	if err != nil {
		return fail(stderr, err, status)
	}

	readonly, err := updatecmd.ConfigReadonly(loaded.root.Host(distro.Detect(loaded.root).ConfigDir()))
	if err != nil {
		return fail(stderr, err, cli.ExitUsage)
	}

	fixes, err := loaded.cfg.Fix(ctx, config.FixOptions{
		Skip: skipper(loaded.root, readonly, opts.fix), Installed: loaded.versions, Ebuilds: opts.ebuilds,
		KeepRedundant: opts.keepRedundant,
	})
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	out := newFixReport(fixes, loaded.cfg.Unread())

	if opts.fix {
		write(loaded.root, fixes, &out)
	}

	status = fixStatus(out)
	if opts.asJSON {
		return cli.WriteJSON(stdout, stderr, command, out, status)
	}

	return cli.Report(stdout, stderr, describeFix(out), fixSummary(out, opts.fix), status)
}

// skipper tells the files that a fix leaves, and why: those that it cannot read to change them, as links, those that
// config_readonly matches, which another tool writes, and with writing those that it cannot write. The fix has to
// know them all beforehand, as it judges the other files with these as they are.
func skipper(root *fsroot.Root, readonly []string, writing bool) func(string) (string, bool) {
	return func(file string) (string, bool) {
		_, _, host, err := readFile(root, file)
		if err != nil {
			// The summary names the file before the reason.
			return strings.TrimPrefix(err.Error(), cli.Quote(file)+" "), true
		}

		if reason := readonlyReason(root, readonly, file); reason != "" {
			return reason, true
		}

		if writing {
			err = syscall.Access(path.Dir(host), accessWrite)
			if err != nil {
				return "its directory cannot be written: " + err.Error(), true
			}
		}

		return "", false
	}
}

// readonlyReason tells why the patterns of config_readonly keep glus from changing file, or nothing when they do not.
// The pattern and the file may name a directory by two paths, as package.accept_keywords and package.keywords when one
// is a link to the other.
func readonlyReason(root *fsroot.Root, patterns []string, file string) string {
	for _, pattern := range patterns {
		matched, err := path.Match(pattern, file)
		if err == nil && !matched {
			matched, err = path.Match(realDir(root, pattern), realDir(root, file))
		}

		switch {
		case err != nil:
			return "cannot be matched with config_readonly " + pattern + " of glus.yml: " + err.Error()
		case matched:
			return "matches config_readonly " + pattern + " of glus.yml"
		}
	}

	return ""
}

// realDir is name with the links of its directory resolved, or as it is when there is no such directory.
func realDir(root *fsroot.Root, name string) string {
	dir, err := root.Realpath(path.Dir(name))
	if err != nil {
		return name
	}

	return path.Join(dir, path.Base(name))
}

// newFixReport is what fixes change and leave, with the files that could not be read, unread, and the ebuilds that kept
// them from judging a rule.
func newFixReport(fixes []config.FileFix, unread []string) fixReport {
	out := fixReport{Backup: "", Files: make([]fileFix, 0, len(fixes)), Problems: append([]string{}, unread...)}

	for _, item := range fixes {
		file := fileFix{
			File: item.File, Diff: "", Kept: item.Kept, Findings: make([]finding, 0, len(item.Findings)),
			Notes: item.Notes, Written: false,
		}

		if item.After != item.Before {
			file.Diff = unified(item.File, item.Before, item.After)
		}

		for _, found := range item.Findings {
			file.Findings = append(file.Findings, finding(found))
		}

		out.Files = append(out.Files, file)

		// Several files name the same package.
		for _, ebuild := range item.Unread {
			if !slices.Contains(out.Problems, ebuild) {
				out.Problems = append(out.Problems, ebuild)
			}
		}
	}

	return out
}

// unified is the change of file from before to after, as diff -u shows it.
func unified(file, before, after string) string {
	header := "--- " + file + "\n+++ " + file + "\n"
	diff := etcupdate.Compare([]byte(before), []byte(after)).Unified(contextLines)

	lines := make([]string, 0, len(diff))
	for _, line := range diff {
		text := line.Text
		if line.Kind != etcupdate.KindHunk && line.Kind != etcupdate.KindNoNewline {
			text = string(line.Kind) + text
		}

		lines = append(lines, text+"\n")
	}

	return header + strings.Join(lines, "")
}

// fixedFile is a file that a fix changes: its place in the report, what its replacement keeps, and its path in the
// running system.
type fixedFile struct {
	info  fs.FileInfo
	host  string
	item  config.FileFix
	index int
}

// write writes the files that the fix changes, after a copy of them, or none of them: the fix judged each one with
// the others as it leaves them, so that some alone may change what Portage does.
func write(root *fsroot.Root, fixes []config.FileFix, out *fixReport) {
	files, err := changedFiles(root, fixes)
	if len(files) == 0 {
		return
	}

	copies := ""

	if err == nil {
		out.Backup = backupPrefix + time.Now().Format("20060102-150405")
		copies, err = backup(root, out.Backup, files)
	}

	if err == nil {
		err = replace(files, out)
	}

	if err == nil {
		return
	}

	written := false

	for _, file := range files {
		if out.Files[file.index].Written {
			written = true
		} else {
			out.Files[file.index].Kept = err.Error()
		}
	}

	// The copies of files that stay as they were serve nothing.
	if !written && (copies == "" || os.RemoveAll(copies) == nil) {
		out.Backup = ""
	}
}

// changedFiles are the files that fixes change, with an error unless each still holds what the fix read.
func changedFiles(root *fsroot.Root, fixes []config.FileFix) ([]fixedFile, error) {
	var (
		files  []fixedFile
		failed error
	)

	for index, item := range fixes {
		if item.Kept != "" || item.After == item.Before {
			continue
		}

		content, info, host, err := readFile(root, item.File)
		if err == nil && string(content) != item.Before {
			err = fmt.Errorf("%s %w", cli.Quote(item.File), errChanged)
		}

		if failed == nil {
			failed = err
		}

		files = append(files, fixedFile{info: info, host: host, item: item, index: index})
	}

	return files, failed
}

// backup copies files as they are into the new directory name, each below the path it has in /etc/portage, and
// returns the path of the directory in the running system, or "" when it could not make it.
func backup(root *fsroot.Root, name string, files []fixedFile) (string, error) {
	parent, err := root.Realpath(path.Dir(name))
	if err != nil {
		return "", fmt.Errorf("copy before the fix: %w", err)
	}

	copies := root.Host(path.Join(parent, path.Base(name)))

	err = os.Mkdir(copies, backupMode)
	if err != nil {
		return "", fmt.Errorf("copy before the fix: %w", err)
	}

	for _, file := range files {
		target := path.Join(copies, strings.TrimPrefix(file.item.File, portageDir+"/"))

		err = os.MkdirAll(path.Dir(target), backupMode)
		if err == nil {
			err = os.WriteFile(target, []byte(file.item.Before), file.info.Mode().Perm())
		}

		if err != nil {
			return copies, fmt.Errorf("copy %s: %w", cli.Quote(file.item.File), err)
		}
	}

	return copies, nil
}

// replace writes the fix of files, and takes back what it wrote when one of them cannot be written.
func replace(files []fixedFile, out *fixReport) error {
	for index, file := range files {
		err := atomicfile.Write(file.host, []byte(file.item.After), file.info)
		if err != nil {
			takeBack(files[:index], out)

			return err
		}

		out.Files[file.index].Written = true
	}

	return nil
}

// takeBack writes files as they were before the fix; the report tells those that keep it.
func takeBack(files []fixedFile, out *fixReport) {
	for _, file := range files {
		// The fix put another file there, with the mode, the owner and the access control list of the one before.
		err := atomicfile.Replace(file.host, []byte(file.item.Before))
		if err != nil {
			out.Problems = append(
				out.Problems,
				cli.Quote(file.item.File)+" keeps its fix without those of the others: "+
					err.Error(),
			)

			continue
		}

		out.Files[file.index].Written = false
	}
}

// fixStatus is the exit status of --diff and --fix: what is left to review is a change that is not written.
func fixStatus(out fixReport) int {
	left := false

	for _, file := range out.Files {
		if file.Diff != "" && !file.Written {
			left = true
		}
	}

	return cli.CheckStatus(len(out.Problems) > 0, left)
}

// describeFix is the diff of each file that a fix changes, each followed by why it takes away what it does.
func describeFix(out fixReport) string {
	var parts []string

	for _, file := range out.Files {
		if file.Diff == "" {
			continue
		}

		parts = append(parts, file.Diff)

		for _, found := range file.Findings {
			parts = append(parts, findingLine(config.Finding(found))+"\n")
		}
	}

	return strings.Join(parts, "")
}

// fixSummary tells the files that a fix leaves and why, what it does not judge, the copy of those that --fix
// changed, and how many it changes.
func fixSummary(out fixReport, fix bool) string {
	var notes []string

	changed, written := 0, 0

	for _, file := range out.Files {
		for _, note := range file.Notes {
			notes = append(notes, cli.Quote(file.File)+": "+note)
		}

		if file.Kept != "" {
			notes = append(notes, cli.Quote(file.File)+" left as it is: "+file.Kept)
		}

		if file.Diff != "" {
			changed++
		}

		if file.Written {
			written++
		}
	}

	notes = append(notes, out.Problems...)

	last := cli.Plural(changed, "file", "files") + " to fix"
	if fix {
		last = "fixed " + strconv.Itoa(written) + " of " + last

		if out.Backup != "" {
			last += "; the files before the fix are in " + cli.Quote(out.Backup)
		}
	}

	return strings.Join(cli.Notes(command, append(notes, last)), "")
}
