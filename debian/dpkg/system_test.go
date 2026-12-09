package dpkg_test

import (
	"bufio"
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/debian/dpkg"
	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/pkgdb"
)

// hostDatabase opens the database of dpkg of this host, and skips the test unless GLUS_REQUIRE_DPKG is set, as in
// the CI jobs that run in Debian and Ubuntu containers: the system of a developer or of a CI runner holds changes
// and unreadable files of its own, which are no defects of glus.
func hostDatabase(t *testing.T) *dpkg.DB {
	t.Helper()

	if os.Getenv("GLUS_REQUIRE_DPKG") == "" {
		t.Skip("set GLUS_REQUIRE_DPKG to compare with the dpkg of this host")
	}

	root, err := fsroot.New("/")
	if err != nil {
		t.Fatal(err)
	}

	db, err := dpkg.Open(root)
	if err != nil {
		t.Fatal(err)
	}

	return db
}

// output runs cmd, a program of dpkg, and returns its standard output, which it writes even when it fails as some
// argument matches nothing.
func output(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if stdout.Len() == 0 && err != nil {
		t.Fatalf("%s: %v: %s", cmd.Args, err, stderr.String())
	}

	return stdout.String()
}

func TestPackagesAsDpkgQuery(t *testing.T) {
	t.Parallel()

	db := hostDatabase(t)

	packages, err := db.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, pkg := range packages {
		if pkg.State != dpkg.NotInstalled {
			got = append(got, pkg.Name+":"+pkg.Architecture+"="+pkg.Version+" "+pkg.State)
		}
	}

	var want []string

	query := exec.CommandContext(t.Context(), "dpkg-query", "-W", "-f",
		"${Package}:${Architecture}=${Version} ${db:Status-Status}\n")
	for line := range strings.Lines(output(t, query)) {
		if !strings.HasSuffix(line, " "+dpkg.NotInstalled+"\n") {
			want = append(want, strings.TrimSuffix(line, "\n"))
		}
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("packages:\n%s\nwant, from dpkg-query:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOwnersAsDpkgSearch(t *testing.T) {
	t.Parallel()

	db := hostDatabase(t)
	targets := searchable(t, db)

	owners, unread, err := pkgdb.FindOwnersOf(t.Context(), db.Source(), targets)
	if err != nil || len(unread) > 0 {
		t.Fatalf("owners: %v, unread %v", err, unread)
	}

	want := search(t, targets)

	for index, target := range targets {
		names := map[string]bool{}

		for _, owner := range owners[index] {
			// glus also counts a link that leads to the path and a directory above an entry; dpkg -S, the entries.
			if owner.Flags&(pkgdb.FlagParent|pkgdb.FlagTarget) == 0 {
				names[owner.Package.Name] = true
			}
		}

		if got := slices.Sorted(maps.Keys(names)); !slices.Equal(got, want[target]) {
			t.Errorf("%s: owners %q; dpkg -S %q", target, got, want[target])
		}
	}

	if len(targets) == 0 {
		t.Fatal("no path to search")
	}
}

// searchable are the paths that the packages record as dpkg -S takes them: each one literally, so neither a path
// that a link of a directory leads elsewhere, which glus follows and dpkg does not, nor one with the wildcards of a
// pattern; and none that a diversion names, which dpkg -S lists apart.
func searchable(t *testing.T, database *dpkg.DB) []string {
	t.Helper()

	diversions, err := database.Diversions()
	if err != nil {
		t.Fatal(err)
	}

	diverted := map[string]bool{}
	for _, diversion := range diversions {
		diverted[diversion.From], diverted[diversion.To] = true, true
	}

	packages, err := database.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	recorded := map[string]bool{}

	for _, pkg := range packages {
		if !pkg.Present() {
			continue
		}

		paths, listErr := database.List(pkg)
		if listErr != nil {
			t.Fatal(listErr)
		}

		for _, name := range paths {
			recorded[name] = !diverted[name] && !strings.ContainsAny(name, "*?[\\") &&
				pkgdb.Canonical(database.Root(), name) == name
		}
	}

	var targets []string

	for name, searched := range recorded {
		if searched {
			targets = append(targets, name)
		}
	}

	slices.Sort(targets)

	return targets
}

// search tells the packages that dpkg -S finds for each target, by name, without their architectures. xargs passes
// the targets, one a line, in as many runs as the limit of the arguments of a program asks.
func search(t *testing.T, targets []string) map[string][]string {
	t.Helper()

	found := map[string][]string{}
	cmd := exec.CommandContext(t.Context(), "xargs", "-d", "\n", "dpkg", "-S")
	cmd.Stdin = strings.NewReader(strings.Join(targets, "\n") + "\n")

	scanner := bufio.NewScanner(strings.NewReader(output(t, cmd)))
	scanner.Buffer(nil, 1<<20)

	for scanner.Scan() {
		list, name, ok := strings.Cut(scanner.Text(), ": /")
		if !ok || strings.HasPrefix(list, "diversion by ") || strings.HasPrefix(list, "local diversion") {
			continue
		}

		for pkg := range strings.SplitSeq(list, ", ") {
			pkg, _, _ = strings.Cut(pkg, ":")
			found["/"+name] = append(found["/"+name], pkg)
		}
	}

	if scanner.Err() != nil {
		t.Fatal(scanner.Err())
	}

	for name, packages := range found {
		slices.Sort(packages)
		found[name] = slices.Compact(packages)
	}

	return found
}

func TestVerifyAsDpkgVerify(t *testing.T) {
	t.Parallel()

	database := hostDatabase(t)

	want, missing := verifyReport(t)
	if !missing {
		t.Skip("this dpkg --verify tells a missing file as changed, and of links and directories nothing")
	}

	got := changes(t, database)

	for _, name := range slices.Sorted(maps.Keys(got)) {
		if !want[name] {
			t.Errorf("%s: changed, but not for dpkg --verify", name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !got[name] {
			t.Errorf("%s: changed for dpkg --verify, but not for glus", name)
		}
	}
}

// changes are the paths that are missing or whose checksums differ, as glus verifies them, but for conffiles, which
// dpkg --verify tells apart. It reads the checksums of regular files alone, and nothing of where links lead.
func changes(t *testing.T, database *dpkg.DB) map[string]bool {
	t.Helper()

	records, err := database.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	conffiles := map[string]bool{}

	for _, record := range records {
		for _, conffile := range record.Conffiles {
			conffiles[conffile.Path] = true
		}
	}

	source := database.Source()

	packages, err := source.Packages(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	verifier := pkgdb.NewVerifier(source)
	changed := map[string]bool{}

	for _, pkg := range packages {
		verified, verifyErr := verifier.Verify(t.Context(), pkg, pkgdb.VerifyOptions{
			Skip: func(entry pkgdb.Entry) bool { return conffiles[entry.Path] }, NoChecksum: false, NoMTime: true,
		})
		if verifyErr != nil {
			t.Fatal(verifyErr)
		}

		for _, difference := range verified.Differences {
			if difference.Change == pkgdb.Missing || difference.Change == pkgdb.Checksum {
				changed[difference.Entry.Path] = true
			}
		}
	}

	return changed
}

// verifyReport reads the paths that dpkg --verify tells of, but for conffiles: those missing, but for the paths below
// a missing directory, which glus counts in the directory, and those whose checksum differs; and whether it tells
// any path as missing, as the dpkg of Ubuntu 18.04 does not: it checks only the files that have checksums, and tells
// one that is missing as one whose checksum differs.
func verifyReport(t *testing.T) (map[string]bool, bool) {
	t.Helper()

	report := map[string]bool{}
	missing := false

	for line := range strings.Lines(output(t, exec.CommandContext(t.Context(), "dpkg", "--verify"))) {
		fields := strings.Fields(line)
		if len(fields) == 2 && (fields[0] == "missing" || (len(fields[0]) > 2 && fields[0][2] == '5')) {
			report[fields[1]] = true
			missing = missing || fields[0] == "missing"
		}
	}

	for name := range report {
		for dir := path.Dir(name); dir != "/"; dir = path.Dir(dir) {
			if report[dir] {
				delete(report, name)

				break
			}
		}
	}

	return report, missing
}
