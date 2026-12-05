package updatecmd

import (
	"bufio"
	"cmp"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/fsroot"
	portageconfig "github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
)

// newsDir holds, for each repository, the news items that Portage found relevant and that nobody read yet, in
// news-REPO.unread, which a sync and the end of each emerge bring up to date.
const newsDir = "/var/lib/gentoo/news"

// tellsNews tells whether the summary of the command tells the news: those of the runs that sync or merge.
func tellsNews(command string) bool {
	return command == updateCommand || command == syncCommand || command == maintainCommand
}

// unreadNews are the news items that the repositories of the system have and nobody read, as repository/item,
// with the location of their repository. A system whose configuration cannot be read has none: the news only
// inform, and emerge reports such a configuration.
func unreadNews(root *fsroot.Root) map[string]string {
	repos, err := repositories(root)
	if err != nil {
		return nil
	}

	items := map[string]string{}

	for _, item := range repos.Repos() {
		content, err := root.ReadFile(path.Join(newsDir, "news-"+item.Name+".unread"))
		if err != nil {
			continue
		}

		for name := range strings.Lines(string(content)) {
			if name = strings.TrimSpace(name); name != "" {
				items[item.Name+"/"+name] = item.Location
			}
		}
	}

	return items
}

// repositories are the repositories of the system at root, as repos.conf and make.conf configure them: unlike the
// rest of Portage's configuration, they need no profile.
func repositories(root *fsroot.Root) (*repo.Set, error) {
	vars, err := portageconfig.Vars(root)
	if err != nil {
		return nil, err
	}

	return repo.Load(root, vars)
}

// markNews notes the unread news when the run starts, to tell those that it brings.
func (j *job) markNews() {
	if !tellsNews(j.set.command) {
		return
	}

	root, err := fsroot.New(j.sys.root)
	if err == nil {
		j.newsBefore = unreadNews(root)
	}
}

// newsSummary words the unread news for the summary: the titles of those that came during the run, and how many
// wait in all.
func (j *job) newsSummary() []string {
	if !tellsNews(j.set.command) {
		return nil
	}

	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil
	}

	items := unreadNews(root)
	if len(items) == 0 {
		return nil
	}

	var lines []string

	keys := slices.Collect(maps.Keys(items))
	// The name of an item starts with its date.
	slices.SortFunc(keys, func(one, other string) int {
		_, oneName, _ := strings.Cut(one, "/")
		_, otherName, _ := strings.Cut(other, "/")

		return cmp.Or(strings.Compare(oneName, otherName), strings.Compare(one, other))
	})

	for _, key := range keys {
		if _, known := j.newsBefore[key]; known {
			continue
		}

		if lines == nil {
			lines = []string{"New Gentoo news:"}
		}

		repoName, name, _ := strings.Cut(key, "/")
		lines = append(lines, "  "+name+": "+newsTitle(root, items[key], name)+repoNote(repoName))
	}

	return append(lines, "Unread Gentoo news: "+strconv.Itoa(len(items))+" (eselect news read)")
}

// newsTitle is the title of a news item, from the English text that every item has, or its name.
func newsTitle(root *fsroot.Root, location, name string) string {
	file, err := root.Open(path.Join(location, "metadata", "news", name, name+".en.txt"))
	if err != nil {
		return name
	}

	defer func() {
		_ = file.Close() //nolint:errcheck // Only read.
	}()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() && scanner.Text() != "" {
		if title, found := strings.CutPrefix(scanner.Text(), "Title: "); found {
			return strings.TrimSpace(title)
		}
	}

	return name
}

// repoNote names the repository of an item that is not gentoo's.
func repoNote(name string) string {
	if name == "gentoo" {
		return ""
	}

	return " (" + name + ")"
}
