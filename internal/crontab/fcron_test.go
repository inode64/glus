package crontab_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/internal/crontab"
)

const (
	people   = "root:x:0:0::/root:/bin/sh\nweb:x:80:80::/srv:/bin/false\njohn.doe:x:1000:1000::/home/john:/bin/sh\n"
	webTable = fcronSpool + "web.orig"
	program  = "/opt/a"
)

// commands are the commands of the jobs, each with the user that runs it.
func commands(jobs []crontab.Job) []string {
	list := make([]string, 0, len(jobs))
	for index := range jobs {
		list = append(list, jobs[index].User+" "+jobs[index].Command)
	}

	return list
}

// TestLastLineOfFcron keeps the job of a last line that ends with a backslash.
func TestLastLineOfFcron(t *testing.T) {
	t.Parallel()

	for end, want := range map[string]string{"\\": program, "\\\n": program, "\\\\\n": `/opt/a \`} {
		jobs, problems := read(t, crontab.Fcron, map[string]string{rootTable: nightly + " /opt/a " + end})
		if len(jobs) != 1 || jobs[0].Command != want {
			t.Errorf("Read() of a line that ends with %q = %q, problems %+v", end, commands(jobs), problems)
		}
	}
}

// TestLinesOfDOS reads a table with the ends of line of DOS as fcron does, which takes them for blanks.
func TestLinesOfDOS(t *testing.T) {
	t.Parallel()

	jobs, problems := read(t, crontab.Fcron, map[string]string{rootTable: "PATH=/x\r\n" + nightly + " /opt/a\r\n"})
	if len(jobs) != 1 || jobs[0].Command != program || jobs[0].Variables["PATH"] != "/x" {
		t.Errorf("Read() = %q, problems %+v", commands(jobs), problems)
	}
}

// TestVariablesOfFcron gives every job of a table the variables of all of its lines, as fcron does.
func TestVariablesOfFcron(t *testing.T) {
	t.Parallel()

	jobs, _ := read(t, crontab.Fcron, map[string]string{
		rootTable: "DIR=/srv/a\n" + nightly + " /opt/a\nDIR=/srv/b\nPATH=/opt/bin\n",
	})
	if len(jobs) != 1 || jobs[0].Variables["DIR"] != "/srv/b" || jobs[0].Variables["PATH"] != "/opt/bin" {
		t.Errorf("Read() = %+v", jobs)
	}
}

// TestUserWordOfFcron takes the name of a user out of the command in the table of any user, who runs the job.
func TestUserWordOfFcron(t *testing.T) {
	t.Parallel()

	jobs, _ := read(t, crontab.Fcron, map[string]string{
		"/etc/passwd": people,
		webTable:      nightly + " web /srv/run\n" + nightly + " root /srv/run\n" + nightly + " john.doe /srv/run\n",
	})

	want := []string{"web /srv/run", "web /srv/run", "web john.doe /srv/run"}
	if got := commands(jobs); !slices.Equal(got, want) {
		t.Errorf("Read() = %q; want %q", got, want)
	}
}

// TestEmptyShellOfFcron does not take the next line of fcron.conf for the shell.
func TestEmptyShellOfFcron(t *testing.T) {
	t.Parallel()

	jobs, _ := read(t, crontab.Fcron, map[string]string{
		"/etc/fcron/fcron.conf": "shell =\nsendmail = /usr/sbin/sendmail\n", rootTable: nightly + " /opt/a\n",
	})
	if len(jobs) != 1 || jobs[0].Variables["SHELL"] != "" {
		t.Errorf("Read() = %+v", jobs)
	}
}

// TestForcedMailOfFcron has forcemail undo an earlier mail(false), as fcron does.
func TestForcedMailOfFcron(t *testing.T) {
	t.Parallel()

	jobs, _ := read(t, crontab.Fcron, map[string]string{rootTable: "!mail(false)\n&forcemail " + nightly + " /opt/a\n"})
	if len(jobs) != 1 || jobs[0].Mail != crontab.MailOutput {
		t.Errorf("Read() = %+v", jobs)
	}
}
