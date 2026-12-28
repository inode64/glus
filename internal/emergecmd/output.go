package emergecmd

import (
	"bufio"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/buildinfo"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/historycmd"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/repo"
	"github.com/inode64/glus/portage/update"
)

// detailIndent indents the lines that explain a result, below it.
const detailIndent = "     "

// output writes the results in one format.
type output struct {
	out  *bufio.Writer
	opts *options
}

// record is one JSON line.
type record struct {
	Summary        *summary     `json:"summary,omitempty"`
	Type           string       `json:"type"`
	Version        string       `json:"version,omitempty"`
	Root           string       `json:"root,omitempty"`
	Arch           string       `json:"arch,omitempty"`
	Status         string       `json:"status,omitempty"`
	Package        string       `json:"package,omitempty"`
	Slot           string       `json:"slot,omitempty"`
	Installed      string       `json:"installed,omitempty"`
	InstalledRepo  string       `json:"installed_repo,omitempty"`
	Best           string       `json:"best,omitempty"`
	BestRepo       string       `json:"best_repo,omitempty"`
	Profile        []string     `json:"profile,omitempty"`
	AcceptKeywords []string     `json:"accept_keywords,omitempty"`
	Sets           []string     `json:"sets,omitempty"`
	InstalledMasks []string     `json:"installed_masks,omitempty"`
	RebuildReasons []string     `json:"rebuild_reasons,omitempty"`
	Masked         []maskRecord `json:"masked,omitempty"`
	Problems       []string     `json:"problems,omitempty"`
	Warnings       []string     `json:"warnings,omitempty"`
	Deep           bool         `json:"deep,omitempty"`
	NoEbuild       bool         `json:"no_ebuild,omitempty"`
}

type maskRecord struct {
	Version string   `json:"version"`
	Repo    string   `json:"repo"`
	Masks   []string `json:"masks"`
}

// summary counts the results by status, as emerge's "Total:" line does.
type summary struct {
	Updates     int `json:"updates"`
	Rebuilds    int `json:"rebuilds"`
	Downgrades  int `json:"downgrades"`
	NewSlots    int `json:"new_slots"`
	New         int `json:"new"`
	Current     int `json:"current"`
	Unavailable int `json:"unavailable"`
}

func (o *output) write(checker *update.Checker, results []update.Result) error {
	counts := count(results)

	if o.opts.json {
		return o.writeJSON(checker, results, counts)
	}

	builds := make([]string, len(results))

	for index, result := range results {
		if o.opts.times && result.Status.Pending() {
			builds[index] = result.Best.CPV.String()
		}
	}

	cells, total := historycmd.BuildTimes(o.opts.root, builds, builds)

	for index, result := range results {
		if result.Status == update.StatusCurrent && !o.opts.verbose {
			continue
		}

		err := o.writeText(result, cells[index])
		if err != nil {
			return err
		}
	}

	_, err := o.out.WriteString(counts.String() + "\n" + buildTime(total))

	return wrap(err)
}

// buildTime is the line that tells total, how long building the packages takes, or nothing when it is empty.
func buildTime(total string) string {
	if total == "" {
		return ""
	}

	return "Build time: " + total + "\n"
}

// writeText writes a result, with cell, how long building it takes, after its status.
func (o *output) writeText(result update.Result, cell string) error {
	head := []string{"[" + letters(result.Status) + "]", cell + target(result), versions(result)}

	words := make([]string, 0, len(head)+len(result.Labels))
	words = append(words, head...)

	for _, label := range result.Labels {
		words = append(words, "@"+label)
	}

	lines := []string{strings.Join(words, " ")}
	for _, reason := range result.RebuildReasons {
		lines = append(lines, detailIndent+"rebuild: "+reason)
	}

	for _, mask := range result.InstalledMasks {
		lines = append(lines, detailIndent+"installed version masked: "+mask.String())
	}

	if o.opts.verbose || result.Status == update.StatusUnavailable {
		for _, hidden := range result.Hidden {
			lines = append(lines, detailIndent+"masked "+versionIn(hidden.Ebuild)+": "+joinMasks(hidden.Masks, "; "))
		}
	}

	_, err := o.out.WriteString(strings.Join(lines, "\n") + "\n")

	return wrap(err)
}

// target is the package and slot of a result.
func target(result update.Result) string {
	if result.Slot == "" {
		return result.CP
	}

	return result.CP + ":" + result.Slot
}

// versions tells the installed version and the one emerge would install, or why there is none.
func versions(result update.Result) string {
	switch {
	case result.Installed != nil && result.Best != nil && result.Status != update.StatusCurrent:
		return result.Installed.CPV.VR() + " -> " + versionIn(*result.Best)
	case result.Best != nil:
		return versionIn(*result.Best)
	case result.Installed != nil:
		return result.Installed.CPV.VR() + " (" + missing(result) + ")"
	default:
		return "(" + missing(result) + ")"
	}
}

