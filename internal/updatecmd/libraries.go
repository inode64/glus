package updatecmd

import (
	"io"
	"maps"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/webapps"
)

// librariesDiffer is the exit status of the check of a package of libraryChecks that warns.
const librariesDiffer = 3

// libraryChecks are the packages that compare, when they load, the versions of the libraries that they were built
// against with those that they load, and warn when they differ, as Nokogiri does with libxml2 and libxslt; each
// with the command that exits with librariesDiffer when it warns. Portage builds them again only when the subslot
// of a library changes, which most of its versions keep.
func libraryChecks() map[string][]string {
	return map[string][]string{
		"dev-ruby/nokogiri": {
			"ruby", "-e", `require "nokogiri"; exit(Nokogiri::VersionInfo.instance.warnings.empty? ? 0 : 3)`,
		},
	}
}

// libraryCheckers are the installed packages of libraryChecks; none when the packages cannot be read.
func (j *job) libraryCheckers() []string {
	root, err := fsroot.New(j.sys.root)
	if err != nil {
		return nil
	}

	var installed []string

	for _, pkg := range slices.Sorted(maps.Keys(libraryChecks())) {
		version, err := webapps.Installed(root, pkg)
		if err == nil && version != "" {
			installed = append(installed, pkg)
		}
	}

	return installed
}

// rebuildAgainstLibraries builds again, from source, the packages of libraryChecks that warn that their libraries
// are not the versions that they were built against. A check that cannot run, as without a Ruby, tells nothing,
// and builds nothing. It builds from source: a run that only installs binary packages skips it, as it skips Perl.
func (j *job) rebuildAgainstLibraries() int {
	if len(j.binaryArgs) > 0 && j.binaryArgs[0] == "-K" {
		return j.skip("Binary-only policy prevents rebuilding packages from source")
	}

	checks := libraryChecks()

	var targets []string

	for _, pkg := range j.libraryCheckers() {
		check, found := checks[pkg]
		if found && j.run.exec(check, nil, io.Discard, io.Discard) == librariesDiffer {
			targets = append(targets, pkg)
		}
	}

	if len(targets) == 0 {
		return j.skip("No package warns that its libraries changed")
	}

	emerge, found := j.findEmerge()
	if !found {
		return refused
	}

	// After the options of the run, which may take binary packages: those of these packages are the old builds.
	return j.run.command(commandFlags{pretendSafe: true, discard: false},
		concat([]string{emerge}, j.emergeArgs(), []string{"--oneshot", "--usepkg=n", "--getbinpkg=n", "--"}, targets),
		nil)
}
