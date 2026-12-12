package repo

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

// eclassDir is the directory of the eclasses of a repository, and eclassSuffix what their files end in.
const (
	eclassDir    = "eclass"
	eclassSuffix = ".eclass"
)

var (
	// inheritPattern finds the eclasses that a line of code inherits: what follows an inherit that starts a command,
	// up to the end of that command.
	inheritPattern = regexp.MustCompile(`(?m)(?:^|[;&|(){]|\bthen|\bdo|\belse)[ \t]*inherit[ \t]+([^;&|#\n]*)`)
	// eclassNamePattern is the name of an eclass as written: one with an expansion or a quote names another.
	eclassNamePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]*$`)
)

// EbuildError is an ebuild whose metadata could not be read.
type EbuildError struct {
	// Repo is the repository of the ebuild, and Err why its metadata could not be read.
	Repo *Repo
	Err  error
	CPV  atom.CPV
}

func (e *EbuildError) Error() string {
	return e.CPV.String() + "::" + e.Repo.Name + ": " + e.Err.Error()
}

func (e *EbuildError) Unwrap() error {
	return e.Err
}

// Code reads the code that decides the metadata of ebuilds: each ebuild and the eclasses it inherits, those of its
// repository and of its masters, without the lines that are comments. It tells whether it found all of it: not
// when an ebuild or an eclass is gone, when an inherit names an eclass with an expansion, or one that those
// repositories do not hold.
func (s *Set) Code(ebuilds []*EbuildError) ([]string, bool) {
	files := map[string]string{}
	whole := true

	for _, ebuild := range ebuilds {
		cpv := ebuild.CPV
		pending := []string{path.Join(ebuild.Repo.Location, cpv.Category, cpv.Name, cpv.PF()+ebuildSuffix)}

		for len(pending) > 0 {
			name := pending[0]
			pending = pending[1:]

			if _, read := files[name]; read {
				continue
			}

			content, err := s.root.ReadFile(name)
			if err != nil {
				whole = false

				continue
			}

			files[name] = withoutComments(string(content))

			eclasses, found := s.inherited(ebuild.Repo, files[name])
			pending = append(pending, eclasses...)
			whole = whole && found
		}
	}

	code := make([]string, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		code = append(code, files[name])
	}

	return code, whole
}

// inherited are the files of the eclasses that code, of an ebuild of repo or of an eclass of it, inherits: every
// one of that name in repo and in its masters, as any of them may be the one that Portage takes. It tells whether
// it found them all.
func (s *Set) inherited(repo *Repo, code string) ([]string, bool) {
	var files []string

	whole := true

	for _, match := range inheritPattern.FindAllStringSubmatch(strings.ReplaceAll(code, "\\\n", " "), -1) {
		for name := range strings.FieldsSeq(match[1]) {
			found := eclassNamePattern.MatchString(name) && s.eclassFiles(repo, name, &files)
			whole = whole && found
		}
	}

	return files, whole
}

// eclassFiles adds to files those of the eclass name in repo and in its masters, and tells whether there is one.
func (s *Set) eclassFiles(repo *Repo, name string, files *[]string) bool {
	found := false

	for _, owner := range slices.Concat([]string{repo.Name}, repo.Masters) {
		holder := s.byName[owner]
		if holder == nil {
			continue
		}

		file := path.Join(holder.Location, eclassDir, name+eclassSuffix)

		_, err := s.root.Stat(file)
		if err == nil {
			*files = append(*files, file)
			found = true
		}
	}

	return found
}

// withoutComments is code without the lines that hold only a comment.
func withoutComments(code string) string {
	var kept []string

	for line := range strings.Lines(code) {
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "")
}
