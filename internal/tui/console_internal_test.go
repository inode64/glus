package tui

import (
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// terminal is a pseudo-terminal: the end that types on it, and a TTY of the other.
func terminal(t *testing.T) (*os.File, *TTY) {
	t.Helper()

	keyboard, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}

	t.Cleanup(func() {
		closeErr := keyboard.Close()
		if closeErr != nil {
			t.Error(closeErr)
		}
	})

	err = unix.IoctlSetPointerInt(int(keyboard.Fd()), unix.TIOCSPTLCK, 0)
	if err != nil {
		t.Fatal(err)
	}

	number, err := unix.IoctlGetInt(int(keyboard.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}

	file, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}

	saved, err := term.GetState(int(file.Fd()))
	if err != nil {
		t.Fatal(err)
	}

	return keyboard, &TTY{file: file, saved: saved}
}

func TestStartDropsWhatWasTypedBefore(t *testing.T) {
	t.Parallel()

	keyboard, tty := terminal(t)

	// The next command of the shell, typed while glus looked for what the list shows: its "e" would run the action.
	_, err := keyboard.WriteString("exit\n")
	if err != nil {
		t.Fatal(err)
	}

	for typed := 0; typed == 0; time.Sleep(time.Millisecond) {
		typed, err = unix.IoctlGetInt(int(tty.file.Fd()), unix.TIOCINQ)
		if err != nil {
			t.Fatal(err)
		}
	}

	err = tty.Start()
	if err != nil {
		t.Fatal(err)
	}

	_, err = keyboard.WriteString("q")
	if err != nil {
		t.Fatal(err)
	}

	keys := make([]byte, readBuffer)

	count, err := tty.Read(keys)
	if err != nil || string(keys[:count]) != "q" {
		t.Errorf("read %q, %v; want the q typed on the list", keys[:count], err)
	}

	err = tty.Close()
	if err != nil {
		t.Error(err)
	}
}
