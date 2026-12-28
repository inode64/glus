package migration

import (
	"context"
	"fmt"
	"io"

	"github.com/inode64/glus/internal/cli"
)

// Systemctl runs program, which is systemctl, with the arguments of each step until one fails. Its output goes to out.
func Systemctl(ctx context.Context, program string, out io.Writer, steps ...[]string) error {
	for _, args := range steps {
		cmd, err := cli.Program(ctx, program, args...)
		if err != nil {
			return err
		}

		cmd.Stdout, cmd.Stderr = out, out

		err = cmd.Run()
		if err != nil {
			return fmt.Errorf("systemctl %s: %w; look at it and run glus again", args[0], err)
		}
	}

	return nil
}
