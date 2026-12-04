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
	"unsafe"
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
	// Start takes the terminal over: raw keys, a screen of its own.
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
	saved syscall.Termios
}

// Open opens the controlling terminal.
func Open() (*TTY, error) {
	file, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoTerminal, err)
	}

	term := &TTY{file: file, saved: syscall.Termios{}} //nolint:exhaustruct // Filled by ioctl below.

	err = term.ioctl(syscall.TCGETS, unsafe.Pointer(&term.saved)) //nolint:gosec // ioctl takes the structure's address.
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %w", ErrNoTerminal, err), file.Close())
	}

	return term, nil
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

// Start takes the terminal over.
func (t *TTY) Start() error {
	// As cfmakeraw: bytes as typed, no echo, no signals from ^C, no output processing.
	raw := t.saved
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR |
		syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0

	err := t.ioctl(syscall.TCSETS, unsafe.Pointer(&raw)) //nolint:gosec // ioctl takes the structure's address.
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
	var window struct{ rows, columns, width, height uint16 }

	err := t.ioctl(syscall.TIOCGWINSZ, unsafe.Pointer(&window)) //nolint:gosec // ioctl takes the structure's address.
	if err != nil || window.rows == 0 || window.columns == 0 {
		return defaultRows, defaultColumns
	}

	return int(window.rows), int(window.columns)
}

// Close gives the terminal back as it was.
func (t *TTY) Close() error {
	_, writeErr := io.WriteString(t, leaveScreen)
	setErr := t.ioctl(syscall.TCSETS, unsafe.Pointer(&t.saved)) //nolint:gosec // ioctl takes the structure's address.

	return errors.Join(writeErr, setErr, t.file.Close())
}

// ioctl runs a terminal request through the file's descriptor without making it blocking, so that close stops a
// pending read.
func (t *TTY) ioctl(request uintptr, argument unsafe.Pointer) error {
	conn, err := t.file.SyscallConn()
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}

	var errno syscall.Errno

	err = conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(argument))
	})

	switch {
	case err != nil:
		return fmt.Errorf("terminal: %w", err)
	case errno != 0:
		return fmt.Errorf("terminal: %w", errno)
	default:
		return nil
	}
}

// Run shows list on term until a key closes it or ctx ends, redrawing it after each key and resize.
func Run(ctx context.Context, list Model, term Console) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	keys := make(chan []byte)

	go readKeys(ctx, term, keys)

	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)

	defer signal.Stop(resized)

	var drawErr error

	redraw := func() {
		if drawErr == nil {
			rows, columns := term.Size()
			drawErr = Draw(term, list.View(rows, columns))
		}
	}

	for {
		redraw()

		if drawErr != nil {
			return drawErr
		}

		select {
		case <-ctx.Done():
			return nil
		case <-resized:
		case data, open := <-keys:
			if !open || pressKeys(ctx, list, term, data, redraw) {
				return drawErr
			}
		}
	}
}

// pressKeys hands the keys of one read to the list, and reports whether one closed it.
func pressKeys(ctx context.Context, list Model, term Console, data []byte, redraw func()) bool {
	for _, key := range DecodeKeys(data) {
		rows, _ := term.Size()
		if list.Handle(ctx, key, rows, redraw) {
			return true
		}
	}

	return false
}

// readKeys passes what term reads to keys until a read fails or ctx ends; then it closes keys.
func readKeys(ctx context.Context, term io.Reader, keys chan<- []byte) {
	defer close(keys)

	buffer := make([]byte, readBuffer)

	for {
		count, err := term.Read(buffer)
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
