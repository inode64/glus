package updatecmd

import (
	"strings"
)

// sshOptions make ssh fail rather than ask, and wait for a network whose tunnel takes over a minute to be set up
// again: ConnectionAttempts repeats the connection, never the command.
func sshOptions() []string {
	return []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-o", "ConnectionAttempts=8"}
}

// machine is where a command runs: this system, or a client over SSH.
type machine struct {
	// destination is the SSH destination of a client; this system has none.
	destination string
}

// here is this system.
func here() machine {
	return machine{destination: ""}
}

// argv is the command line that runs program with args on the machine. ssh joins the words of the command for
// the shell of the client, so each word is quoted for it.
func (m machine) argv(program string, args ...string) []string {
	command := concat([]string{program}, args)
	if m.destination == "" {
		return command
	}

	words := make([]string, 0, len(command))
	for _, arg := range command {
		words = append(words, remoteWord(arg))
	}

	return concat([]string{"ssh"}, sshOptions(), []string{"--", m.destination}, words)
}

// remoteWord is word as a POSIX shell reads it back: as it is when it holds nothing that the shell interprets,
// else in single quotes.
func remoteWord(word string) string {
	safe := word != "" && !strings.ContainsFunc(word, func(char rune) bool {
		return (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') &&
			!strings.ContainsRune("_./=:@%+,-", char)
	})
	if safe {
		return word
	}

	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
