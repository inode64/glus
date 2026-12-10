// Package dpkg reads the database of installed packages of dpkg, the package manager of Debian and Ubuntu: the
// records of the packages in its status file, the paths that each one installed, with their checksums, and the
// diversions and filters that move or leave out some of them.
package dpkg

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	// maxLineSize bounds one line of a control file, so a corrupt file cannot grow the buffer without limit.
	maxLineSize = 1 << 20
	decimal     = 10
	// multiArchSame lets a package be installed for several architectures at once.
	multiArchSame = "same"
)

// ErrMalformed reports a record of the status file that does not follow its format.
var ErrMalformed = errors.New("malformed dpkg record")

// The states of a package, the third word of its Status field, as dpkg-query(1) lists them.
const (
	NotInstalled    = "not-installed"
	ConfigFiles     = "config-files"
	HalfInstalled   = "half-installed"
	Unpacked        = "unpacked"
	HalfConfigured  = "half-configured"
	TriggersAwaited = "triggers-awaited"
	TriggersPending = "triggers-pending"
	Installed       = "installed"
)

// Package is the record of a package in the status file.
type Package struct {
	Name         string
	Version      string
	Architecture string
	// MultiArch is the Multi-Arch field: "same" lets the package be installed for several architectures at once.
	MultiArch string
	// Want is what the administrator asked for: install, hold, deinstall or purge.
	Want string
	// Flag is "ok", or "reinstreq" when a failure left the package to be installed again.
	Flag string
	// State is where the package stands, one of the states above.
	State string
	// Depends and PreDepends are the fields as recorded.
	Depends    string
	PreDepends string
	Conffiles  []Conffile
	// InstalledSize is the space the package takes, in KiB, as it records it.
	InstalledSize int64
}

// Conffile is a configuration file of a package: dpkg keeps the administrator's changes to it on upgrades.
type Conffile struct {
	Path string
	// MD5 is the checksum of the file as the package shipped it, or "newconffile" while dpkg installs it.
	MD5 string
	// Obsolete tells that the package no longer ships the file, which stays, and RemoveOnUpgrade that dpkg removed
	// it, or removes it on the next upgrade.
	Obsolete, RemoveOnUpgrade bool
}

// Present tells whether the files of the package are on disk: every state but not-installed.
func (p Package) Present() bool {
	return p.State != NotInstalled && p.State != ""
}

// Unfinished tells whether dpkg left the package between two states: it stopped while installing, removing or
// configuring it, or a trigger still waits.
func (p Package) Unfinished() bool {
	switch p.State {
	case HalfInstalled, Unpacked, HalfConfigured, TriggersAwaited, TriggersPending:
		return true
	default:
		return p.Flag == "reinstreq"
	}
}

// Held tells whether the administrator holds the package at its version.
func (p Package) Held() bool {
	return p.Want == "hold"
}

// InfoName is the name of the files of the package in dpkg's info directory: with its architecture for a package
// that can be installed for several.
func (p Package) InfoName() string {
	if p.MultiArch == multiArchSame {
		return p.Name + ":" + p.Architecture
	}

	return p.Name
}

// ID names the installation as apt does: "name=version", with ":architecture" after a name that can be installed
// for several.
func (p Package) ID() string {
	return p.InfoName() + "=" + p.Version
}

// Upstream is the version without its epoch and its Debian revision: the version of the program itself. The epoch
// ends at the first colon, the revision begins after the last hyphen.
func Upstream(version string) string {
	if _, after, found := strings.Cut(version, ":"); found {
		version = after
	}

	if upstream, _, found := strings.CutLast(version, "-"); found && upstream != "" {
		return upstream
	}

	return version
}

// ReadStatus reads the records of a status file, or of a file of the updates journal, in their order. A record
// without a Package field is malformed, and so is a line that is neither a field nor its continuation.
func ReadStatus(r io.Reader) ([]Package, error) {
	packages := []Package{}

	err := ReadStanzas(r, func(fields map[string]string) error {
		pkg, err := parsePackage(fields)
		if err != nil {
			return err
		}

		packages = append(packages, pkg)

		return nil
	})

	return packages, err
}

