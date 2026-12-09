// Package world reviews the administrator's selected packages and repairs obsolete entries.
package world

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/vdb"
)

// Finding describes one selected entry that needs attention.
type Finding struct {
	File      string `json:"file"`
	Entry     string `json:"entry"`
	Reason    string `json:"reason"`
	Line      int    `json:"line"`
	Removable bool   `json:"removable"`
	Removed   bool   `json:"removed"`
}

// Report distinguishes findings from incomplete reads, which prevent any repair.
type Report struct {
	Findings []Finding `json:"findings"`
	Problems []string  `json:"problems"`
}

type checker struct {
	root      *fsroot.Root
	cfg       *config.Config
	installed map[string][]vdb.Package
	report    Report
}

// Review checks world and world_sets. Fix removes only invalid atoms and entries without an installed match.
// Installed packages with missing or masked ebuilds, and unsupported dynamic sets, are retained.
func Review(ctx context.Context, root *fsroot.Root, fix bool) (Report, error) {
	var report Report

	unlock, err := lockWorld(root, fix)
	if err != nil {
		return report, err
	}
	defer unlock()

	cfg, err := config.Load(root)
	if err != nil {
		return report, err
	}

	packages, err := installed(ctx, root)
	if err != nil {
		return report, err
	}

	check := checker{root: root, cfg: cfg, installed: vdb.ByCP(packages), report: report}
	files := map[string][]string{}

	for _, name := range worldFiles() {
		lines, readErr := readWorld(root, name)
		if readErr != nil {
			return check.report, readErr
		}

		files[name] = lines
		check.checkLines(ctx, name, lines)
	}

	if fix && len(check.report.Problems) == 0 {
		err = repair(ctx, root, files, &check.report)
	}

	return check.report, err
}

func installed(ctx context.Context, root *fsroot.Root) ([]vdb.Package, error) {
	database, err := vdb.Open(root)
	if err != nil {
		return nil, err
	}

	busy, err := database.Busy(ctx)
	if err != nil {
		return nil, err
	}

	if len(busy) > 0 {
		return nil, fmt.Errorf("%w: unfinished merges: %s", errIncomplete, strings.Join(busy, ", "))
	}

	return database.Packages(ctx)
}

var errIncomplete = errors.New("cannot safely check world")

func readWorld(root *fsroot.Root, name string) ([]string, error) {
	content, err := root.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) && name == config.WorldSetsFile {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return slices.Collect(strings.Lines(string(content))), nil
}

func (c *checker) checkLines(ctx context.Context, name string, lines []string) {
	for index, line := range lines {
		err := ctx.Err()
		if err != nil {
			c.report.Problems = append(c.report.Problems, err.Error())

			return
		}

		text, _, _ := strings.Cut(line, "#")

		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}

		reason, removable, checkErr := c.entry(text)
		if checkErr != nil {
			c.report.Problems = append(c.report.Problems, text+": "+checkErr.Error())
		}

		if reason != "" {
			c.report.Findings = append(c.report.Findings, Finding{
				File: name, Line: index + 1, Entry: text, Reason: reason, Removable: removable, Removed: false,
			})
		}
	}
}

func (c *checker) entry(text string) (string, bool, error) {
	if name, isSet := strings.CutPrefix(text, "@"); isSet {
		_, err := c.cfg.Set(name)

		return "", false, err
	}

	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: false})
	if err != nil {
		return "invalid atom: " + err.Error(), true, nil //nolint:nilerr // Invalid content is a complete finding.
	}

	pkgs := c.installed[dep.CP()]
	for _, pkg := range pkgs {
		if dep.Slot != "" && pkg.Slot.Main == "" || dep.Repo != "" && pkg.Repo == "" {
			return "", false, fmt.Errorf("%w: installed slot or repository metadata is missing", errIncomplete)
		}
	}

	if !slices.ContainsFunc(pkgs, func(pkg vdb.Package) bool { return dep.Matches(pkg.Match()) }) {
		return "not installed", true, nil
	}

	return c.available(dep)
}

func (c *checker) available(dep atom.Dep) (string, bool, error) {
	// MatchingEbuilds ignores unreadable package directories; distinguish them from absent packages here.
	for _, repository := range c.cfg.Repos().Repos() {
		_, err := c.root.ReadDir(path.Join(repository.Location, dep.Category, dep.Name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", false, err
		}
	}

	// An ebuild without a current cache entry, as in a repository without md5-cache that only its builds fill,
	// leaves the visibility of the selection unknown. It does not make the review incomplete: the selection is
	// installed, so it is retained whatever its visibility, and no repair depends on it.
	var unknown []string

	ebuilds, errs := c.cfg.Repos().MatchingEbuilds(dep)
	for _, err := range errs {
		if !errors.Is(err, repo.ErrNoMetadata) {
			return "", false, errors.Join(errs...)
		}

		unknown = append(unknown, err.Error())
	}

	for _, ebuild := range ebuilds {
		if ebuild.Stale {
			unknown = append(unknown, "stale metadata for "+ebuild.CPV.String())

			continue
		}

		if len(c.cfg.EbuildMasks(ebuild)) == 0 {
			return "", false, nil
		}
	}

	switch {
	case len(unknown) > 0:
		return "visibility unknown: " + strings.Join(unknown, ", ") + "; installed selection retained", false, nil
	case len(ebuilds) == 0:
		return "no available ebuilds; installed selection retained", false, nil
	}

	return "no visible ebuilds; installed selection retained", false, nil
}

// worldFiles are the files of the world set: the packages, and the sets.
func worldFiles() []string {
	return []string{config.WorldFile, config.WorldSetsFile}
}
