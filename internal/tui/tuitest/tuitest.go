// Package tuitest drives the full-screen lists of glus in tests, without a terminal.
package tuitest

import (
	"bytes"
	"io"
)

// Console is a terminal of a fixed size whose keys come one read at a time, and which keeps what is written.
type Console struct {
	// Reads are what each read returns; then reads end with io.EOF, which closes the list.
	Reads   []string
	Screen  bytes.Buffer
	Rows    int
	Columns int
	Started bool
	Closed  bool
}

// New returns a console of rows and columns that sends reads.
func New(rows, columns int, reads ...string) *Console {
	return &Console{Reads: reads, Screen: bytes.Buffer{}, Rows: rows, Columns: columns, Started: false, Closed: false}
}

func (c *Console) Read(data []byte) (int, error) {
	if len(c.Reads) == 0 {
		return 0, io.EOF
	}

	count := copy(data, c.Reads[0])
	c.Reads = c.Reads[1:]

	return count, nil
}

func (c *Console) Write(data []byte) (int, error) {
	return c.Screen.Write(data) //nolint:wrapcheck // A buffer does not fail.
}

// Start records that the list took the terminal over.
func (c *Console) Start() error {
	c.Started = true

	return nil
}

// Size is the fixed size.
func (c *Console) Size() (int, int) {
	return c.Rows, c.Columns
}

// Close records that the list gave the terminal back.
func (c *Console) Close() error {
	c.Closed = true

	return nil
}
