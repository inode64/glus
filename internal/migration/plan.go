package migration

import (
	"io"

	"github.com/inode64/glus/internal/cli"
)

// ExitBlocked tells that something is in the way of a conversion, or that a change failed.
const ExitBlocked = 1

// What a conversion that changes nothing ends with.
const (
	BlockedText = "Nothing changed: solve what is in the way first\n"
	PretendText = "Nothing changed: --pretend only tells\n"
	emptyText   = "Nothing to convert\n"
)

// Plan is what a conversion tells before it changes anything.
type Plan struct {
	// Text words the plan, with Blockers, which are in its way.
	Text     string
	Blockers []Remark
	// Empty is set when there is nothing to convert, and Pretend when the conversion only tells its plan.
	Empty, Pretend bool
}

// Tell writes the plan on out and, for one that changes nothing, why. It returns the exit status so far, and whether
// the conversion goes on.
func (p Plan) Tell(out io.Writer) (int, bool) {
	reason, status := "", cli.ExitOK

	switch {
	case len(p.Blockers) > 0 && p.Pretend:
		reason, status = PretendText, ExitBlocked
	case len(p.Blockers) > 0:
		reason, status = BlockedText, ExitBlocked
	case p.Empty:
		reason = emptyText
	case p.Pretend:
		reason = PretendText
	}

	status = cli.Write(out, p.Text+reason, status)

	return status, reason == "" && status == cli.ExitOK
}
