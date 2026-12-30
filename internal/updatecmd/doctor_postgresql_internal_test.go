package updatecmd

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/inode64/glus/internal/cli"
)

// sortedLine is how psql tells of a database that another glibc sorted.
const sortedLine = `{"name" : "shop", "provider" : "c", "sorted" : "2.41", "now" : "2.43", "standby" : false}`

// server leaves the socket of a server of PostgreSQL on port.
func (f *fixture) server(t *testing.T, port string) {
	t.Helper()

	dir := filepath.Join(f.sys.root, postgresDir)

	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		err = unix.Mknod(filepath.Join(dir, postgresSocket+port), unix.S_IFSOCK|0o600, 0)
	}

	if err != nil {
		t.Fatal(err)
	}
}

func TestDoctorTellsDatabasesSortedByAnotherVersion(t *testing.T) {
	t.Parallel()

	const (
		older  = "echo " + unrecorded
		silent = "exit 2"
		// asked fails unless the server is that of the socket and the settings of the user are gone.
		asked = `[[ -z ${PGHOST-} && "$*" == *" -p 5432 "* && $(cat) == *datcollversion* ]] || exit 9`
		icu   = `{"name" : "a\u001bb", "provider" : "i", "sorted" : "153.120", "now" : "153.128", "standby" : true}`
	)

	for name, test := range map[string]struct {
		code, want string
		status     int
	}{
		"sorted by this one": {
			code: asked, status: cli.ExitOK,
			want: "  ok         postgresql: every database is sorted by the glibc or the ICU of its server\n",
		},
		"sorted by others": {
			code: asked + "\necho '" + sortedLine + "'\necho '" + icu + "'", status: cli.ExitFound,
			want: "  attention  postgresql: 2 databases sorted by another version of their library; in each, REINDEX " +
				"DATABASE name; ALTER DATABASE name REFRESH COLLATION VERSION\n" +
				"               shop (port 5432): glibc 2.41, and 2.43 now\n" +
				"               $'a\\x1bb' (port 5432): ICU 153.120, and 153.128 now; a standby, so do it on its " +
				"primary\n",
		},
		"before PostgreSQL 15": {
			code: older, status: cli.ExitOK,
			want: "  skipped    postgresql: PostgreSQL before 15 does not record what sorted its databases\n",
		},
		"no answer": {
			code: silent, status: cli.ExitIncomplete,
			want: "  unknown    postgresql: no answer from port 5432: psql: exit status 2",
		},
		"another answer": {
			code: "echo shop", status: cli.ExitIncomplete,
			want: "  unknown    postgresql: no answer from port 5432: psql: invalid character ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fix, tree := doctorFixture(t, "")
			fix.setenv("PGHOST", "elsewhere")
			fix.server(t, "5432")
			fix.fake(t, psql)
			fix.behave(t, psql, test.code)
			tree.File(filepath.Join(postgresDir, postgresSocket+"5432.lock"), "1\n")

			got := fix.doctor(t)
			assertStatus(t, got, test.status)
			assertContains(t, got.stdout, "\n"+test.want)
		})
	}
}

// TestDoctorTellsEachServerOfPostgreSQL has a server that answers beside one that does not: neither hides the other.
func TestDoctorTellsEachServerOfPostgreSQL(t *testing.T) {
	t.Parallel()

	fix, _ := doctorFixture(t, "")
	fix.server(t, "5432")
	fix.server(t, "5433")
	fix.fake(t, psql)
	fix.behave(t, psql, `[[ "$*" == *" -p 5433 "* ]] || exit 2; echo '`+sortedLine+"'")

	got := fix.doctor(t)
	assertStatus(t, got, cli.ExitFound)
	assertContains(t, got.stdout, "postgresql: 1 database sorted by another version of its library; no answer from "+
		"port 5432: psql: exit status 2; in each, ", "\n               shop (port 5433): glibc 2.41, and 2.43 now\n")
}
