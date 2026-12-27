package rc2systemdcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/atomicfile"
	"github.com/inode64/glus/internal/cli"
)

const (
	blockedText = "Nothing changed: solve what is in the way first\n"
	pretendText = "Nothing changed: --pretend only tells\n"
	unreadyText = "The conversion is not complete: do not start systemd yet, and run glus rc2systemd again\n"
	// grubText tells where GRUB takes the command line of the kernel from.
	grubText = "with GRUB, in GRUB_CMDLINE_LINUX of /etc/default/grub, and grub-mkconfig -o /boot/grub/grub.cfg"
)

// conversion is a run of glus rc2systemd.
type conversion struct {
	root           *fsroot.Root
	opts           *options
	stdout, stderr io.Writer
	emerge         *cli.Emerge
}

// run tells the plan and, unless it only pretends or something is in the way, carries it out. The settings and the
// units go before the profile and the update of @world, which may take hours: the system is then ready as soon as
// the packages are.
func (c *conversion) run(ctx context.Context) int {
	first, err := c.plan(ctx)
	if err != nil {
		return fail(c.stderr, err, cli.ExitIncomplete)
	}

	status := cli.Write(c.stdout, first.text(), cli.ExitOK)

	switch {
	case status != cli.ExitOK:
		return status
	case c.opts.pretend && len(first.blockers) > 0:
		return cli.Write(c.stdout, pretendText, exitBlocked)
	case c.opts.pretend:
		return cli.Write(c.stdout, pretendText, cli.ExitOK)
	case len(first.blockers) > 0:
		return cli.Write(c.stdout, blockedText, exitBlocked)
	}

	err = c.write(first)
	if err == nil && first.profile.to != "" {
		err = c.relink(first.profile.link, first.profile.target)
	}

	if err != nil {
		return max(fail(c.stderr, err, exitBlocked), cli.Write(c.stdout, unreadyText, cli.ExitOK))
	}

	if first.updates() {
		// Before the options of the user, so that a --keep-going=n of theirs, which comes later, wins.
		options := slices.Concat([]string{"--keep-going"}, c.opts.emerge)

		status = c.emerge.Run(ctx, nil, options, []string{"--update", "--deep", "--newuse"}, []string{"@world"})
		if status != cli.ExitOK {
			return max(status, cli.Write(c.stdout, unreadyText, cli.ExitOK))
		}
	}

	return c.finish(ctx)
}

// finish enables the units that came with the packages, and tells how to start systemd.
func (c *conversion) finish(ctx context.Context) int {
	var last *plan

	// The tree of fsroot remembers the links of the directories, which the packages may have changed.
	fresh, err := fsroot.New(c.root.Dir())
	if err == nil {
		c.root = fresh
		last, err = c.plan(ctx)
	}

	if err == nil {
		err = c.write(last)
	}

	if err != nil {
		return max(fail(c.stderr, err, exitBlocked), cli.Write(c.stdout, unreadyText, cli.ExitOK))
	}

	left := slices.Concat(last.blockers, remarks(
		remark{text: "Services still without a unit", items: last.awaited},
	))

	_, err = c.root.Stat(systemdProgram)
	if err != nil {
		left = append(left, remark{text: "systemd is not installed", items: []string{systemdProgram}})
	}

	if len(left) > 0 {
		text := strings.Join(remarkLines("In the way: ", left), "\n") + "\n"

		return cli.Write(c.stdout, text+unreadyText, exitBlocked)
	}

	return cli.Write(c.stdout, c.ending(), cli.ExitOK)
}

// ending tells how to start systemd, by the init that starts the system now.
func (c *conversion) ending() string {
	target, err := c.root.Realpath("/sbin/init")
	if err == nil && target == systemdProgram {
		return "The system is ready: /sbin/init is systemd, which starts it from the next start on\n"
	}

	return "The system is ready. To start it with systemd, add init=" + systemdProgram + " to the command line of the " +
		"kernel (" + grubText + ") and restart; without it, OpenRC starts it\n"
}

// plan reads the system again and tells what is left to do.
func (c *conversion) plan(ctx context.Context) (*plan, error) {
	found, err := readSystem(ctx, c.root, c.opts)
	if err != nil {
		return nil, err
	}

	return found.makePlan(), nil
}

// write writes the settings of the plan and enables its units.
func (c *conversion) write(todo *plan) error {
	for _, item := range todo.settings {
		err := c.makeDir(path.Dir(item.name))
		if err != nil {
			return err
		}

		if item.target != "" {
			err = c.relink(item.name, item.target)
		} else {
			err = c.writeFile(item)
		}

		if err != nil {
			return fmt.Errorf("convert the settings: %w", err)
		}
	}

	for _, item := range todo.links {
		err := c.makeDir(path.Dir(item.name))
		if err == nil {
			err = c.relink(item.name, item.target)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// writeFile writes the content of the setting.
func (c *conversion) writeFile(item setting) error {
	host := c.root.Host(c.fileOf(item.name))
	if item.like == "" {
		return atomicfile.Replace(host, []byte(item.content))
	}

	like, err := c.root.Stat(item.like)
	if err != nil {
		return err
	}

	return atomicfile.Write(host, []byte(item.content), like)
}

// fileOf is the file that a setting called name is written to: where a link leads, such as one into a repository of
// the configuration, or name itself when that is no file, as the /dev/null that masks a unit.
func (c *conversion) fileOf(name string) string {
	target, err := c.root.Realpath(name)
	if err != nil {
		return name
	}

	info, err := c.root.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return name
	}

	return target
}

// makeDir makes the directory name and those above it that are missing, each with the mode of the one that holds
// it, which everyone reads below /etc.
func (c *conversion) makeDir(name string) error {
	_, err := c.root.Stat(name)
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	err = c.makeDir(path.Dir(name))
	if err != nil {
		return err
	}

	above, err := c.root.Stat(path.Dir(name))
	if err != nil {
		return err
	}

	err = os.Mkdir(c.root.Host(name), modeOf(above))
	if err != nil {
		return fmt.Errorf("make the directory of a unit: %w", err)
	}

	return nil
}

// relink makes name a link to target in one step, so that a link that is there never goes missing.
func (c *conversion) relink(name, target string) error {
	host := c.root.Host(name)
	temporary := host + ".glus-new"

	// A run that was cut short may have left it.
	err := os.Remove(temporary)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("link %s: %w", name, err)
	}

	err = os.Symlink(target, temporary)
	if err != nil {
		return fmt.Errorf("link %s: %w", name, err)
	}

	err = os.Rename(temporary, host)
	if err != nil {
		return errors.Join(fmt.Errorf("link %s: %w", name, err), os.Remove(temporary))
	}

	return nil
}
