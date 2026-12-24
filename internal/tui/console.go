// Package tui holds what the full-screen lists of glus share: the terminal they take over, the keys it sends, and
// how their lines are drawn.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const (
	defaultRows    = 24
	defaultColumns = 80
	readBuffer     = 64
	enterScreen    = "\x1b[?1049h\x1b[?25l"
	leaveScreen    = "\x1b[?25h\x1b[?1049l"
)

// ErrNoTerminal reports that there is no terminal to show a list on, such as under cron.
var ErrNoTerminal = errors.New("needs a terminal")

// Console is the terminal a list runs on.
type Console interface {
	io.ReadWriter
	// Start takes the terminal over: raw keys, none of those typed before, and a screen of its own.
	Start() error
	// Size is the number of rows and columns.
	Size() (int, int)
	// Close gives the terminal back as it was.
	Close() error
}

// Model is a list: what it shows, and what it does with a key.
type Model interface {
	// View is the screen, one string per line, for a terminal of rows and columns.
	View(rows, columns int) []string
	// Handle acts on key, and reports whether the list closes. redraw shows the screen before a slow action.
	Handle(ctx context.Context, key string, rows int, redraw func()) bool
}

// TTY is the controlling terminal, which a list uses even when standard output goes elsewhere.
type TTY struct {
	file  *os.File
	saved *term.State
}

// IsTerminal tells whether writer is a terminal, as the shell's -t test does.
func IsTerminal(writer io.Writer) bool {
	file, isFile := writer.(*os.File)
	if !isFile {
		return false
	}

	return term.IsTerminal(int(file.Fd()))
}

// Opener is the function that the commands open their terminal with when they show a list; tests give them one
// that returns a fake. It returns no TTY when Open fails, for a nil *TTY would make a Console that is not nil.
func Opener() func() (Console, error) {
	return func() (Console, error) {
		tty, err := Open()
		if err != nil {
			return nil, err
		}

		return tty, nil
	}
}

// Open opens the controlling terminal.
func Open() (*TTY, error) {
	file, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoTerminal, err)
	}

	tty := &TTY{file: file, saved: nil}

	err = tty.control(func(fd int) error {
		var stateErr error

		tty.saved, stateErr = term.GetState(fd)

		return stateErr //nolint:wrapcheck // control wraps it.
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %w", ErrNoTerminal, err), file.Close())
	}

	return tty, nil
}

// Read reads what the keys send.
func (t *TTY) Read(data []byte) (int, error) {
	count, err := t.file.Read(data)
	if err != nil {
		return count, fmt.Errorf("read terminal: %w", err)
	}

	return count, nil
}

// Write writes to the screen.
func (t *TTY) Write(data []byte) (int, error) {
	count, err := t.file.Write(data)
	if err != nil {
		return count, fmt.Errorf("write terminal: %w", err)
	}

	return count, nil
}

// Start takes the terminal over, and drops the keys typed before.
func (t *TTY) Start() error {
	// As cfmakeraw: bytes as typed, no echo, no signals from ^C, no output processing.
	err := t.control(func(fd int) error {
		_, rawErr := term.MakeRaw(fd)
		if rawErr == nil {
			// What was typed before the list shows, such as the next command of the shell, would act on it.
			rawErr = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH)
		}

		return rawErr //nolint:wrapcheck // control wraps it.
	})
	if err != nil {
		return err
	}

	_, err = io.WriteString(t, enterScreen)
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}

	return nil
}

// Size is the number of rows and columns of the terminal.
func (t *TTY) Size() (int, int) {
	var rows, columns int

	err := t.control(func(fd int) error {
		var sizeErr error

		columns, rows, sizeErr = term.GetSize(fd)

		return sizeErr //nolint:wrapcheck // control wraps it.
	})
	if err != nil || rows == 0 || columns == 0 {
		return defaultRows, defaultColumns
	}

	return rows, columns
}

// Close gives the terminal back as it was.
func (t *TTY) Close() error {
	_, writeErr := io.WriteString(t, leaveScreen)
	setErr := t.control(func(fd int) error {
		return term.Restore(fd, t.saved)
	})

	return errors.Join(writeErr, setErr, t.file.Close())
}

// control runs a terminal request on the file's descriptor without making it blocking, as Fd would, so that close
// stops a pending read.
func (t *TTY) control(request func(fd int) error) error {
	conn, err := t.file.SyscallConn()
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}

	var requestErr error

	err = conn.Control(func(fd uintptr) { requestErr = request(int(fd)) })

	err = errors.Join(err, requestErr)
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}

	return nil
}

// Session takes console over, shows list on it as Run does, and gives it back: the error is the first of the three
// steps that failed.
func Session(ctx context.Context, list Model, console Console) error {
	err := console.Start()
	if err == nil {
		err = Run(ctx, list, console)
	}

	closeErr := console.Close()

	if err != nil {
		return err
	}

	return closeErr
}

// Run shows list on console until a key closes it or ctx ends, redrawing it after each key and resize.
func Run(ctx context.Context, list Model, console Console) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	keys := make(chan []byte)

	go readKeys(ctx, console, keys)

	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)

	defer signal.Stop(resized)

	var drawErr error

	held := &heldKeys{wait: nil, pending: nil}

	redraw := func() {
		if drawErr == nil {
			rows, columns := console.Size()
			drawErr = Draw(console, list.View(rows, columns))
		}
	}

	for {
		redraw()

		if drawErr != nil {
			return drawErr
		}

		var data []byte

		select {
		case <-ctx.Done():
			return nil
		case <-resized:
			continue
		case <-held.wait:
			data = held.flush()
		case read, open := <-keys:
			if !open {
				pressKeys(ctx, list, console, held.flush(), redraw)

				return drawErr
			}

			data = held.add(read)
		}

		if pressKeys(ctx, list, console, data, redraw) {
			return drawErr
		}
	}
}

// keyWait is how long a key that a read left unfinished waits for the read that ends it, as the bytes of ↓ over a
// slow link: an Escape pressed alone, which starts every sequence, counts once it passes.
const keyWait = 100 * time.Millisecond

// heldKeys keeps what a read leaves of a key until the next read or keyWait.
type heldKeys struct {
	// wait fires once keyWait passes with bytes held, and is nil without them.
	wait    <-chan time.Time
	pending []byte
}

// add returns the keys that data, the next read, ends whole, and holds the rest.
func (h *heldKeys) add(data []byte) []byte {
	var whole []byte

	whole, h.pending = splitKeys(append(h.pending, data...))
	h.wait = nil

	if len(h.pending) > 0 {
		h.wait = time.After(keyWait)
	}

	return whole
}

// flush returns what is held, as it is.
func (h *heldKeys) flush() []byte {
	data := h.pending
	h.pending, h.wait = nil, nil

	return data
}

// pressKeys hands the keys of one read to the list, and reports whether one closed it.
func pressKeys(ctx context.Context, list Model, console Console, data []byte, redraw func()) bool {
	for _, key := range DecodeKeys(data) {
		rows, _ := console.Size()
		if list.Handle(ctx, key, rows, redraw) {
			return true
		}
	}

	return false
}

// readKeys passes what console reads to keys until a read fails or ctx ends; then it closes keys.
func readKeys(ctx context.Context, console io.Reader, keys chan<- []byte) {
	defer close(keys)

	buffer := make([]byte, readBuffer)

	for {
		count, err := console.Read(buffer)
		if err != nil {
			return
		}

		select {
		case keys <- slices.Clone(buffer[:count]):
		case <-ctx.Done():
			return
		}
	}
}
