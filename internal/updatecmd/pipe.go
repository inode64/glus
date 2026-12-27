package updatecmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// pipe carries what a command writes to out, which is not a file. exec.Cmd does the same, but waits until every
// process that holds the pipe ends, also when the run is cancelled: a daemon that a hook leaves in a session of its
// own, where the signals of stop do not reach it, would hold the run.
type pipe struct {
	reader, writer *os.File
	out            io.Writer
	copied         chan error
}

// connect makes cmd write to pipes where its output is not a file, one for both when they are the same.
func connect(cmd *exec.Cmd) ([]*pipe, error) {
	stdout, stderr := cmd.Stdout, cmd.Stderr

	var pipes []*pipe

	for _, end := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		if _, isFile := (*end).(*os.File); isFile {
			continue
		}

		if end == &cmd.Stderr && stderr == stdout {
			*end = cmd.Stdout

			continue
		}

		reader, writer, err := os.Pipe()
		if err != nil {
			return pipes, fmt.Errorf("%w", err)
		}

		pipes = append(pipes, &pipe{reader: reader, writer: writer, out: *end, copied: make(chan error, 1)})
		*end = writer
	}

	return pipes, nil
}

// carry copies what the command writes, once it has started: the writer is the command's alone from then on. When
// out fails, closing the reader ends the command, which would wait for ever for someone to read.
func (p *pipe) carry() {
	err := p.writer.Close()
	if err == nil {
		_, err = io.Copy(p.out, p.reader)
	}

	p.copied <- errors.Join(err, p.reader.Close())
}

// wait waits until out has all that was written, by the command and by those that it left behind. Once cancelled is
// closed, it only waits for what the pipe holds already.
func (p *pipe) wait(cancelled <-chan struct{}) error {
	select {
	case err := <-p.copied:
		return err
	case <-cancelled:
	}

	// The reader is closed when the copy ended meanwhile.
	if p.reader.SetReadDeadline(time.Now().Add(pollInterval)) != nil {
		return <-p.copied
	}

	err := <-p.copied
	if errors.Is(err, os.ErrDeadlineExceeded) {
		// The command itself did what it had to: a mount that worked is one to unmount.
		return nil
	}

	return err
}
