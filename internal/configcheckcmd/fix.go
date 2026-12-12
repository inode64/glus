package configcheckcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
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
		Skip: skipper(loaded.root, readonly), Installed: loaded.versions, Ebuilds: opts.ebuilds,
		KeepRedundant: opts.keepRedundant,
	})
	if err != nil {
		return fail(stderr, err, cli.ExitIncomplete)
	}

	out := newFixReport(fixes)

	if opts.fix {
		write(loaded.root, fixes, &out)
	}

	status = fixStatus(out)
	if opts.asJSON {
		return cli.WriteJSON(stdout, stderr, command, out, status)
	}

	return cli.Report(stdout, stderr, describeFix(out), fixSummary(out, opts.fix), status)
}

// skipper tells the files that a fix leaves, and why: links, as writing a file in their place would cut them, what
// is not a regular file, and the files that config_readonly matches, which another tool writes.
func skipper(root *fsroot.Root, readonly []string) func(string) (string, bool) {
	return func(file string) (string, bool) {
		info, err := root.Lstat(file)

		switch {
		case err != nil:
			return err.Error(), true
		case info.Mode()&fs.ModeSymlink != 0:
			return errLink.Error(), true
		case !info.Mode().IsRegular():
			return errNotRegular.Error(), true
		}

		for _, pattern := range readonly {
			matched, err := path.Match(pattern, file)

			switch {
			case err != nil:
				return "config_readonly " + pattern + " of glus.yml: " + err.Error(), true
			case matched:
				return "matches config_readonly " + pattern + " of glus.yml", true
			}
		}

		return "", false
	}
}

// newFixReport is what fixes change and leave.
func newFixReport(fixes []config.FileFix) fixReport {
	out := fixReport{Backup: "", Files: make([]fileFix, 0, len(fixes)), Problems: []string{}}

	for _, item := range fixes {
		file := fileFix{
			File: item.File, Diff: "", Kept: item.Kept, Findings: make([]finding, 0, len(item.Findings)),
			Notes: item.Notes, Written: false,
		}

		if item.After != item.Before {
			file.Diff = unified(item.File, item.Before, item.After)
		}

		for _, found := range item.Findings {
			file.Findings = append(file.Findings, finding{
				File: found.File, Kind: found.Kind, Entry: found.Entry, Reason: found.Reason, Line: found.Line,
			})
		}

		out.Files = append(out.Files, file)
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

// write copies the files that the fix changes into a new directory beside /etc/portage, then writes each one that
// still holds what the fix read, keeping its mode, owner and group. Each file that it cannot write tells why.
func write(root *fsroot.Root, fixes []config.FileFix, out *fixReport) {
	backup := &backupDir{root: root, name: backupPrefix + time.Now().Format("20060102-150405"), err: nil, made: false}

	for index, item := range fixes {
		if item.Kept != "" || item.After == item.Before {
			continue
		}

		err := writeFix(root, backup, item)
		if err != nil {
			out.Files[index].Kept = err.Error()

			continue
		}

		out.Files[index].Written = true
	}

	if backup.made {
		out.Backup = backup.name
	}
}

// writeFix writes the fix of a file that still holds what the fix read, after its copy.
func writeFix(root *fsroot.Root, backup *backupDir, item config.FileFix) error {
	content, info, host, err := readFile(root, item.File)
	if err != nil {
		return err
	}

	if string(content) != item.Before {
		return fmt.Errorf("%s %w", cli.Quote(item.File), errChanged)
	}

	err = backup.copy(item, info)
	if err != nil {
		return err
	}

	return atomicfile.Write(host, []byte(item.After), info)
}

// backupDir is the directory of the copies of the files before the fix, made for the first copy: a fix that writes
// nothing leaves none.
type backupDir struct {
	root *fsroot.Root
	err  error
	name string
	made bool
}

func (b *backupDir) copy(item config.FileFix, info fs.FileInfo) error {
	if !b.made && b.err == nil {
		b.err = makeBackup(b.root, b.name)
		b.made = b.err == nil
	}

	if b.err != nil {
		return b.err
	}

	return copyBefore(b.root, b.name, item, info)
}

// makeBackup makes the directory of the copies, which must not exist yet.
func makeBackup(root *fsroot.Root, backup string) error {
	parent, err := root.Realpath(path.Dir(backup))
	if err != nil {
		return fmt.Errorf("copy before the fix: %w", err)
	}

	err = os.Mkdir(root.Host(path.Join(parent, path.Base(backup))), backupMode)
	if err != nil {
		return fmt.Errorf("copy before the fix: %w", err)
	}

	return nil
}

// copyBefore copies what item held into backup, below the path it has in /etc/portage.
func copyBefore(root *fsroot.Root, backup string, item config.FileFix, info fs.FileInfo) error {
	parent, err := root.Realpath(path.Dir(backup))
	if err != nil {
		return fmt.Errorf("copy %s: %w", cli.Quote(item.File), err)
	}

	name := path.Join(parent, path.Base(backup), strings.TrimPrefix(item.File, portageDir+"/"))

	err = os.MkdirAll(root.Host(path.Dir(name)), backupMode)
	if err == nil {
		err = os.WriteFile(root.Host(name), []byte(item.Before), info.Mode().Perm())
	}

	if err != nil {
		return fmt.Errorf("copy %s: %w", cli.Quote(item.File), err)
	}

	return nil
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
			parts = append(parts, findingLine(config.Finding{
				File: found.File, Kind: found.Kind, Entry: found.Entry, Reason: found.Reason, Line: found.Line,
			})+"\n")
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
