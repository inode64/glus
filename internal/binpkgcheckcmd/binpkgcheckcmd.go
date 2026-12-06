// Package binpkgcheckcmd implements "glus binpkg-check".
package binpkgcheckcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/fstab"
	"github.com/inode64/glus/portage/config"
	"github.com/inode64/glus/portage/eclean"
)

const command = "glus binpkg-check"

const usage = `usage: glus binpkg-check [options]

Checks the binary packages of PKGDIR against their index, Packages, as emaint binhost --check does, and changes
nothing: the entries of the index whose packages are gone, the packages that it does not describe or describes
with another size or time, a compressed index written apart from it, and the files that are neither, as those
that a fetch or a write left behind. A directory with an index of its own, as the tree of another binary host
copied into PKGDIR, is one problem. emaint binhost --fix brings the index up to date; the other files are to be
removed by hand.

Options:
  --root DIR     check the system mounted at DIR instead of /
  --checksums    also compute the checksums that the index records for each package, such as MD5 and SHA1
  --json         write one JSON object: the problems, the packages and entries checked, and the packages unread

Each problem is a line: the path, below PKGDIR, and what is wrong; a summary follows on standard error.

Exit status: 0 nothing to fix, 1 some problems, 2 usage or configuration errors, 3 incomplete: some packages could
not be read.
`

// errArgument reports a word that is not an option: the command takes none.
var errArgument = errors.New("unexpected argument")

type report struct {
	Dir      string    `json:"pkgdir"`
	Problems []problem `json:"problems"`
	Unread   []string  `json:"unread"`
	Packages int       `json:"packages"`
	Entries  int       `json:"entries"`
}

type problem struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// Run runs "glus binpkg-check" with args, the arguments after the command name, and returns the exit status.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := cli.Flags(command)
	root := flags.String("root", "/", "")
	checksums := flags.Bool("checksums", false, "")
	asJSON := flags.Bool("json", false, "")

	err := flags.Parse(args)
	if err == nil && flags.NArg() > 0 {
		err = fmt.Errorf("%w %s", errArgument, flags.Arg(0))
	}

	if err != nil {
		return cli.Usage(stdout, stderr, command, usage, err)
	}

	found, err := check(ctx, *root, *checksums)
	if err != nil {
		return cli.Write(stderr, command+": "+err.Error()+"\n", cli.ExitUsage)
	}

	status := cli.ExitOK

	switch {
	case len(found.Unread) > 0:
		status = cli.ExitIncomplete
	case len(found.Problems) > 0:
		status = cli.ExitFound
	}

	if *asJSON {
		return writeJSON(stdout, stderr, found, status)
	}

	return max(cli.Write(stdout, describe(found), status), cli.Write(stderr, summary(found), status))
}

func check(ctx context.Context, rootDir string, checksums bool) (eclean.PackageCheck, error) {
	root, err := fsroot.New(rootDir)
	if err != nil {
		return eclean.PackageCheck{}, err
	}

	// Settings that cannot be read leave PKGDIR empty, and Open tells why.
	vars, varsErr := config.Vars(root)
	if varsErr == nil {
		err = fstab.Check(root, fstab.MountInfo, vars["PKGDIR"])
		if err != nil {
			return eclean.PackageCheck{}, err
		}
	}

	system, err := eclean.Open(ctx, root)
	if err != nil {
		return eclean.PackageCheck{}, err
	}

	return system.CheckPackages(ctx, checksums)
}

func writeJSON(stdout, stderr io.Writer, check eclean.PackageCheck, status int) int {
	described := report{
		Dir: check.Dir, Problems: make([]problem, 0, len(check.Problems)), Unread: slices.Clip(check.Unread),
		Packages: check.Packages, Entries: check.Entries,
	}

	if described.Unread == nil {
		described.Unread = []string{}
	}

	for _, found := range check.Problems {
		described.Problems = append(
			described.Problems,
			problem{Path: found.Name, Kind: found.Kind, Reason: found.Reason},
		)
	}

	content, err := json.Marshal(described)
	if err != nil {
		return cli.Write(stderr, command+": "+err.Error()+"\n", cli.ExitIncomplete)
	}

	return cli.Write(stdout, string(content)+"\n", status)
}

// describe is a line for each problem, with the path of its file.
func describe(check eclean.PackageCheck) string {
	lines := make([]string, 0, len(check.Problems))
	for _, found := range check.Problems {
		lines = append(lines, cli.Quote(path.Join(check.Dir, found.Name))+": "+found.Reason+"\n")
	}

	return strings.Join(lines, "")
}

// summary tells the packages unread, what was checked and the remedy of the problems of the index.
func summary(check eclean.PackageCheck) string {
	lines := make([]string, 0, len(check.Unread)+1)
	for _, unread := range check.Unread {
		lines = append(lines, command+": "+unread+"\n")
	}

	lines = append(lines, command+": "+cli.Plural(len(check.Problems), "problem", "problems")+" in "+
		cli.Quote(check.Dir)+", of "+cli.Plural(check.Packages, "binary package", "binary packages")+" and "+
		cli.Plural(check.Entries, "entry", "entries")+" of the index\n")

	// emaint compares the size and the time of each package with its entry alone, so it checks no checksum; nor
	// does it index a stray file, a package where Portage does not look for it, or the packages of a nested tree.
	remedied := []string{eclean.ProblemMissing, eclean.ProblemUnindexed, eclean.ProblemOutdated, eclean.ProblemIndex}

	if slices.ContainsFunc(check.Problems, func(found eclean.Problem) bool {
		return slices.Contains(remedied, found.Kind)
	}) {
		lines = append(lines, command+": emaint binhost --fix brings the index up to date\n")
	}

	return strings.Join(lines, "")
}