// ReadStanzas calls visit with the fields of each stanza of a control file, as name and value; the lines that
// continue a field are joined to it with a newline, without their leading space.
func ReadStanzas(r io.Reader, visit func(map[string]string) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineSize)

	stanza := stanzaReader{fields: map[string]string{}, last: "", visit: visit}

	for line := 1; scanner.Scan(); line++ {
		err := stanza.read(scanner.Text())
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}

	err := scanner.Err()
	if err != nil {
		return fmt.Errorf("read dpkg records: %w", err)
	}

	return stanza.flush()
}

// stanzaReader gathers the fields of a stanza, line by line.
type stanzaReader struct {
	fields map[string]string
	visit  func(map[string]string) error
	// last is the field that a continuation line continues.
	last string
}

func (r *stanzaReader) read(text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return r.flush()
	case text[0] == ' ' || text[0] == '\t':
		if r.last == "" {
			return fmt.Errorf("%w: a line continues no field", ErrMalformed)
		}

		r.fields[r.last] += "\n" + text[1:]
	default:
		name, value, found := strings.Cut(text, ":")
		if !found || name == "" || strings.ContainsAny(name, " \t") {
			return fmt.Errorf("%w: a line is not a field", ErrMalformed)
		}

		r.last = name
		r.fields[name] = strings.TrimSpace(value)
	}

	return nil
}

// flush hands the fields gathered to visit, if any, and begins another stanza.
func (r *stanzaReader) flush() error {
	if len(r.fields) == 0 {
		return nil
	}

	err := r.visit(r.fields)
	r.fields, r.last = map[string]string{}, ""

	return err
}

func parsePackage(fields map[string]string) (Package, error) {
	name := fields["Package"]
	if name == "" {
		return Package{}, fmt.Errorf("%w: a record has no Package field", ErrMalformed)
	}

	status := strings.Fields(fields["Status"])
	for len(status) < 3 {
		status = append(status, "")
	}

	// Installed-Size is informative: a record without one, or with a wrong one, takes no space.
	size, err := strconv.ParseInt(fields["Installed-Size"], decimal, 64)
	if err != nil {
		size = 0
	}

	return Package{
		Name: name, Version: fields["Version"], Architecture: fields["Architecture"], MultiArch: fields["Multi-Arch"],
		Want: status[0], Flag: status[1], State: status[2],
		Depends: fields["Depends"], PreDepends: fields["Pre-Depends"],
		Conffiles: parseConffiles(fields["Conffiles"]), InstalledSize: size,
	}, nil
}

// parseConffiles reads the lines of a Conffiles field: " path md5", with "obsolete" or "remove-on-upgrade" after
// it for a file that the package no longer ships. The path may hold spaces, so the words at the end come first.
func parseConffiles(field string) []Conffile {
	var conffiles []Conffile

	for line := range strings.SplitSeq(field, "\n") {
		line = strings.TrimSpace(line)
		conffile := Conffile{Path: "", MD5: "", Obsolete: false, RemoveOnUpgrade: false}

		// The flags follow the checksum, in either order.
		for trimmed := true; trimmed; {
			var obsolete, remove bool

			line, obsolete = strings.CutSuffix(line, " obsolete")
			line, remove = strings.CutSuffix(line, " remove-on-upgrade")
			conffile.Obsolete = conffile.Obsolete || obsolete
			conffile.RemoveOnUpgrade = conffile.RemoveOnUpgrade || remove
			trimmed = obsolete || remove
		}

		// The path may hold spaces; the checksum, after the last, does not.
		name, sum, found := strings.CutLast(line, " ")
		if !found || !strings.HasPrefix(line, "/") {
			continue
		}

		conffile.Path, conffile.MD5 = name, sum
		conffiles = append(conffiles, conffile)
	}

	return conffiles
}