func (o *output) writeJSON(checker *update.Checker, results []update.Result, counts summary) error {
	cfg := checker.Config()
	encoder := jsontext.NewEncoder(o.out, json.DefaultOptionsV1())

	var header record

	header.Type, header.Version, header.Root, header.Arch = "header", buildinfo.Line(), o.opts.root, cfg.Arch
	header.Profile, header.AcceptKeywords = cfg.ProfileDirs(), cfg.AcceptKeywords()

	err := jsonv2.MarshalEncode(encoder, &header)
	if err != nil {
		return wrap(err)
	}

	var entry record
	for _, result := range results {
		entry = resultRecord(result)

		err = jsonv2.MarshalEncode(encoder, &entry)
		if err != nil {
			return wrap(err)
		}
	}

	var summaryRecord record

	summaryRecord.Type, summaryRecord.Summary, summaryRecord.Problems = "summary", &counts, checker.Problems
	summaryRecord.Warnings = slices.Concat(cfg.Warnings, checker.Warnings)

	return wrap(jsonv2.MarshalEncode(encoder, &summaryRecord))
}

func resultRecord(result update.Result) record {
	var entry record

	entry.Type, entry.Status, entry.Package, entry.Slot = "package", result.Status.String(), result.CP, result.Slot
	entry.Sets, entry.Deep, entry.NoEbuild = result.Labels, result.Deep, result.NoEbuild
	entry.RebuildReasons = result.RebuildReasons

	if result.Installed != nil {
		entry.Installed, entry.InstalledRepo = result.Installed.CPV.VR(), result.Installed.Repo
	}

	if result.Best != nil {
		entry.Best, entry.BestRepo = result.Best.CPV.VR(), result.Best.Repo.Name
	}

	for _, mask := range result.InstalledMasks {
		entry.InstalledMasks = append(entry.InstalledMasks, mask.String())
	}

	for _, hidden := range result.Hidden {
		masks := make([]string, 0, len(hidden.Masks))
		for _, mask := range hidden.Masks {
			masks = append(masks, mask.String())
		}

		entry.Masked = append(entry.Masked, maskRecord{
			Version: hidden.Ebuild.CPV.VR(), Repo: hidden.Ebuild.Repo.Name, Masks: masks,
		})
	}

	return entry
}

func count(results []update.Result) summary {
	var counts summary

	for _, result := range results {
		switch result.Status {
		case update.StatusUpdate:
			counts.Updates++
		case update.StatusDowngrade:
			counts.Downgrades++
		case update.StatusNewSlot:
			counts.NewSlots++
		case update.StatusNew:
			counts.New++
		case update.StatusCurrent:
			counts.Current++
		case update.StatusUnavailable:
			counts.Unavailable++
		case update.StatusRebuild:
			counts.Rebuilds++
		}
	}

	return counts
}

// String words the counts as emerge's "Total:" line, with the slots that cannot be installed after it.
func (s summary) String() string {
	var parts []string

	for _, part := range []struct {
		singular string
		plural   string
		count    int
	}{
		{singular: "upgrade", plural: "upgrades", count: s.Updates},
		{singular: "rebuild", plural: "rebuilds", count: s.Rebuilds},
		{singular: "downgrade", plural: "downgrades", count: s.Downgrades},
		{singular: "new", plural: "new", count: s.New},
		{singular: "in new slot", plural: "in new slots", count: s.NewSlots},
	} {
		if part.count > 0 {
			parts = append(parts, cli.Plural(part.count, part.singular, part.plural))
		}
	}

	total := s.Updates + s.Downgrades + s.New + s.NewSlots + s.Rebuilds
	line := "Total: " + cli.Plural(total, "package", "packages")

	if len(parts) > 0 {
		line += " (" + strings.Join(parts, ", ") + ")"
	}

	if s.Unavailable > 0 {
		line += ", " + strconv.Itoa(s.Unavailable) + " without a visible version"
	}

	return line
}

// letters are the two status columns of a line, as emerge's merge list shows them.
func letters(status update.Status) string {
	switch status {
	case update.StatusUpdate:
		return "U "
	case update.StatusDowngrade:
		return "UD"
	case update.StatusNewSlot:
		return "NS"
	case update.StatusNew:
		return "N "
	case update.StatusCurrent:
		return "= "
	case update.StatusUnavailable:
		return "! "
	case update.StatusRebuild:
		return "R "
	default:
		return "? "
	}
}

// missing tells why a result has no version to install.
func missing(result update.Result) string {
	if result.NoEbuild {
		return "no ebuild in the repositories"
	}

	return "no visible ebuild"
}

func versionIn(ebuild repo.Ebuild) string {
	return ebuild.CPV.VR() + "::" + ebuild.Repo.Name
}

func joinMasks(masks []config.Mask, separator string) string {
	words := make([]string, 0, len(masks))
	for _, mask := range masks {
		words = append(words, mask.String())
	}

	return strings.Join(words, separator)
}

func wrap(err error) error {
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}
