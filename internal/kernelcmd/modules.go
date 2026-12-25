package kernelcmd

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/internal/kernels"
	"github.com/inode64/glus/portage/vdb"
)

// errModulesDebian refuses modules on Debian and Ubuntu, where DKMS builds the modules out of the kernel's tree.
var errModulesDebian = errors.New("modules is only for Gentoo")

// modules tells each package that builds kernel modules, with the kernels it built them for, and fails when one
// has none for the newest kernel, which boots next. Those that the running kernel lacks, when it is not the
// newest, are told too: that kernel cannot load them, but a reboot ends it.
func (s *system) modules(ctx context.Context, database *vdb.DB, out, errOut io.Writer) int {
	list, err := kernels.ExternalModules(ctx, database)
	if err != nil {
		return fail(errOut, err, cli.ExitIncomplete)
	}

	lines := s.notes()
	if len(list) == 0 {
		return cli.Write(out, strings.Join(append(lines, "No package builds kernel modules\n"), ""), cli.ExitOK)
	}

	newest := s.newest()
	lacking := 0

	for _, item := range list {
		line := "=" + item.Package + ": " + strings.Join(item.Releases, ", ")

		if newest != "" && !slices.Contains(item.Releases, newest) {
			line += "; none for " + newest + ", the newest kernel"
			lacking++
		}

		if s.running != "" && s.running != newest && !slices.Contains(item.Releases, s.running) {
			line += "; none for " + s.running + ", which runs"
		}

		lines = append(lines, line+"\n")
	}

	summary := cli.Plural(len(list), "package builds", "packages build") + " kernel modules"
	if lacking > 0 {
		summary += "; " + strconv.Itoa(lacking) + " without those of " + newest + ": emerge @module-rebuild"
	}

	return cli.Write(out, strings.Join(append(lines, summary+"\n"), ""), cli.CheckStatus(false, lacking > 0))
}

// newest is the release of the newest kernel with an image in /boot, the one that boots next, or else of the newest
// with modules, as when /boot is not mounted.
func (s *system) newest() string {
	for _, item := range s.kernels {
		if item.HasImage() {
			return item.Release
		}
	}

	for _, item := range s.kernels {
		if item.Modules != "" {
			return item.Release
		}
	}

	return ""
}
